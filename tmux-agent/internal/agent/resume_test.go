package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// pastAgent stands in for an adapter whose sessions can all go on, and
// whose transcripts tell the same of each.
type pastAgent struct {
	name   string // "" is fakeagent
	failed error  // of the list of its transcripts
	files  []SessionFiles
	dir    string // the folder the sessions resume in
	reads  atomic.Int64
	// A read tells entered, then waits for release; nil for neither.
	entered chan<- struct{}
	release <-chan struct{}
}

func (p *pastAgent) Name() string    { return cmp.Or(p.name, "fakeagent") }
func (p *pastAgent) Command() string { return p.Name() }

func (p *pastAgent) Transcripts(func(string) string) ([]SessionFiles, error) {
	return p.files, p.failed
}

func (*pastAgent) ReadUsage(string, int64, []string) (spec.UsageRead, error) {
	return spec.UsageRead{}, nil
}

func (*pastAgent) ResumeArgs(session string) []string { return []string{"--resume", session} }
func (*pastAgent) ResumedSession([]string) string     { return "" }

func (p *pastAgent) Recap(string) (spec.Recap, error) {
	p.reads.Add(1)
	if p.entered != nil {
		p.entered <- struct{}{}
		<-p.release
	}
	return spec.Recap{Dir: p.dir, First: "fix the kettle", Last: "fix the kettle", At: time.Now()}, nil
}

// A list whose context ends reads no transcript more than those under way,
// and keeps what it read, and what the list before read, for the next one.
func TestPastSessionsCutShort(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	slots := runtime.GOMAXPROCS(0)
	a := &pastAgent{dir: t.TempDir()}
	transcripts := t.TempDir()
	for n := range slots + 5 {
		id := fmt.Sprintf("d%07d-1111-4222-8333-444444444444", n)
		sf := SessionFiles{Session: id, Transcript: filepath.Join(transcripts, id+".jsonl")}
		if err := os.WriteFile(sf.Transcript, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		a.files = append(a.files, sf)
	}
	runtimeDir := t.TempDir()
	e := &Env{
		Tmux:     s.Client,
		Registry: NewRegistry(a),
		Store:    &store.Store{Dir: t.TempDir()},
		Getenv:   func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": runtimeDir}[k] },
	}
	log, since := events.Log{Dir: t.TempDir()}, time.Now().Add(-time.Hour)

	// cutShort ends the list's context while as many reads as run at once
	// are under way, and gives the transcripts read.
	cutShort := func() int64 {
		t.Helper()
		entered, release := make(chan struct{}, len(a.files)), make(chan struct{})
		a.entered, a.release = entered, release
		a.reads.Store(0)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := e.PastSessions(ctx, since, log)
			done <- err
		}()
		for n := range slots {
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("the list ended after %d reads: %v", n, err)
			case <-time.After(5 * time.Second):
				t.Fatalf("%d reads under way, want %d", n, slots)
			}
		}
		cancel()
		close(release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("a list cut short: %v, want %v", err, context.Canceled)
		}
		return a.reads.Load()
	}
	// whole is a list that nothing ends.
	whole := func() int64 {
		t.Helper()
		a.entered, a.release = nil, nil
		a.reads.Store(0)
		sessions, err := e.PastSessions(context.Background(), since, log)
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) != len(a.files) {
			t.Fatalf("the list has %d sessions, want %d", len(sessions), len(a.files))
		}
		return a.reads.Load()
	}

	if got := cutShort(); got != int64(slots) {
		t.Fatalf("a list cut short read %d transcripts, want the %d under way", got, slots)
	}
	if got, want := whole(), int64(len(a.files)-slots); got != want {
		t.Fatalf("the list after one cut short read %d transcripts, want the %d not read then", got, want)
	}
	// The transcripts read first were written since: the next list reads
	// them again, and with them under way it reaches no other.
	written := time.Now().Add(-time.Minute)
	for _, sf := range a.files[:slots] {
		if err := os.Chtimes(sf.Transcript, written, written); err != nil {
			t.Fatal(err)
		}
	}
	if got := cutShort(); got != int64(slots) {
		t.Fatalf("a list cut short read %d transcripts, want the %d written since", got, slots)
	}
	if got := whole(); got != 0 {
		t.Errorf("the list after one cut short read %d transcripts, want none: all were read before", got)
	}
}

// An agent whose transcripts cannot be listed costs only its own sessions:
// the list has the other agent's, and the error names the agent.
func TestPastSessionsOneAgentFails(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	failed := errors.New("no folder of transcripts")
	broken := &pastAgent{name: "brokenagent", failed: failed}
	a := &pastAgent{dir: t.TempDir()}
	const id = "d0000000-1111-4222-8333-444444444444"
	sf := SessionFiles{Session: id, Transcript: filepath.Join(t.TempDir(), id+".jsonl")}
	if err := os.WriteFile(sf.Transcript, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a.files = []SessionFiles{sf}
	runtimeDir := t.TempDir()
	e := &Env{
		Tmux:     s.Client,
		Registry: NewRegistry(broken, a),
		Store:    &store.Store{Dir: t.TempDir()},
		Getenv:   func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": runtimeDir}[k] },
	}

	sessions, err := e.PastSessions(context.Background(), time.Now().Add(-time.Hour), events.Log{Dir: t.TempDir()})
	if !errors.Is(err, failed) || !strings.Contains(fmt.Sprint(err), "brokenagent") {
		t.Errorf("the list's error is %v, want %q of brokenagent", err, failed)
	}
	if len(sessions) != 1 || sessions[0].Agent != "fakeagent" || sessions[0].Session != id {
		t.Errorf("the list is %+v, want fakeagent's session %s", sessions, id)
	}
}
