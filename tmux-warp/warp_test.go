package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	enterAltScreen = "\x1b[?1049h"
	exitAltScreen  = "\x1b[?1049l"
)

// fileRenderer draws into a file in place of a pane's terminal; written
// returns all it drew.
func fileRenderer(t *testing.T) (r *Renderer, written func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tty")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := newRenderer(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("close renderer: %v", err)
		}
	})
	return r, func() string {
		t.Helper()
		out, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
}

// typedKeys answers the label prompt with one key of keys a call, then as a
// prompt that ended without a key, with err.
func typedKeys(keys string, err error) func(string) (byte, bool, error) {
	return func(string) (byte, bool, error) {
		if keys == "" {
			return 0, false, err
		}
		k := keys[0]
		keys = keys[1:]
		return k, true, nil
	}
}

// labelOf is the label the overlay gives the match at pos. The pane is on the
// normal screen with the cursor at its origin: only the alternate-screen path
// asks tmux for anything.
func labelOf(t *testing.T, positions []Position, pos Position) string {
	t.Helper()
	for _, m := range AssignLabels(positions, 0, 0) {
		if m.Pos == pos {
			return m.Label
		}
	}
	t.Fatalf("no match at %+v", pos)
	return ""
}

func TestPickLabel(t *testing.T) {
	t.Parallel()
	two := []string{"one foo", "two foo"}
	many := []string{"a a a a a a a a a a a a"} // more matches than label keys: two-key labels
	errPrompt := errors.New("no server")

	tests := []struct {
		name    string
		content []string
		query   string
		keys    string    // typed at the prompt; with want, the label of that match instead
		keyErr  error     // the prompt's error once the keys are used up
		want    *Position // nil: no match picked
	}{
		{name: "label of a match", content: two, query: "foo", want: &Position{Row: 1, Col: 4}},
		{name: "two-key label", content: many, query: "a", want: &Position{Row: 0, Col: 20}},
		{name: "key that is no label", content: two, query: "foo", keys: "x"},
		{name: "prompt ends without a key", content: two, query: "foo"},
		{name: "prompt fails", content: two, query: "foo", keyErr: errPrompt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, written := fileRenderer(t)
			positions := FindMatches(tt.content, tt.query)
			ps := &PaneState{PaneWidth: 80, PaneHeight: len(tt.content)}
			keys := tt.keys
			if tt.want != nil {
				keys = labelOf(t, positions, *tt.want)
			}

			got, ok, err := pickLabel(t.Context(), r, ps, tt.content, tt.query, positions, typedKeys(keys, tt.keyErr))

			if !errors.Is(err, tt.keyErr) {
				t.Errorf("error = %v, want %v", err, tt.keyErr)
			}
			switch {
			case tt.want == nil && ok:
				t.Errorf("picked %+v, want no match", got.Pos)
			case tt.want != nil && (!ok || got.Pos != *tt.want):
				t.Errorf("picked %+v, want %+v", got, *tt.want)
			}
			out := written()
			if !strings.HasPrefix(out, enterAltScreen) || !strings.HasSuffix(out, exitAltScreen) {
				t.Errorf("overlay not drawn on the alternate screen and taken off again: %q", out)
			}
		})
	}
}

// A panic while the overlay shows must not leave the pane on the overlay's
// screen.
func TestPickLabelRestoresScreenOnPanic(t *testing.T) {
	t.Parallel()
	r, written := fileRenderer(t)
	content := []string{"one foo", "two foo"}
	positions := FindMatches(content, "foo")
	ps := &PaneState{PaneWidth: 80, PaneHeight: len(content)}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("pickLabel did not pass the panic on")
			}
		}()
		got, ok, err := pickLabel(t.Context(), r, ps, content, "foo", positions, func(string) (byte, bool, error) {
			panic("key reader broke")
		})
		t.Errorf("pickLabel returned %v, %v, %v, want a panic", got, ok, err)
	}()

	if out := written(); !strings.HasSuffix(out, exitAltScreen) {
		t.Errorf("screen not restored after the panic: %q", out)
	}
}

// In copy mode, labels are ranked from the copy-mode cursor, not the program's
// cursor underneath.
func TestPickLabelRanksFromCopyCursor(t *testing.T) {
	t.Parallel()
	r, _ := fileRenderer(t)
	content := []string{"top foo", "", "", "", "", "bottom foo"}
	positions := FindMatches(content, "foo")
	ps := &PaneState{
		PaneWidth:     80,
		PaneHeight:    len(content),
		CursorX:       7,
		CursorY:       5, // program cursor next to "bottom foo"
		CopyCursorX:   4,
		CopyCursorY:   0, // copy-mode cursor on "top foo"
		HasCopyCursor: true,
		InCopyMode:    true,
	}

	got, ok, err := pickLabel(t.Context(), r, ps, content, "foo", positions, typedKeys(string(labelKeys[0]), nil))
	if err != nil {
		t.Fatalf("pickLabel: %v", err)
	}
	want := Position{Row: 0, Col: 4}
	if !ok || got.Pos != want {
		t.Errorf("first label picked %+v, want %+v (nearest to copy cursor)", got, want)
	}
}
