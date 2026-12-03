package handler

import (
	"testing"
	"time"
)

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		24 * time.Hour:                "24h",
		12*time.Hour + 30*time.Minute: "12h30m",
		90 * time.Minute:              "1h30m",
		time.Hour + 15*time.Second:    "1h0m15s",
		7 * 24 * time.Hour:            "168h",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
