package config

import (
	"strings"
	"testing"
)

func TestInsecureDefaults(t *testing.T) {
	sample := &Config{
		Environment:    "development",
		DatabaseURL:    "postgres://postgres:postgres@postgres:5432/openjam?sslmode=disable",
		MinioAccessKey: "minioadmin",
		MinioSecretKey: "minioadmin",
		CorsOrigins:    []string{"*"},
	}
	issues := strings.Join(sample.InsecureDefaults(), "\n")
	for _, want := range []string{"database password", "object storage", "CORS_ORIGINS"} {
		if !strings.Contains(issues, want) {
			t.Errorf("missing %q in %q", want, issues)
		}
	}

	hardened := &Config{
		Environment:    "production",
		DatabaseURL:    "postgres://shiori:3f9a1c@postgres:5432/shiori?sslmode=disable",
		MinioAccessKey: "shiori",
		MinioSecretKey: "8b2d7e",
		CorsOrigins:    []string{"https://pilot.example.test"},
	}
	if issues := hardened.InsecureDefaults(); len(issues) != 0 {
		t.Fatalf("hardened config reported %v", issues)
	}
}

func TestLocalStorageIgnoresSampleBucketCredentials(t *testing.T) {
	local := &Config{
		DatabaseURL:    "postgres://shiori:3f9a1c@postgres:5432/shiori",
		StorageDir:     "/data/files",
		MinioAccessKey: "minioadmin",
		MinioSecretKey: "minioadmin",
	}
	if issues := local.InsecureDefaults(); len(issues) != 0 {
		t.Fatalf("local storage reported %v", issues)
	}
}
