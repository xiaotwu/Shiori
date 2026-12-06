package handler

import (
	"context"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/xiaotwu/shiori/server/internal/backup"
	"github.com/xiaotwu/shiori/server/internal/db"
	"github.com/xiaotwu/shiori/server/internal/middleware"
	"github.com/xiaotwu/shiori/server/internal/model"
	"github.com/xiaotwu/shiori/server/internal/storage"
)

// AdminSettings is what the admin page reports about how this server runs.
// main sets it once at startup.
type AdminSettings struct {
	Backups    backup.Config
	StorageDir string
	PublicURL  string
	RedisURL   string
}

var adminSettings AdminSettings

func InitAdmin(settings AdminSettings) { adminSettings = settings }

// GetInstance tells the sign-in page whether to offer first-run setup and
// open sign-up. It needs no session.
func GetInstance(c *gin.Context) {
	status, err := model.GetInstanceStatus(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Shiori is not ready yet"})
		return
	}
	c.JSON(http.StatusOK, status)
}

// RequireInstanceAdmin lets only instance administrators through.
func RequireInstanceAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		user := middleware.GetUser(c)
		if user == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Not authenticated"})
			return
		}
		admin, err := model.IsInstanceAdmin(c.Request.Context(), user.ID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to check access"})
			return
		}
		if !admin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Only instance administrators can do this"})
			return
		}
		c.Next()
	}
}

func RegisterAdminRoutes(group *gin.RouterGroup) {
	admin := group.Group("/admin", RequireInstanceAdmin())
	admin.GET("/overview", adminOverview)
	admin.PUT("/settings", updateInstanceSettings)
	admin.GET("/members", listInstanceMembers)
	admin.PUT("/members/:userId/admin", setInstanceAdmin)
	admin.POST("/backups", requestBackup)
	admin.GET("/backups/:backupId/download", downloadBackup)
}

// Check is one line of the admin health report.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, warn, fail
	Detail string `json:"detail"`
}

func adminOverview(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	status, err := model.GetInstanceStatus(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load instance settings"})
		return
	}
	var backups []backup.Record
	if adminSettings.Backups.Enabled() {
		if backups, err = backup.List(ctx, 20); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load backups"})
			return
		}
	}
	interval := ""
	if every := adminSettings.Backups.Interval; every > 0 {
		interval = shortDuration(every)
	}
	offsite := gin.H{"enabled": false}
	if o := adminSettings.Backups.Offsite; o != nil {
		offsite = gin.H{"enabled": true, "bucket": o.Bucket, "prefix": o.Prefix, "keep": o.Keep, "limitBytes": o.Limit}
	}
	c.JSON(http.StatusOK, gin.H{
		"registration": status.Registration,
		"checks":       healthChecks(ctx, backups),
		"backups": gin.H{
			"enabled":  adminSettings.Backups.Enabled(),
			"interval": interval,
			"keep":     adminSettings.Backups.Keep,
			"history":  backups,
			"offsite":  offsite,
		},
	})
}

// shortDuration drops zero minutes and seconds: 24h, 12h30m, 90m becomes 1h30m.
func shortDuration(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

func healthChecks(ctx context.Context, backups []backup.Record) []Check {
	var checks []Check
	add := func(name, status, detail string) { checks = append(checks, Check{name, status, detail}) }

	installed, required, err := db.SchemaVersions(ctx)
	switch {
	case err != nil:
		add("Database", "fail", "PostgreSQL did not answer.")
	case installed != required:
		add("Database", "fail", "The schema is incomplete. Restart Shiori to finish migrations.")
	default:
		add("Database", "ok", "PostgreSQL is connected and up to date.")
	}

	switch {
	case !storage.IsInitialized():
		add("File storage", "fail", "Uploads are unavailable. Check the storage settings and the server log.")
	case adminSettings.StorageDir != "":
		add("File storage", "ok", "Files are kept on this server's disk.")
	default:
		add("File storage", "ok", "Files are kept in S3-compatible storage.")
	}

	switch {
	case adminSettings.RedisURL == "":
		add("Cache", "ok", "Not needed for a single server.")
	case !db.HasRedis() || db.Redis().Ping(ctx).Err() != nil:
		add("Cache", "warn", "Redis is configured but not answering. Shiori works without it, more slowly.")
	default:
		add("Cache", "ok", "Redis is connected.")
	}

	switch {
	case strings.HasPrefix(adminSettings.PublicURL, "https://"):
		add("Connection", "ok", "People reach Shiori over HTTPS.")
	case strings.HasPrefix(adminSettings.PublicURL, "http://"):
		add("Connection", "warn", "Shiori is served over plain HTTP. Use it only on a network you trust, or set up HTTPS.")
	default:
		add("Connection", "ok", "No public address is set; Shiori follows the address each person opens.")
	}

	add(backupCheck(backups))
	if adminSettings.Backups.Offsite != nil {
		add(offsiteCheck(backups, time.Now()))
	}
	return checks
}

func backupCheck(backups []backup.Record) (string, string, string) {
	cfg := adminSettings.Backups
	if !cfg.Enabled() {
		return "Backups", "warn", "Built-in backups are off. Set SHIORI_BACKUP_DIR or back up PostgreSQL and the files yourself."
	}
	var last *backup.Record
	for i := range backups {
		if backups[i].Status == "succeeded" {
			last = &backups[i]
			break
		}
	}
	if len(backups) > 0 && backups[0].Status == "failed" {
		return "Backups", "fail", "The last backup failed: " + backups[0].Error
	}
	if last == nil {
		return "Backups", "warn", "No backup has finished yet."
	}
	limit := 2 * cfg.Interval
	if limit == 0 {
		limit = 7 * 24 * time.Hour
	}
	if age := time.Since(*last.FinishedAt); age > limit {
		return "Backups", "warn", "The newest backup is older than expected. Check the server log."
	}
	detail := "The newest backup finished " + last.FinishedAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	if cfg.Offsite == nil {
		detail += " Copy backups off this machine too, or turn on offsite copies."
	}
	return "Backups", "ok", detail
}

// offsiteCheck reports the encrypted copy of the newest backup, and how old
// the newest copy in the bucket is.
func offsiteCheck(backups []backup.Record, now time.Time) (string, string, string) {
	const name = "Offsite copies"
	var newest, copied *backup.Record
	for i := range backups {
		record := &backups[i]
		if record.Status != "succeeded" {
			continue
		}
		if newest == nil {
			newest = record
		}
		if copied == nil && record.OffsiteStatus != nil && *record.OffsiteStatus == "uploaded" {
			copied = record
		}
	}
	if newest == nil {
		return name, "warn", "No backup has finished yet, so nothing has been copied."
	}
	if newest.OffsiteStatus != nil && *newest.OffsiteStatus == "failed" {
		return name, "fail", "Copying the newest backup failed: " + newest.OffsiteError
	}
	limit := 2 * adminSettings.Backups.Interval
	if limit == 0 {
		limit = 7 * 24 * time.Hour
	}
	if copied == nil {
		if now.Sub(*newest.FinishedAt) > time.Hour {
			return name, "warn", "No backup has been copied yet. Check the server log."
		}
		return name, "ok", "The newest backup is being copied."
	}
	if now.Sub(*copied.OffsiteAt) > limit {
		return name, "warn", "The newest offsite copy is older than expected. Check the server log."
	}
	if copied != newest {
		return name, "ok", "The newest backup is being copied. The last copy was stored " + copied.OffsiteAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	}
	return name, "ok", "The newest backup was copied, encrypted, at " + copied.OffsiteAt.UTC().Format("2006-01-02 15:04 UTC") + "."
}

func updateInstanceSettings(c *gin.Context) {
	var req struct {
		Registration string `json:"registration" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if err := model.SetRegistration(c.Request.Context(), req.Registration); errors.Is(err, model.ErrInvalidSetting) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Registration must be open or invite"})
		return
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save settings"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"registration": req.Registration})
}

func listInstanceMembers(c *gin.Context) {
	members, err := model.ListInstanceMembers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load people"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

func setInstanceAdmin(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user"})
		return
	}
	var req struct {
		Admin *bool `json:"admin" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	switch err := model.SetInstanceAdmin(c.Request.Context(), userID, *req.Admin); {
	case errors.Is(err, model.ErrUserNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
	case errors.Is(err, model.ErrLastInstanceAdmin):
		c.JSON(http.StatusConflict, gin.H{"error": "Shiori needs at least one administrator"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update the role"})
	default:
		c.JSON(http.StatusOK, gin.H{"admin": *req.Admin})
	}
}

func requestBackup(c *gin.Context) {
	if !adminSettings.Backups.Enabled() {
		c.JSON(http.StatusConflict, gin.H{"error": "Built-in backups are off on this server"})
		return
	}
	record, err := backup.Request(c.Request.Context(), middleware.GetUser(c).ID)
	if errors.Is(err, backup.ErrPending) {
		c.JSON(http.StatusConflict, gin.H{"error": "A backup is already queued or running"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to queue the backup"})
		return
	}
	c.JSON(http.StatusAccepted, record)
}

func downloadBackup(c *gin.Context) {
	id, err := uuid.Parse(c.Param("backupId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid backup"})
		return
	}
	record, err := backup.Get(c.Request.Context(), id)
	if err != nil || record.Status != "succeeded" || record.FileName == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Backup not found"})
		return
	}
	file, err := backup.Open(adminSettings.Backups, *record.FileName)
	if errors.Is(err, fs.ErrNotExist) {
		c.JSON(http.StatusNotFound, gin.H{"error": "The backup file is gone"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to open the backup"})
		return
	}
	defer file.Close()
	header := c.Writer.Header()
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": *record.FileName}))
	header.Set("Content-Type", "application/gzip")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "private, no-store")
	http.ServeContent(c.Writer, c.Request, "", *record.FinishedAt, file)
}
