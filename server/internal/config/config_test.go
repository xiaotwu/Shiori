package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvPrefersShioriSettingEvenWhenEmpty(t *testing.T) {
	const key = "SHIORI_CLUSTER_DOCS"
	t.Setenv("OPENJAM_CLUSTER_DOCS", "1")
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got := Env(key); got != "1" {
		t.Fatalf("legacy setting alone: got %q", got)
	}

	t.Setenv(key, "0")
	if got := Env(key); got != "0" {
		t.Fatalf("both settings: got %q", got)
	}

	t.Setenv(key, "")
	if got := Env(key); got != "" {
		t.Fatalf("explicit empty setting: got %q", got)
	}
}

func TestDatabasePasswordFile(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "db-password")
	if err := os.WriteFile(secret, []byte("s3cr+t/value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://shiori:placeholder@postgres:5432/shiori?sslmode=disable")
	t.Setenv("SHIORI_DATABASE_PASSWORD_FILE", secret)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := "postgres://shiori:s3cr+t%2Fvalue@postgres:5432/shiori?sslmode=disable"
	if cfg.DatabaseURL != want {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, want)
	}

	if err := os.WriteFile(secret, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty password file: %v", err)
	}
}

func TestPublicURL(t *testing.T) {
	t.Setenv("CORS_ORIGINS", "")
	t.Setenv("CORS_ORIGIN", "")
	t.Setenv("SHIORI_PUBLIC_URL", "http://192.168.1.20:8080/")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "http://192.168.1.20:8080" || len(cfg.CorsOrigins) != 1 || cfg.CorsOrigins[0] != cfg.PublicURL {
		t.Fatalf("PublicURL=%q CorsOrigins=%v", cfg.PublicURL, cfg.CorsOrigins)
	}

	t.Setenv("CORS_ORIGINS", "https://a.example.test")
	if cfg, err = Load(); err != nil || cfg.CorsOrigins[0] != "https://a.example.test" {
		t.Fatalf("explicit CORS_ORIGINS lost: %v %v", cfg, err)
	}

	for _, bad := range []string{"shiori.example.test", "ftp://x", "https://x/app", "https://u:p@x", "https://x?q"} {
		t.Setenv("SHIORI_PUBLIC_URL", bad)
		if _, err := Load(); err == nil {
			t.Errorf("accepted SHIORI_PUBLIC_URL=%q", bad)
		}
	}
}
