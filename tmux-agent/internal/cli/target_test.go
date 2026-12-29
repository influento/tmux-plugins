package cli

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
)

func TestTargetArg(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, own string
		args      []string
		want      string
		wantErr   bool
	}{
		{name: "given", own: "%1", args: []string{"win-a"}, want: "win-a"},
		{name: "own pane", own: "%1", want: "%1"},
		{name: "outside tmux", wantErr: true},
		{name: "empty is not the own pane", own: "%1", args: []string{""}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newApp(io.Discard, io.Discard, func(k string) string {
				return map[string]string{"TMUX_PANE": tc.own}[k]
			})
			got, err := a.targetArg(tc.args)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("targetArg(%q) = %q, %v; want %q, error %v", tc.args, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestMapAgentErr(t *testing.T) {
	t.Parallel()
	other := errors.New("boom")
	wrappedBusy := fmt.Errorf("%w: draft in box", handoff.ErrAgentBusy)
	for _, tc := range []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
		wantSame error
	}{
		{name: "nil", err: nil},
		{name: "no agent runs", err: agent.ErrNoAgentRuns, wantCode: exitNoAgent, wantMsg: "no agent runs in win-a"},
		{name: "closing", err: agent.ErrClosing, wantCode: exitNoAgent, wantMsg: "win-a: " + agent.ErrClosing.Error()},
		{name: "busy", err: handoff.ErrAgentBusy, wantCode: exitBusy, wantMsg: handoff.ErrAgentBusy.Error()},
		{name: "wrapped busy", err: wrappedBusy, wantCode: exitBusy, wantMsg: wrappedBusy.Error()},
		{name: "not compacted", err: handoff.ErrNotCompacted, wantCode: exitNoTurn, wantMsg: handoff.ErrNotCompacted.Error()},
		{name: "not cleared", err: agent.ErrNotCleared, wantCode: exitNoTurn, wantMsg: agent.ErrNotCleared.Error()},
		{name: "other", err: other, wantSame: other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := mapAgentErr("win-a", tc.err)
			if tc.err == nil {
				if got != nil {
					t.Fatalf("mapAgentErr(nil) = %v, want nil", got)
				}
				return
			}
			if tc.wantSame != nil {
				if !errors.Is(got, tc.wantSame) {
					t.Fatalf("mapAgentErr(%v) = %v, want %v", tc.err, got, tc.wantSame)
				}
				if ce, ok := errors.AsType[*codeError](got); ok {
					t.Fatalf("mapAgentErr(%v) wrapped as codeError %+v", tc.err, ce)
				}
				return
			}
			ce, ok := errors.AsType[*codeError](got)
			if !ok || ce.code != tc.wantCode || ce.msg != tc.wantMsg {
				t.Fatalf("mapAgentErr(%v) = %v, want exit %d %q", tc.err, got, tc.wantCode, tc.wantMsg)
			}
		})
	}
}
