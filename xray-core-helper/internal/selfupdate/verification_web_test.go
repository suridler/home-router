package selfupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebReadinessLoginFlow(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		location    string
		loginStatus int
		want        bool
	}{
		{"legacy panel", 200, "", 404, true},
		{"login required", 302, "/auth.html", 200, true},
		{"missing login page", 302, "/auth.html", 404, false},
		{"login unavailable", 302, "/auth.html", 503, false},
		{"login redirect loop", 302, "/auth.html", 302, false},
		{"external redirect", 302, "https://example.com/auth.html", 200, false},
		{"unexpected redirect", 302, "/other", 200, false},
		{"unavailable panel", 503, "", 200, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path == "/" {
					w.Header().Set("Location", test.location)
					w.WriteHeader(test.status)
					return
				}
				if r.URL.Path != "/auth.html" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				w.WriteHeader(test.loginStatus)
			}))
			defer server.Close()
			if got := webReady(context.Background(), server.URL); got != test.want {
				t.Fatalf("webReady=%v, want %v", got, test.want)
			}
			if len(paths) > 2 {
				t.Fatalf("followed redirect: %v", paths)
			}
		})
	}
}
