package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const (
	apiTimeout          = 500 * time.Millisecond
	lsEndpointPrefix    = "agy-ls-"
	lsEndpointSuffix    = ".json"
	lsEndpointTmpPrefix = ".agy-ls-"
	lsEndpointGrace     = time.Minute
)

// lsHTTPClient talks only to the local Antigravity language server; Proxy is
// nil so proxy env vars cannot redirect local IPC calls, and its transport is
// isolated from http.DefaultTransport.
var lsHTTPClient = &http.Client{
	Transport: &http.Transport{},
}

type lsEndpoint struct {
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	ServerPID int    `json:"server_pid,omitempty"`
}

func tmuxServerPID(getenv func(string) string) int {
	if getenv == nil {
		return 0
	}
	f := strings.Split(getenv("TMUX"), ",")
	if len(f) < 2 {
		return 0
	}
	pid, err := strconv.Atoi(f[1])
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func ownedByLiveOtherServer(path string, server int) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var ep lsEndpoint
	if json.Unmarshal(raw, &ep) != nil {
		return false
	}
	return ep.ServerPID > 0 && ep.ServerPID != server && pidAlive(ep.ServerPID)
}

func lsEndpointPath(session string, getenv func(string) string) string {
	if getenv == nil || !store.ValidName(session) {
		return ""
	}
	return filepath.Join(store.RuntimeDir(getenv), lsEndpointPrefix+session+lsEndpointSuffix)
}

func parseLSEndpointFile(name string) (session string, ok bool) {
	s, ok := strings.CutPrefix(name, lsEndpointPrefix)
	if !ok {
		return "", false
	}
	s, ok = strings.CutSuffix(s, lsEndpointSuffix)
	if !ok || s == "" {
		return "", false
	}
	return s, true
}

// CleanSession removes the cached language server endpoint file for session.
func (Agy) CleanSession(session string, getenv func(string) string) {
	if path := lsEndpointPath(session, getenv); path != "" {
		_ = os.Remove(path)
	}
}

// PruneSessions removes cached language server endpoint files (and leftover
// temp files) in RuntimeDir whose sessions are not in live and whose
// modification time is at least lsEndpointGrace before now. Endpoint files
// belonging to another still-running tmux server are left alone.
func (Agy) PruneSessions(server int, live map[string]bool, now time.Time, getenv func(string) string) error {
	if getenv == nil {
		return nil
	}
	dir := store.RuntimeDir(getenv)
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		isEndpoint := false
		if session, ok := parseLSEndpointFile(name); ok {
			if live[session] {
				continue
			}
			isEndpoint = true
		} else if !strings.HasPrefix(name, lsEndpointTmpPrefix) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if now.Sub(info.ModTime()) < lsEndpointGrace {
			continue
		}
		path := filepath.Join(dir, name)
		if isEndpoint && ownedByLiveOtherServer(path, server) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// saveLSEndpoint caches ANTIGRAVITY_LS_ADDRESS and ANTIGRAVITY_CSRF_TOKEN for
// session in tmux-agent's runtime folder (mode 0600) so out-of-band callers
// like the watcher or tmux-agent send can query ConversationService without
// inheriting the hook's environment.
func saveLSEndpoint(session string, getenv func(string) string) {
	if getenv == nil {
		return
	}
	addr := getenv("ANTIGRAVITY_LS_ADDRESS")
	token := getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || token == "" {
		return
	}
	path := lsEndpointPath(session, getenv)
	if path == "" {
		return
	}
	data, err := json.Marshal(lsEndpoint{
		Addr:      addr,
		Token:     token,
		ServerPID: tmuxServerPID(getenv),
	})
	if err != nil {
		return
	}
	writeRuntimeFile(path, data)
}

// writeRuntimeFile puts data at path in one step (mode 0600), so a hook that
// runs beside this one never reads half of it. What it cannot write, the next
// hook tries again.
func writeRuntimeFile(path string, data []byte) {
	if prev, err := os.ReadFile(path); err == nil && bytes.Equal(prev, data) {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, lsEndpointTmpPrefix+"*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// knownRoot is what a hook learned of a conversation's place: Root is the
// root session of a child subagent, "" for a top-level conversation.
type knownRoot struct {
	Root string `json:"root"`
}

func knownRootPath(id string, getenv func(string) string) string {
	if getenv == nil || !store.ValidName(id) {
		return ""
	}
	return filepath.Join(store.RuntimeDir(getenv), "agy-root-"+id+".json")
}

// loadRoot is the root saveRoot kept for conversation id; ok is false when
// there is none.
func loadRoot(id string, getenv func(string) string) (root string, ok bool) {
	path := knownRootPath(id, getenv)
	if path == "" {
		return "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var k knownRoot
	if json.Unmarshal(raw, &k) != nil {
		return "", false
	}
	return k.Root, true
}

// saveRoot keeps conversation id's root, which never changes, in
// tmux-agent's runtime folder: each hook is a process of its own.
func saveRoot(id, root string, getenv func(string) string) {
	path := knownRootPath(id, getenv)
	if path == "" {
		return
	}
	data, err := json.Marshal(knownRoot{Root: root})
	if err != nil {
		return
	}
	writeRuntimeFile(path, data)
}

// lsEnv returns a getenv backed by getenv first, falling back to the cached
// language server endpoint saved by hooks for session.
func lsEnv(session string, getenv func(string) string) func(string) string {
	if getenv != nil && getenv("ANTIGRAVITY_LS_ADDRESS") != "" && getenv("ANTIGRAVITY_CSRF_TOKEN") != "" {
		return getenv
	}
	path := lsEndpointPath(session, getenv)
	if path == "" {
		return getenv
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return getenv
	}
	var ep lsEndpoint
	if json.Unmarshal(raw, &ep) != nil || ep.Addr == "" || ep.Token == "" {
		return getenv
	}
	return func(k string) string {
		switch k {
		case "ANTIGRAVITY_LS_ADDRESS":
			return ep.Addr
		case "ANTIGRAVITY_CSRF_TOKEN":
			return ep.Token
		}
		if getenv != nil {
			return getenv(k)
		}
		return ""
	}
}

type conversation struct {
	ID       string `json:"id"`
	Metadata struct {
		ParentConversationID string `json:"parentConversationId"`
		RootConversationID   string `json:"rootConversationId"`
	} `json:"metadata"`
	State struct {
		RunState   string `json:"runState"`
		UpdateTime string `json:"updateTime"`
	} `json:"state"`
}

// callConversationService invokes one method on the local Antigravity
// language server's ConversationService over Connect HTTP+JSON. ok is false
// when the server address or CSRF token is absent from getenv.
func callConversationService(ctx context.Context, method string, timeout time.Duration, getenv func(string) string, reqBody []byte) (respBody []byte, ok bool, err error) {
	if getenv == nil {
		return nil, false, nil
	}
	addr := getenv("ANTIGRAVITY_LS_ADDRESS")
	token := getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || token == "" {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := "http://" + addr + "/product.v1.ConversationService/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(reqBody))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("X-Antigravity-Csrf-Token", token)
	resp, err := lsHTTPClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("%s: status %d", method, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false, err
	}
	return body, true, nil
}

func getConversation(ctx context.Context, id string, getenv func(string) string) (conversation, bool) {
	body, err := json.Marshal(struct {
		ConversationID string `json:"conversationId"`
	}{ConversationID: id})
	if err != nil {
		return conversation{}, false
	}
	raw, ok, err := callConversationService(ctx, "GetConversation", apiTimeout, getenv, body)
	if err != nil || !ok {
		return conversation{}, false
	}
	var conv conversation
	if json.Unmarshal(raw, &conv) != nil {
		return conversation{}, false
	}
	return conv, true
}

func listChildConversations(ctx context.Context, parentID string, getenv func(string) string) ([]conversation, bool) {
	body, err := json.Marshal(struct {
		ParentConversationID string `json:"parentConversationId"`
		PageSize             int    `json:"pageSize"`
	}{ParentConversationID: parentID, PageSize: 100})
	if err != nil {
		return nil, false
	}
	raw, ok, err := callConversationService(ctx, "ListConversations", apiTimeout, getenv, body)
	if err != nil || !ok {
		return nil, false
	}
	var resp struct {
		Conversations []conversation `json:"conversations"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return nil, false
	}
	return resp.Conversations, true
}
