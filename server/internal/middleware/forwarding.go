package middleware

import (
	"log"
	"sync"

	"github.com/gin-gonic/gin"
)

// WarnUntrustedForwarding logs once when a request carries forwarding headers
// from a peer that SHIORI_TRUSTED_PROXIES does not trust. Behind a reverse
// proxy that peer is the proxy itself, so every client would share one
// per-IP rate-limit bucket (sign-in and legacy socket connects included).
// The log names the peer address so the operator can trust exactly it.
func WarnUntrustedForwarding() gin.HandlerFunc {
	var once sync.Once
	return func(c *gin.Context) {
		if c.GetHeader("X-Forwarded-For") != "" || c.GetHeader("X-Real-IP") != "" {
			once.Do(func() {
				log.Printf("Warning: request from %s carries forwarded client addresses, but SHIORI_TRUSTED_PROXIES is empty; "+
					"all clients behind this proxy share one rate-limit bucket. Set SHIORI_TRUSTED_PROXIES=%s if that peer is your reverse proxy.",
					c.RemoteIP(), c.RemoteIP())
			})
		}
		c.Next()
	}
}
