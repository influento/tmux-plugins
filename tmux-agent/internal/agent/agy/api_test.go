package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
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

func TestCleanSessionRemovesEndpoint(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	hookEnv := func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		case "ANTIGRAVITY_LS_ADDRESS":
			return "127.0.0.1:41234"
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-secret"
		}
		return ""
	}
	watcherEnv := func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return runtimeDir
		}
		return ""
	}

	const session = "11111111-2222-4333-8444-555555555555"
	saveLSEndpoint(session, hookEnv)

	path := lsEndpointPath(session, watcherEnv)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("endpoint file missing after saveLSEndpoint: %v", err)
	}
	if got := lsEnv(session, watcherEnv)("ANTIGRAVITY_LS_ADDRESS"); got != "127.0.0.1:41234" {
		t.Fatalf("lsEnv addr = %q, want cached address", got)
	}

	var a Agy
	a.CleanSession(session, watcherEnv)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("endpoint file still exists after CleanSession (err=%v)", err)
	}
	if got := lsEnv(session, watcherEnv)("ANTIGRAVITY_LS_ADDRESS"); got != "" {
		t.Fatalf("lsEnv addr after CleanSession = %q, want empty", got)
	}

	// Safe no-ops for missing file, invalid session, and nil getenv.
	a.CleanSession(session, watcherEnv)
	a.CleanSession("../bad", watcherEnv)
	a.CleanSession(session, nil)
}

func TestPruneSessions(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	getenv := func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return runtimeDir
		}
		return ""
	}
	dir := store.RuntimeDir(getenv)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	oldTime := now.Add(-2 * lsEndpointGrace)
	freshTime := now.Add(-lsEndpointGrace / 2)

	// Obtain a dead PID reliably by running and reaping a short-lived process.
	cmd := exec.CommandContext(t.Context(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("exec true: %v", err)
	}
	deadPID := cmd.Process.Pid
	liveOtherPID := os.Getpid()
	thisServerPID := liveOtherPID + 100000

	writeAt := func(name, content string, mod time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}

	legacyBody := `{"addr":"127.0.0.1:1","token":"t"}`
	sameServerBody := fmt.Sprintf(`{"addr":"127.0.0.1:1","token":"t","server_pid":%d}`, thisServerPID)
	otherLiveBody := fmt.Sprintf(`{"addr":"127.0.0.1:1","token":"t","server_pid":%d}`, liveOtherPID)
	otherDeadBody := fmt.Sprintf(`{"addr":"127.0.0.1:1","token":"t","server_pid":%d}`, deadPID)

	liveFile := writeAt("agy-ls-sess-live.json", sameServerBody, oldTime)
	staleSameServer := writeAt("agy-ls-sess-stale.json", sameServerBody, oldTime)
	staleLegacy := writeAt("agy-ls-sess-legacy.json", legacyBody, oldTime)
	otherLiveServer := writeAt("agy-ls-sess-other-live.json", otherLiveBody, oldTime)
	otherDeadServer := writeAt("agy-ls-sess-other-dead.json", otherDeadBody, oldTime)
	freshFile := writeAt("agy-ls-sess-fresh.json", sameServerBody, freshTime)
	staleTmp := writeAt(".agy-ls-12345", legacyBody, oldTime)
	freshTmp := writeAt(".agy-ls-67890", legacyBody, freshTime)
	otherFile := writeAt("lock", legacyBody, oldTime)

	var a Agy
	if err := a.PruneSessions(thisServerPID, map[string]bool{"sess-live": true}, now, getenv); err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}

	for _, kept := range []string{liveFile, otherLiveServer, freshFile, freshTmp, otherFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("expected %s to be kept, got err=%v", filepath.Base(kept), err)
		}
	}
	for _, gone := range []string{staleSameServer, staleLegacy, otherDeadServer, staleTmp} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed, got err=%v", filepath.Base(gone), err)
		}
	}

	// saveLSEndpoint records server_pid from $TMUX.
	const sess = "22222222-3333-4444-8555-666666666666"
	saveLSEndpoint(sess, func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		case "TMUX":
			return fmt.Sprintf("/tmp/tmux-1000/default,%d,0", liveOtherPID)
		case "ANTIGRAVITY_LS_ADDRESS":
			return "127.0.0.1:41235"
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-pid"
		}
		return ""
	})
	raw, err := os.ReadFile(lsEndpointPath(sess, getenv))
	if err != nil {
		t.Fatalf("read saved endpoint: %v", err)
	}
	var ep lsEndpoint
	if err := json.Unmarshal(raw, &ep); err != nil {
		t.Fatalf("unmarshal saved endpoint: %v", err)
	}
	if ep.ServerPID != liveOtherPID {
		t.Errorf("saved ServerPID = %d, want %d", ep.ServerPID, liveOtherPID)
	}

	// Nonexistent runtime dir and nil getenv are no-ops.
	missingEnv := func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return filepath.Join(runtimeDir, "nonexistent")
		}
		return ""
	}
	if err := a.PruneSessions(thisServerPID, nil, now, missingEnv); err != nil {
		t.Errorf("PruneSessions(nonexistent) = %v, want nil", err)
	}
	if err := a.PruneSessions(thisServerPID, nil, now, nil); err != nil {
		t.Errorf("PruneSessions(nil getenv) = %v, want nil", err)
	}
}

func TestLSEnv(t *testing.T) {
	t.Parallel()
	const session = "33333333-4444-4555-8666-777777777777"

	if got := lsEnv(session, nil); got != nil {
		t.Fatal("lsEnv(session, nil) != nil, want nil")
	}

	runtimeDir := t.TempDir()
	saveLSEndpoint(session, func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		case "ANTIGRAVITY_LS_ADDRESS":
			return "127.0.0.1:41236"
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-cached"
		}
		return ""
	})

	baseEnv := func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		case "OTHER_VAR":
			return "kept"
		}
		return ""
	}
	env := lsEnv(session, baseEnv)
	if got := env("ANTIGRAVITY_LS_ADDRESS"); got != "127.0.0.1:41236" {
		t.Errorf("addr = %q, want cached", got)
	}
	if got := env("ANTIGRAVITY_CSRF_TOKEN"); got != "tok-cached" {
		t.Errorf("token = %q, want cached", got)
	}
	if got := env("OTHER_VAR"); got != "kept" {
		t.Errorf("OTHER_VAR = %q, want %q", got, "kept")
	}
}
