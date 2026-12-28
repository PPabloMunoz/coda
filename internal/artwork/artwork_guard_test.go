package artwork

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

func TestAllowedArtworkHost(t *testing.T) {
	f, err := New(Config{UserAgent: "coda-test"})
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	cases := []struct {
		host  string
		allow bool
	}{
		{"coverartarchive.org", true},
		{"archive.org", true},
		{"ia801405.us.archive.org", true},
		{"downloads.archive.org", true},
		{"cdn-images.dzcdn.net", true},
		{"e-cdns-images.dzcdn.net", true},
		{"is1-ssl.mzstatic.com", true},
		{"upload.wikimedia.org", true},
		{"api.deezer.com", true},
		{"itunes.apple.com", true},
		{"commons.wikimedia.org", true},
		{"example.com", false},
		{"evilarchive.org", false},
		{"fake-archive.org", false},
		{"archive.org.evil.com", false},
		{"dzcdn.net.evil.com", false},
		{"evil-dzcdn.net", false},
		{"mzstatic.com.evil.com", false},
		{"localhost", false},
		{"127.0.0.1", false},
		{"169.254.169.254", false},
	}
	for _, tc := range cases {
		if got := f.allowedArtworkHost(tc.host); got != tc.allow {
			t.Errorf("allowedArtworkHost(%q) = %v, want %v", tc.host, got, tc.allow)
		}
	}
}

func TestDownloadRejectsDisallowedHost(t *testing.T) {
	f, err := New(Config{UserAgent: "coda-test"})
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	_, _, err = f.download(context.Background(), "https://example.com/cover.png", false)
	// AppError.Error() hides the cause by design; check the wrapped cause.
	cause := ""
	if appErr, ok := apperrors.Get(err); ok && appErr.Cause != nil {
		cause = appErr.Cause.Error()
	}
	if !strings.Contains(cause, "not allowed") {
		t.Fatalf("download err = %v (cause %q), want host-not-allowed rejection", err, cause)
	}
}

func TestFetchURLBlocksLoopbackDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	t.Cleanup(srv.Close)

	f, err := New(Config{UserAgent: "coda-test"})
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	_, err = f.FetchURL(context.Background(), srv.URL+"/cover.png")
	if err == nil {
		t.Fatal("FetchURL to loopback = nil, want dial rejection")
	}
	if !apperrors.Is(err, apperrors.ErrInternal) {
		t.Errorf("FetchURL err = %v, want INTERNAL (blocked dial)", err)
	}
}
