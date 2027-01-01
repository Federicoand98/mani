package mcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Giving up on a server that never answers ends too, although the SDK first
// tries to close the session with a request the context does not stop.
func TestConnect_ASilentServerDoesNotHoldACancelledConnect(t *testing.T) {
	old := closeTimeout
	closeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { closeTimeout = old })
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The SDK gives a notification 5 seconds of its own: answer those.
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "notifications/") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Connect(ctx, ServerSpec{Name: "docs", URL: srv.URL, Headers: map[string]string{"Authorization": "x"}})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Connect succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Connect is still waiting")
	}
}
