package handler

import (
	"errors"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xiaotwu/shiori/server/internal/storage"
)

// ServeSignedFile streams an object from local file storage to the holder of
// a link made by storage.GetPresignedURL. The link expires like an S3
// presigned URL; it carries no session, so it is served as a download only.
func ServeSignedFile(c *gin.Context) {
	key := strings.TrimPrefix(c.Param("key"), "/")
	if err := storage.VerifySignedLink(key, c.Query("expires"), c.Query("signature"), time.Now()); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "This file link is invalid or has expired"})
		return
	}
	file, _, err := storage.OpenFile(c.Request.Context(), key)
	if errors.Is(err, storage.ErrObjectNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "File not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "File storage is unavailable"})
		return
	}
	defer file.Close()

	name := path.Base(key)
	header := c.Writer.Header()
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	header.Set("Content-Type", "application/octet-stream")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox")
	header.Set("Cache-Control", "private, no-store")
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, file)
}
