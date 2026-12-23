package claude

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// contextTail is how much of a transcript's end Context reads: the last
// model call is there unless a tool result past this size came after it.
const contextTail = 1 << 20

// contextWindow is the window of a model no catalog lists.
const contextWindow int64 = 1_000_000

// Claude Code caches the model catalog its server sends, one file per
// account, in this folder below its own; a file with this ending is the
// catalog for Claude Code itself.
const (
	catalogDir    = "cache/model-catalog"
	catalogSuffix = "-cc.json"
)

// Claude Code compacts below the window: it keeps room for the answer
// (the model's output limit, at most 20,000 tokens; every model's limit is
// higher) and a buffer of 13,000 more. Its "% until auto-compact" counts
// down to that point.
const (
	outputReserve int64 = 20_000
	compactBuffer int64 = 13_000
)

// managedSettings is the settings file an administrator sets; it wins over
// every other.
var managedSettings = "/etc/claude-code/managed-settings.json"

// Context reads the tokens of the main agent's last model call (input,
// cache written and cache read: what the next call sends again) or, after
// a compaction, the tokens it left. The limit is where Claude Code
// compacts: its autoCompactWindow setting, capped by the context window,
// less the output reserve and the buffer. The window is the one Claude Code
// gave its status line command, else what the model catalog gives that
// call's model.
func (c Claude) Context(transcript, cwd, start string, window int64, getenv func(string) string) (used, limit int64, ok bool) {
	used, model, ok := c.ContextUsed(transcript)
	if !ok {
		return 0, 0, false
	}
	return used, c.ContextLimit(model, cwd, start, window, getenv), true
}

// ContextUsed reads the tokens, and the model, of that call.
func (Claude) ContextUsed(transcript string) (used int64, model string, ok bool) {
	return lastContext(tailLines(transcript, contextTail))
}

// ContextLimit is where Claude Code compacts a session of model.
func (Claude) ContextLimit(model, cwd, start string, window int64, getenv func(string) string) int64 {
	return contextLimit(projectOf(cwd, start, getenv), model, window, getenv)
}

// ReadStatus reads the input Claude Code gives its status line command:
// context_window_size is the window it counts the session's model with, an
// opt-in to the long window and what it holds the account to included.
// rate_limits is absent or null before the session's first answer (2.1.333).
func (Claude) ReadStatus(input []byte) (agent.Status, bool) {
	var in struct {
		Session string `json:"session_id"`
		Context struct {
			Size int64 `json:"context_window_size"`
		} `json:"context_window"`
		Workspace struct {
			Project string `json:"project_dir"`
		} `json:"workspace"`
		Limits struct {
			FiveHour statusLimit `json:"five_hour"`
			SevenDay statusLimit `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(input, &in) != nil {
		return agent.Status{}, false
	}
	s := agent.Status{
		Session: in.Session, Window: max(in.Context.Size, 0), Project: in.Workspace.Project,
		FiveHour: in.Limits.FiveHour.limit(), SevenDay: in.Limits.SevenDay.limit(),
	}
	if s.Session == "" || (s.Window == 0 && s.FiveHour == nil && s.SevenDay == nil) {
		return agent.Status{}, false
	}
	return s, true
}

// statusLimit is one of the account's limits as the status line tells it.
type statusLimit struct {
	Used   *float64 `json:"used_percentage"`
	Resets int64    `json:"resets_at"` // unix seconds
}

func (l statusLimit) limit() *store.Limit {
	if l.Used == nil {
		return nil
	}
	out := &store.Limit{Used: *l.Used}
	if l.Resets > 0 {
		at := time.Unix(l.Resets, 0).UTC()
		out.Resets = &at
	}
	return out
}

// projectOf is the folder Claude Code started in, which it gives its hooks
// as CLAUDE_PROJECT_DIR; a watcher knows it as the folder of the agent's
// process, and the session's cwd, which follows cd and worktrees, stands
// in only without either.
func projectOf(cwd, start string, getenv func(string) string) string {
	return or(getenv("CLAUDE_PROJECT_DIR"), or(start, cwd))
}

// lastContext finds, from the end, the main agent's last model call or
// compaction, and the model of that call; after a compaction, of the last
// call before it.
func lastContext(lines [][]byte) (used int64, model string, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"compact_boundary"`)) {
			continue
		}
		var e struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			Sidechain bool   `json:"isSidechain"`
			Compact   *struct {
				Post int64 `json:"postTokens"`
			} `json:"compactMetadata"`
			Message struct {
				Model string `json:"model"`
				Usage *struct {
					Input      int64 `json:"input_tokens"`
					CacheWrite int64 `json:"cache_creation_input_tokens"`
					CacheRead  int64 `json:"cache_read_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain {
			continue
		}
		switch {
		case e.Type == "assistant" && e.Message.Usage != nil:
			u := e.Message.Usage
			if n := u.Input + u.CacheWrite + u.CacheRead; n > 0 && e.Message.Model != "<synthetic>" {
				if !ok {
					used = n
				}
				return used, e.Message.Model, true
			}
			// A message Claude Code wrote itself (an API error, an
			// interrupt): no model call, so look further back.
		case e.Type == "system" && e.Subtype == "compact_boundary" && !ok:
			if e.Compact == nil || e.Compact.Post <= 0 {
				// What was before the compaction no longer counts.
				return 0, "", false
			}
			used, ok = e.Compact.Post, true
		}
	}
	return used, "", ok
}

// autoCompactEnv is the variable that sets where Claude Code compacts,
// over every settings file.
const autoCompactEnv = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

// contextLimit is where Claude Code compacts, less the output reserve and
// the buffer: the window (the status line's, else the catalog's), capped
// by the first that sets a size: the variable, then the settings files as
// Claude Code merges them, the strongest first, the model's own setting
// before the top-level one. "auto" there is the default: the catalog's
// default_auto_compact_window for the model, else the window.
func contextLimit(project, model string, window int64, getenv func(string) string) int64 {
	catalog := modelCatalog(model, getenv)
	if window <= 0 {
		window = catalog.window
	}
	at, set := compactSize(getenv(autoCompactEnv))
	if set && at == 0 {
		set = false // the variable takes a size only
	}
	if !set {
		at = compactSetting(settingsFiles(project, getenv), model)
	}
	if at == 0 { // auto, or nothing set
		at = catalog.autoCompact
	}
	if at > 0 {
		window = min(window, at)
	}
	return window - outputReserve - compactBuffer
}

// compactSetting reads the size the settings files set, 0 for auto or
// none: the model's own setting in the strongest file that has one, else
// the top-level one. A file that cannot be read counts for nothing.
func compactSetting(files []string, model string) int64 {
	var own, top []json.RawMessage
	for _, path := range files {
		var s struct {
			AutoCompactWindow json.RawMessage `json:"autoCompactWindow"`
			ModelSettings     map[string]struct {
				AutoCompactWindow json.RawMessage `json:"autoCompactWindow"`
			} `json:"modelSettings"`
		}
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &s) != nil {
			continue
		}
		own = append(own, s.ModelSettings[model].AutoCompactWindow)
		top = append(top, s.AutoCompactWindow)
	}
	for _, raw := range append(own, top...) {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw) // a number
		}
		if size, set := compactSize(text); set {
			return size
		}
	}
	return 0
}

// compactSize reads a size as Claude Code takes it: tokens, or thousands
// with a k ("300k"); "auto" is set, with size 0. One it cannot use counts
// as not set.
func compactSize(text string) (size int64, set bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "auto" {
		return 0, true
	}
	scale := int64(1)
	if t, ok := strings.CutSuffix(text, "k"); ok {
		text, scale = t, 1000
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/scale {
		return 0, false
	}
	return n * scale, true
}

// catalogModel is what Claude Code's model catalog says of a model.
type catalogModel struct {
	window      int64 // the most it takes
	autoCompact int64 // where Claude Code compacts unless a setting says; 0 for the window
}

// modelCatalog reads a model from the newest catalog that lists it. The
// catalog says the most the model takes: Claude Code can count with less
// (a model whose long window is an opt-in, an account it holds to less),
// which only its status line tells.
func modelCatalog(model string, getenv func(string) string) catalogModel {
	out := catalogModel{window: contextWindow}
	dir := filepath.Join(configDir(getenv), catalogDir)
	if !filepath.IsAbs(dir) {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out // no catalog: an older Claude Code, or none fetched yet
	}
	newest := int64(-1)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), catalogSuffix) {
			continue
		}
		var c struct {
			FetchedAt int64 `json:"fetchedAt"`
			Catalog   struct {
				Config struct {
					Models []struct {
						ID      string `json:"id"`
						Runtime struct {
							MaxInput    int64 `json:"max_input_tokens"`
							AutoCompact int64 `json:"default_auto_compact_window"`
						} `json:"runtime"`
					} `json:"models"`
				} `json:"config"`
			} `json:"catalog"`
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil || json.Unmarshal(data, &c) != nil || c.FetchedAt <= newest {
			continue // unreadable or older: another catalog decides
		}
		for _, m := range c.Catalog.Config.Models {
			if m.ID == model && m.Runtime.MaxInput > 0 {
				out = catalogModel{window: m.Runtime.MaxInput, autoCompact: max(m.Runtime.AutoCompact, 0)}
				newest = c.FetchedAt
			}
		}
	}
	return out
}

// settingsFiles are Claude Code's settings files, the strongest first. A
// folder that is not absolute is left out.
func settingsFiles(project string, getenv func(string) string) []string {
	files := []string{managedSettings}
	if filepath.IsAbs(project) {
		files = append(files,
			filepath.Join(project, ".claude", "settings.local.json"),
			filepath.Join(project, ".claude", "settings.json"))
	}
	config := getenv("CLAUDE_CONFIG_DIR")
	if !filepath.IsAbs(config) {
		config = filepath.Join(getenv("HOME"), ".claude")
	}
	if filepath.IsAbs(config) {
		files = append(files, filepath.Join(config, "settings.json"))
	}
	return files
}
