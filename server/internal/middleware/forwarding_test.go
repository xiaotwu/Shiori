package middleware

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func proxiedRouter(t *testing.T, trusted []string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if err := r.SetTrustedProxies(trusted); err != nil {
		t.Fatal(err)
	}
	if len(trusted) == 0 {
		r.Use(WarnUntrustedForwarding())
	}
	rl := NewRateLimiter(0.001, 1)
	t.Cleanup(rl.Stop)
	r.GET("/login", RateLimit(rl), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return r
}

func viaProxy(r http.Handler, client string) int {
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "172.18.0.1:40000" // Docker gateway in front of the API
	req.Header.Set("X-Forwarded-For", client)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code
}

func TestRateLimitSeparatesClientsBehindTrustedProxy(t *testing.T) {
	r := proxiedRouter(t, []string{"172.16.0.0/12"})
	if code := viaProxy(r, "203.0.113.10"); code != http.StatusNoContent {
		t.Fatalf("first client got %d", code)
	}
	if code := viaProxy(r, "203.0.113.20"); code != http.StatusNoContent {
		t.Fatalf("second client shared the first client's bucket: %d", code)
	}
	if code := viaProxy(r, "203.0.113.10"); code != http.StatusTooManyRequests {
		t.Fatalf("repeat client was not limited: %d", code)
	}
}

func TestUntrustedProxyWarnsOnceAndSharesBucket(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	r := proxiedRouter(t, nil)
	if code := viaProxy(r, "203.0.113.10"); code != http.StatusNoContent {
		t.Fatalf("first client got %d", code)
	}
	if code := viaProxy(r, "203.0.113.20"); code != http.StatusTooManyRequests {
		t.Fatalf("expected the untrusted proxy address to be the only key, got %d", code)
	}
	if got := strings.Count(out.String(), "SHIORI_TRUSTED_PROXIES=172.18.0.1"); got != 1 {
		t.Fatalf("expected one warning naming the proxy, got %d in %q", got, out.String())
	}
}
