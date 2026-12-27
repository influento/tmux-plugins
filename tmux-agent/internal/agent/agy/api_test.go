package agy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLSHTTPClientIsolatedAndNoProxy(t *testing.T) {
	t.Parallel()
	if lsHTTPClient == http.DefaultClient {
		t.Fatal("lsHTTPClient must not be http.DefaultClient")
	}
	tr, ok := lsHTTPClient.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("lsHTTPClient.Transport = %T, want non-nil *http.Transport", lsHTTPClient.Transport)
	}
	if tr == http.DefaultTransport {
		t.Fatal("lsHTTPClient.Transport must not be http.DefaultTransport")
	}
	if tr.Proxy != nil {
		t.Fatal("lsHTTPClient.Transport.Proxy must be nil for local IPC")
	}
}

func TestCallConversationServiceIgnoresProxyEnv(t *testing.T) {
	proxyHit := false
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHit = true
		http.Error(w, "proxy should not be used", http.StatusBadGateway)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	var gotCSRF string
	lsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCSRF = r.Header.Get("X-Antigravity-Csrf-Token")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"conv-1"}`))
	}))
	defer lsSrv.Close()

	addr := strings.TrimPrefix(lsSrv.URL, "http://")
	getenv := func(k string) string {
		switch k {
		case "ANTIGRAVITY_LS_ADDRESS":
			return addr
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-123"
		}
		return ""
	}

	body, ok, err := callConversationService(context.Background(), "GetConversation", apiTimeout, getenv, []byte(`{"conversationId":"conv-1"}`))
	if err != nil || !ok {
		t.Fatalf("callConversationService = (%q, %v, %v), want ok without error", body, ok, err)
	}
	if proxyHit {
		t.Fatal("request was routed through HTTP_PROXY")
	}
	if gotCSRF != "tok-123" {
		t.Errorf("X-Antigravity-Csrf-Token = %q, want %q", gotCSRF, "tok-123")
	}
}
