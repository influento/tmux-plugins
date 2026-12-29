package agent

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

type fakeSendTmux struct {
	loaded   []string
	runCalls [][]string
	runCtxs  []context.Context
	runErr   error
}

func (f *fakeSendTmux) LoadBuffer(ctx context.Context, name string, data []byte) error {
	f.loaded = append(f.loaded, name)
	return nil
}

func (f *fakeSendTmux) Run(ctx context.Context, args ...string) (string, error) {
	f.runCalls = append(f.runCalls, slices.Clone(args))
	f.runCtxs = append(f.runCtxs, ctx)
	if len(f.runCalls) == 1 && f.runErr != nil {
		return "", f.runErr
	}
	return "", nil
}

func (f *fakeSendTmux) Output(ctx context.Context, args ...string) (string, error) { return "", nil }

func (f *fakeSendTmux) Option(ctx context.Context, scope, target, name string) (string, bool, error) {
	return "", false, nil
}

func TestSendTextDeletesBufferOnError(t *testing.T) {
	t.Parallel()

	t.Run("unit cleanup on error with canceled context", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("can't find pane: %999")
		ft := &fakeSendTmux{runErr: wantErr}
		env := &Env{Tmux: ft}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := env.SendText(ctx, Generic("fake"), "%999", "hello")
		if !errors.Is(err, wantErr) {
			t.Fatalf("SendText err = %v, want %v", err, wantErr)
		}
		if len(ft.loaded) != 1 {
			t.Fatalf("LoadBuffer calls = %d, want 1", len(ft.loaded))
		}
		if len(ft.runCalls) != 2 {
			t.Fatalf("Run calls = %d (%v), want 2", len(ft.runCalls), ft.runCalls)
		}
		wantDel := []string{"delete-buffer", "-b", ft.loaded[0]}
		if !slices.Equal(ft.runCalls[1], wantDel) {
			t.Errorf("cleanup Run = %v, want %v", ft.runCalls[1], wantDel)
		}
		if ft.runCtxs[1].Err() != nil {
			t.Errorf("cleanup ctx err = %v, want non-canceled context", ft.runCtxs[1].Err())
		}
	})

	t.Run("unit no extra delete on success", func(t *testing.T) {
		t.Parallel()
		ft := &fakeSendTmux{}
		env := &Env{Tmux: ft}

		if err := env.SendText(context.Background(), Generic("fake"), "%1", "hello"); err != nil {
			t.Fatalf("SendText err = %v, want nil", err)
		}
		if len(ft.runCalls) != 1 {
			t.Fatalf("Run calls = %d (%v), want 1", len(ft.runCalls), ft.runCalls)
		}
	})

	t.Run("real tmux server has no leaked buffer", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		env := &Env{Tmux: s.Client}

		err := env.SendText(context.Background(), Generic("fake"), "%999", "secret prompt")
		if err == nil {
			t.Fatal("SendText to missing pane succeeded, want error")
		}
		out, _ := s.Client.Output(context.Background(), "list-buffers")
		if out != "" {
			t.Errorf("list-buffers after failed SendText = %q, want empty", out)
		}
	})
}

// echoNamer is a Namer whose rename is the name itself.
type echoNamer struct{ spec.Generic }

func (echoNamer) Named([]string) string                               { return "" }
func (echoNamer) WithName(args []string, _ string) []string           { return args }
func (echoNamer) Ready(int, string, string, func(string) string) bool { return true }

func (echoNamer) RenameInput(name string) string { return name }

func TestTypeNameDoesNotRetryControlCharacter(t *testing.T) {
	t.Parallel()
	again := time.NewTimer(time.Hour)
	defer again.Stop()
	again.Stop()
	ft := &fakeSendTmux{}
	env := &Env{Tmux: ft, Pane: "%1"}
	w := &watchState{a: echoNamer{}, process: 1, processAt: time.Now(), again: again}

	if err := env.typeName(context.Background(), w, live{name: "proj\nb"}); err != nil {
		t.Fatalf("typeName err = %v, want nil", err)
	}
	if again.Stop() {
		t.Error("typeName asked for another look, want none: the name can never be typed")
	}
	if len(ft.loaded) != 0 || len(ft.runCalls) != 0 {
		t.Errorf("typeName typed the name: buffers %v, runs %v", ft.loaded, ft.runCalls)
	}
}
