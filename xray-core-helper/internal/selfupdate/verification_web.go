package selfupdate

import (
	"context"
	"net/http"
	"time"
)

// webReady accepts the legacy panel or the current login flow. Never follow an
// arbitrary redirect: only the fixed local login page can confirm readiness.
func webReady(ctx context.Context, origin string) bool {
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/", nil)
	if err != nil {
		return false
	}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return true
	}
	if response.StatusCode != http.StatusFound || response.Header.Get("Location") != "/auth.html" {
		return false
	}
	request, err = http.NewRequestWithContext(ctx, http.MethodGet, origin+"/auth.html", nil)
	if err != nil {
		return false
	}
	response, err = client.Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK
}
