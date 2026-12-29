package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/masgari/ollama-cli/pkg/config"
)

func newHeaderTestClient(t *testing.T, serverURL string) Client {
	t.Helper()
	cfg := &config.Config{
		BaseUrl: serverURL,
		Headers: map[string]string{
			"Authorization":   "Bearer test-token",
			"X-Custom-Header": "custom-value",
		},
	}
	client, err := New(cfg)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	return client
}

// A redirect to a different origin must not receive the configured
// headers: they are documented for authentication tokens, and Go's
// http.Client deliberately strips Authorization on cross-host
// redirects. The header transport must not re-add them.
func TestCustomHeadersNotSentOnCrossOriginRedirect(t *testing.T) {
	var leaked http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"models":[]}`))
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/tags", http.StatusFound)
	}))
	defer source.Close()

	client := newHeaderTestClient(t, source.URL)
	if _, err := client.ListModels(context.Background()); err != nil {
		t.Fatalf("Failed to list models: %v", err)
	}

	if leaked == nil {
		t.Fatal("Redirect target was not reached")
	}
	if auth := leaked.Get("Authorization"); auth != "" {
		t.Errorf("Authorization header leaked to redirect target: %q", auth)
	}
	if custom := leaked.Get("X-Custom-Header"); custom != "" {
		t.Errorf("Custom header leaked to redirect target: %q", custom)
	}
}

// A same-origin redirect (e.g. a reverse proxy normalising the path)
// must keep the configured headers so authenticated setups keep working.
func TestCustomHeadersSentOnSameOriginRedirect(t *testing.T) {
	var captured http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			http.Redirect(w, r, "/proxied/api/tags", http.StatusFound)
			return
		}
		captured = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"models":[]}`))
	}))
	defer server.Close()

	client := newHeaderTestClient(t, server.URL)
	if _, err := client.ListModels(context.Background()); err != nil {
		t.Fatalf("Failed to list models: %v", err)
	}

	if captured == nil {
		t.Fatal("Redirect target was not reached")
	}
	if auth := captured.Get("Authorization"); auth != "Bearer test-token" {
		t.Errorf("Expected Authorization header after same-origin redirect, got %q", auth)
	}
}

type captureTransport struct{ req *http.Request }

func (c *captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.req = req
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
}

// An https -> http downgrade on the same host must not receive the
// configured headers either, and RoundTrip must not mutate the
// caller's request.
func TestHeaderTransportSchemeDowngradeAndNoMutation(t *testing.T) {
	origin, _ := url.Parse("https://ollama.example.com:11434")
	base := &captureTransport{}
	transport := &headerTransport{
		base:    base,
		headers: map[string]string{"Authorization": "Bearer test-token"},
		origin:  origin,
	}

	req, err := http.NewRequest(http.MethodGet, "http://ollama.example.com:11434/api/tags", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if auth := base.req.Header.Get("Authorization"); auth != "" {
		t.Errorf("Authorization header sent on https->http downgrade: %q", auth)
	}
	if auth := req.Header.Get("Authorization"); auth != "" {
		t.Errorf("RoundTrip mutated the caller's request: %q", auth)
	}

	// The http -> https upgrade on the same host keeps the headers.
	transport.origin, _ = url.Parse("http://ollama.example.com:11434")
	req, err = http.NewRequest(http.MethodGet, "https://ollama.example.com:11434/api/tags", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if auth := base.req.Header.Get("Authorization"); auth != "Bearer test-token" {
		t.Errorf("Expected Authorization header on http->https upgrade, got %q", auth)
	}
}
