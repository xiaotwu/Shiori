package handler

import "testing"

func TestCookieSecurityFollowsPublicURL(t *testing.T) {
	t.Cleanup(func() { SetCookieSecurity("development", "") })
	for _, tc := range []struct {
		environment, publicURL string
		want                   bool
	}{
		{"development", "", false},
		{"production", "", true},
		{"production", "https://shiori.example.test", true},
		{"production", "http://192.168.1.20:8080", false},
	} {
		SetCookieSecurity(tc.environment, tc.publicURL)
		if secureCookies != tc.want {
			t.Errorf("%s %q: secure=%v, want %v", tc.environment, tc.publicURL, secureCookies, tc.want)
		}
	}
}
