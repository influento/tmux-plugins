// Package events keeps tmux-agent's timeline of what it saw and did around
// the agent sessions: one JSON line per event in events.jsonl, which moves
// to events.jsonl.old past a size. It holds no prompt or answer text: each
// line names its session, whose transcript the agent keeps.
package events

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
)

// Version is the lines' v: a reader of a newer one knows of fields this
// one does not.
const Version = 1

// File is the log's name in tmux-agent's state folder.
const File = "events.jsonl"

// Limit is the size past which the log moves to File.old: 2 to 6 weeks of
// 1,000 to 3,000 lines a day.
const Limit = 16 << 20

// The events.
const (
	FlagChanged   = "flag"           // From, To: states; Reason
	SessionStart  = "session.start"  // Transcript; Reason: how it started
	SessionEnd    = "session.end"    // Reason: how it ended
	SendTyped     = "send.typed"     // From, To: windows
	SendHeld      = "send.held"      // From, To: windows; Reason: what holds it
	SendDropped   = "send.dropped"   // From, To: windows; Reason
	SendReceived  = "send.received"  // From: the sender's window
	AgentStarted  = "agent.start"    // From: the owner's window; Task
	AgentClosed   = "agent.close"    // Window: the window closed; no pane
	AgentAdopted  = "agent.adopt"    // To: the new owner's window
	AgentOrphaned = "agent.orphaned" // From: the owner that ended
	TaskBound     = "task.bind"      // Task
	TaskEnded     = "task.end"       // Task
	MoveStep      = "move"           // Step; From, To: sessions; Reason
	Compaction    = "compact"        // Step; Reason
	WarmPing      = "warm"           // Step; Reason
	Renamed       = "rename"         // From, To: names
	BoxLeftover   = "box.leftover"   // Reason: commands left running at session end
	ScheduleAdded = "schedule.add"   // From: the window that set it; To: the agent's; Reason: its id and time
	ScheduleTaken = "schedule.taken" // From, To; Reason: its id
	ScheduleGone  = "schedule.rm"    // From, To; Reason: its id
	ScheduleFail  = "schedule.fail"  // From, To; Reason: its id and why
)

// Event is one line of the log.
type Event struct {
	V       int       `json:"v"`
	At      time.Time `json:"at"`
	Kind    string    `json:"event"`
	Pane    string    `json:"pane,omitempty"`
	Window  string    `json:"window,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Session string    `json:"session,omitempty"`
	// By is the part of tmux-agent that saw it: the subcommand (hook,
	// watch, send, run, ...), or sweep.
	By         string `json:"by,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	Step       string `json:"step,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Task       string `json:"task,omitempty"`
}

// Log is the log in Dir, which moves to .old past Limit bytes.
type Log struct {
	Dir   string
	Limit int64
}

// Append writes e as a line, its version set. Best effort: a failure here
// never fails the caller.
func (l Log) Append(e Event) {
	if l.Dir == "" {
		return
	}
	e.V = Version
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	applog.Append(filepath.Join(l.Dir, File), l.Limit, string(b))
}

// Read returns the lines of File.old, then File's, oldest first, each
// with its text as written; a line that is no JSON is skipped.
func (l Log) Read() ([]Line, error) {
	var out []Line
	for _, name := range []string{File + ".old", File} {
		lines, err := readFile(filepath.Join(l.Dir, name))
		if err != nil {
			return nil, err
		}
		out = append(out, lines...)
	}
	return out, nil
}

// Line is a line of the log, read.
type Line struct {
	Event
	Raw string
}

// Fill gives each line of a pane the window of the pane's last line that
// named one, where it names none (a line written after the pane was gone,
// or by a part that knows only the pane), and the session and agent of
// the pane's session, from the last line that named it until its end.
func Fill(lines []Line) {
	type known struct{ window, agent, session string }
	panes := map[string]known{}
	for i := range lines {
		l := &lines[i]
		if l.Pane == "" {
			continue
		}
		k := panes[l.Pane]
		if l.Window == "" {
			l.Window = k.window
		}
		if l.Session == "" && k.session != "" && (l.Agent == "" || l.Agent == k.agent) {
			l.Session, l.Agent = k.session, k.agent
		}
		if l.Window != "" {
			k.window = l.Window
		}
		switch {
		case l.Kind == SessionEnd:
			k.session, k.agent = "", ""
		case l.Session != "":
			k.session, k.agent = l.Session, l.Agent
		}
		panes[l.Pane] = k
	}
}

func readFile(path string) ([]Line, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read only: the close tells nothing
	var out []Line
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		out = append(out, Line{Event: e, Raw: sc.Text()})
	}
	return out, sc.Err()
}
