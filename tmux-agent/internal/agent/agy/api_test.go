package agy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"conv-1"}`))
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	// Use a non-loopback host: Go's ProxyFromEnvironment skips 127.0.0.1, so a
	// loopback target would pass even on http.DefaultClient.
	getenv := func(k string) string {
		switch k {
		case "ANTIGRAVITY_LS_ADDRESS":
			return "ls.invalid:80"
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-123"
		}
		return ""
	}

	_, ok, err := callConversationService(context.Background(), "GetConversation", apiTimeout, getenv, []byte(`{"conversationId":"conv-1"}`))
	if err == nil || ok {
		t.Fatalf("callConversationService = (_, %v, %v), want error and ok=false", ok, err)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("stub proxy received %d request(s), want 0", got)
	}
}
