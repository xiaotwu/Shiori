package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSocketOriginIgnoresWildcard(t *testing.T) {
	t.Cleanup(func() { InitWebSocket(nil, "development") })
	InitWebSocket([]string{"*", "https://pilot.example.test"}, "production")

	for origin, want := range map[string]bool{
		"":                           true,
		"https://api.example.test":   true, // same host as the request
		"https://pilot.example.test": true,
		"https://evil.example.test":  false,
	} {
		r := httptest.NewRequest(http.MethodGet, "https://api.example.test/ws", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if got := checkSocketOrigin(r); got != want {
			t.Errorf("origin %q: got %v, want %v", origin, got, want)
		}
	}
}

func TestLegacySocketRejectsQueryTokenInProduction(t *testing.T) {
	t.Cleanup(func() { InitWebSocket(nil, "development") })
	InitWebSocket(nil, "production")
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/ws?token=from-the-url", nil)

	HandleWebSocket(nil, c)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("query token was read in production: status %d", rec.Code)
	}
}
