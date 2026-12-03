package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xiaotwu/shiori/server/internal/storage"
)

func TestServeSignedFile(t *testing.T) {
	if err := storage.InitLocal(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	body := "<script>alert(1)</script>"
	if _, err := storage.UploadFile(ctx, "exports/room-1/board.html", strings.NewReader(body), int64(len(body)), "text/html"); err != nil {
		t.Fatal(err)
	}
	link, err := storage.GetPresignedURL(ctx, "exports/room-1/board.html", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET(storage.SignedPathPrefix+"*key", ServeSignedFile)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, link, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != body {
		t.Fatalf("signed link: %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("Content-Type = %q", got)
	}

	other := strings.Replace(link, "room-1", "room-2", 1)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, other, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("link reused for another file: %d", rec.Code)
	}
}
