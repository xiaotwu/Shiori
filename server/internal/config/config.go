package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

func init() {
	_ = godotenv.Load()
}

type Config struct {
	Port        string
	BindHost    string
	Environment string
	AutoMigrate bool

	DatabaseURL string
	RedisURL    string

	// PublicURL is the address people open, such as https://shiori.example.com.
	PublicURL string

	CorsOrigins    []string
	TrustedProxies []string

	// StorageDir, when set, keeps uploaded files on local disk instead of
	// an S3-compatible bucket.
	StorageDir string

	MinioEndpoint  string
	MinioAccessKey string
	MinioSecretKey string
	MinioUseSSL    bool
	MinioBucket    string

	MeetingsMediaURL    string
	MeetingsMediaKey    string
	MeetingsMediaSecret string
}

func Load() (*Config, error) {
	autoMigrate, err := strconv.ParseBool(getEnv("SHIORI_AUTO_MIGRATE", "true"))
	if err != nil {
		return nil, fmt.Errorf("SHIORI_AUTO_MIGRATE must be true or false")
	}

	publicURL, err := parsePublicURL(Env("SHIORI_PUBLIC_URL"))
	if err != nil {
		return nil, err
	}

	// Accept both CORS_ORIGIN and CORS_ORIGINS for compatibility. Without
	// either, the public URL is the one allowed origin.
	corsOrigins := getEnvList("CORS_ORIGINS", nil)
	if corsOrigins == nil {
		fallback := []string{"http://localhost:5173"}
		if publicURL != "" {
			fallback = []string{publicURL}
		}
		corsOrigins = getEnvList("CORS_ORIGIN", fallback)
	}

	databaseURL := getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/openjam?sslmode=disable")
	if passwordFile := Env("SHIORI_DATABASE_PASSWORD_FILE"); passwordFile != "" {
		if databaseURL, err = withPasswordFromFile(databaseURL, passwordFile); err != nil {
			return nil, err
		}
	}

	return &Config{
		Port:        getEnv("PORT", "8080"),
		BindHost:    getEnv("SHIORI_BIND_HOST", ""),
		Environment: getEnv("ENVIRONMENT", "development"),
		AutoMigrate: autoMigrate,

		DatabaseURL: databaseURL,
		RedisURL:    getEnv("REDIS_URL", ""),

		PublicURL:      publicURL,
		CorsOrigins:    corsOrigins,
		TrustedProxies: getEnvList("SHIORI_TRUSTED_PROXIES", nil),

		StorageDir: Env("SHIORI_STORAGE_DIR"),

		MinioEndpoint:  getEnv("MINIO_ENDPOINT", "localhost:8333"),
		MinioAccessKey: getEnv("MINIO_ACCESS_KEY", "minioadmin"),
		MinioSecretKey: getEnv("MINIO_SECRET_KEY", "minioadmin"),
		MinioUseSSL:    getEnv("MINIO_USE_SSL", "false") == "true",
		MinioBucket:    getEnv("MINIO_BUCKET", "openjam"),

		MeetingsMediaURL:    getEnv("SHIORI_MEETINGS_MEDIA_URL", ""),
		MeetingsMediaKey:    getEnv("SHIORI_MEETINGS_MEDIA_KEY", ""),
		MeetingsMediaSecret: getEnv("SHIORI_MEETINGS_MEDIA_SECRET", ""),
	}, nil
}

// parsePublicURL accepts an http(s) origin and returns it without a path.
func parsePublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("SHIORI_PUBLIC_URL must be an address like https://shiori.example.com")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// withPasswordFromFile replaces the password in a PostgreSQL URL with the
// contents of a file, so Compose can share a generated secret with the
// database container without putting it in the environment.
func withPasswordFromFile(databaseURL, passwordFile string) (string, error) {
	raw, err := os.ReadFile(passwordFile)
	if err != nil {
		return "", fmt.Errorf("read SHIORI_DATABASE_PASSWORD_FILE: %w", err)
	}
	password := strings.TrimSpace(string(raw))
	if password == "" {
		return "", fmt.Errorf("SHIORI_DATABASE_PASSWORD_FILE is empty")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil || parsed.User == nil {
		return "", fmt.Errorf("DATABASE_URL must be a URL with a user name to use SHIORI_DATABASE_PASSWORD_FILE")
	}
	parsed.User = url.UserPassword(parsed.User.Username(), password)
	return parsed.String(), nil
}

// Env resolves a Shiori setting and the environment name used by older deployments.
func Env(key string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	if suffix, ok := strings.CutPrefix(key, "SHIORI_"); ok {
		return os.Getenv("OPENJAM_" + suffix)
	}
	return ""
}

func getEnv(key, fallback string) string {
	if value := Env(key); value != "" {
		return value
	}
	return fallback
}

func getEnvList(key string, fallback []string) []string {
	if value := Env(key); value != "" {
		var result []string
		for _, s := range splitAndTrim(value, ",") {
			if s != "" {
				result = append(result, s)
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return fallback
}

func splitAndTrim(s, sep string) []string {
	parts := make([]string, 0)
	for _, part := range strings.Split(s, sep) {
		parts = append(parts, strings.TrimSpace(part))
	}
	return parts
}
