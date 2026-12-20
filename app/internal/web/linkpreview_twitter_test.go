package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestTwitterStatusRef(t *testing.T) {
	cases := map[string][2]string{
		"https://x.com/alice/status/1234567890":             {"alice", "1234567890"},
		"https://www.x.com/alice/status/1234567890":         {"alice", "1234567890"},
		"https://mobile.x.com/alice/status/1234567890?s=20": {"alice", "1234567890"},
		"https://twitter.com/bob_1/status/99":               {"bob_1", "99"},
		"https://www.twitter.com/bob_1/status/99":           {"bob_1", "99"},
		"https://mobile.twitter.com/bob_1/status/99":        {"bob_1", "99"},
		"https://x.com/i/web/status/555":                    {"i", "555"},
		"https://twitter.com/i/web/status/555":              {"i", "555"},
		"https://x.com/alice":                               {"", ""},
		"https://example.com/alice/status/1234567890":       {"", ""},
		"https://x.com/alice/status/not-a-number":           {"", ""},
	}
	for raw, want := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		user, id := twitterStatusRef(u)
		if user != want[0] || id != want[1] {
			t.Errorf("%s: got %q %q want %q %q", raw, user, id, want[0], want[1])
		}
	}
}

func TestFetchTwitterUsesFxTwitterAPI(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"tweet": map[string]any{
				"text": "Hello from the test post",
				"author": map[string]any{
					"name":        "Alice Example",
					"screen_name": "alice",
				},
				"media": map[string]any{
					"photos": []map[string]any{{
						"url":    "https://pbs.twimg.com/media/example.jpg",
						"width":  1200,
						"height": 800,
					}},
				},
			},
		})
	}))
	defer srv.Close()

	service := NewLinkPreviewService(zerolog.Nop())
	service.allowPrivateHosts = true
	service.fxTwitterBase = srv.URL

	preview, err := service.Fetch(context.Background(), "https://x.com/alice/status/1234567890")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/alice/status/1234567890" {
		t.Fatalf("api path %q", gotPath)
	}
	if preview.Title != "Alice Example (@alice)" {
		t.Fatalf("title %q", preview.Title)
	}
	if preview.Description != "Hello from the test post" {
		t.Fatalf("description %q", preview.Description)
	}
	if preview.ImageURL != "https://pbs.twimg.com/media/example.jpg" {
		t.Fatalf("image %q", preview.ImageURL)
	}
	if preview.IsVideo {
		t.Fatal("photo post marked as video")
	}
	if preview.SiteName != "X" || preview.Domain != "x.com" {
		t.Fatalf("site %q domain %q", preview.SiteName, preview.Domain)
	}
}

func TestFetchTwitterVideoAndWebStatusURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/i/status/555" {
			t.Errorf("path %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"tweet": map[string]any{
				"text": "clip",
				"author": map[string]any{
					"name":        "Bob",
					"screen_name": "bob",
				},
				"media": map[string]any{
					"videos": []map[string]any{{
						"url":           "https://video.twimg.com/ext/clip.mp4",
						"thumbnail_url": "https://pbs.twimg.com/ext_tw_video_thumb/clip.jpg",
						"width":         720,
						"height":        1280,
					}},
				},
			},
		})
	}))
	defer srv.Close()

	service := NewLinkPreviewService(zerolog.Nop())
	service.allowPrivateHosts = true
	service.fxTwitterBase = srv.URL

	preview, err := service.Fetch(context.Background(), "https://mobile.twitter.com/i/web/status/555")
	if err != nil {
		t.Fatal(err)
	}
	if !preview.IsVideo {
		t.Fatal("expected video preview")
	}
	if preview.ImageURL != "https://pbs.twimg.com/ext_tw_video_thumb/clip.jpg" {
		t.Fatalf("thumbnail %q", preview.ImageURL)
	}
	if preview.Domain != "twitter.com" {
		t.Fatalf("domain %q", preview.Domain)
	}
}

func TestFetchTwitterAPIFailureIsGraceful(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer srv.Close()

	service := NewLinkPreviewService(zerolog.Nop())
	service.allowPrivateHosts = true
	service.fxTwitterBase = srv.URL

	_, err := service.Fetch(context.Background(), "https://www.x.com/alice/status/1234567890")
	if !errors.Is(err, ErrNoLinkPreview) {
		t.Fatalf("got err %v, want ErrNoLinkPreview", err)
	}
}

func TestFetchTwitterDoesNotScrapeXHTML(t *testing.T) {
	htmlHits := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/status/") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"tweet": map[string]any{
					"text":   "from api",
					"author": map[string]any{"name": "Alice", "screen_name": "alice"},
				},
			})
			return
		}
		htmlHits++
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>shell</title></head><body></body></html>`))
	}))
	defer api.Close()

	service := NewLinkPreviewService(zerolog.Nop())
	service.allowPrivateHosts = true
	service.fxTwitterBase = api.URL

	preview, err := service.Fetch(context.Background(), "https://twitter.com/alice/status/42")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Description != "from api" {
		t.Fatalf("description %q", preview.Description)
	}
	if htmlHits != 0 {
		t.Fatal("twitter status preview fetched HTML")
	}
}
