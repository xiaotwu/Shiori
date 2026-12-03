package config

import (
	"net/url"
	"strings"
)

// sampleSecrets are the credentials the Compose file and the code fall back
// to. They are fine on a laptop and unsafe anywhere else.
var sampleSecrets = map[string]bool{"postgres": true, "minioadmin": true}

// InsecureDefaults lists the sample settings still in use. Callers check it
// only in production; development deployments are expected to keep them.
func (c *Config) InsecureDefaults() []string {
	var issues []string
	if u, err := url.Parse(c.DatabaseURL); err == nil && u.User != nil {
		if password, ok := u.User.Password(); ok && sampleSecrets[password] {
			issues = append(issues, "the database password is the sample value")
		}
	}
	if c.StorageDir == "" && (sampleSecrets[c.MinioAccessKey] || sampleSecrets[c.MinioSecretKey]) {
		issues = append(issues, "the object storage credentials are the sample values")
	}
	for _, origin := range c.CorsOrigins {
		if strings.TrimSpace(origin) == "*" {
			issues = append(issues, "CORS_ORIGINS allows any origin")
			break
		}
	}
	return issues
}
