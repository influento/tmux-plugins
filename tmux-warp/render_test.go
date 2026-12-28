package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"
)

func TestRenderOverlayBufferLabelPastEOL(t *testing.T) {
	// "abcde" is 5 runes (cols 0-4). A match at the last column with a 2-char
	// label "jf" occupies cols 4 and 5 — col 5 is past end-of-line. Both label
	// characters must still appear (the pre-fix loop stopped at the line end and
	// dropped the tail). Content has no 'j'/'f' and the ANSI color codes are
	// digits-only, so these letters can only come from the label.
	content := []string{"abcde"}
	matches := []Match{{Pos: Position{Row: 0, Col: 4}, Label: "jf"}}

	out := renderOverlayBuffer(content, matches, 1, 80, 1)

	if !strings.Contains(out, "j") {
		t.Errorf("label head 'j' missing: %q", out)
	}
	if !strings.Contains(out, "f") {
		t.Errorf("label tail 'f' (past end-of-line) missing: %q", out)
	}
}

func TestRenderOverlayBufferBasics(t *testing.T) {
	content := []string{"abcde"}
	matches := []Match{{Pos: Position{Row: 0, Col: 2}, Label: "j"}}

	out := renderOverlayBuffer(content, matches, 1, 80, 1)

	if !strings.Contains(out, colorDim) {
		t.Errorf("expected dimmed content, got %q", out)
	}
	if !strings.Contains(out, "j") {
		t.Errorf("expected label 'j', got %q", out)
	}
	if strings.Contains(out, "\n") {
		t.Errorf("single-row overlay should have no line break: %q", out)
	}
}

// overlayCells decodes an overlay row into its visible runes and the colour each is
// drawn in: colorHit, colorDim, or "label" for any label colour.
func overlayCells(t *testing.T, out string) (text string, styles []string) {
	t.Helper()
	// colorHit is also the green label colour; it decodes as "hit". The
	// cases use labels in other colours.
	known := map[string]string{}
	for _, c := range labelColors {
		known[c] = "label"
	}
	known[colorDim], known[colorHit], known[colorRst] = "dim", "hit", "rst"
	style := ""
	var b strings.Builder
	for i := 0; i < len(out); {
		if out[i] == '\x1b' {
			best := ""
			for seq := range known {
				if strings.HasPrefix(out[i:], seq) && len(seq) > len(best) {
					best = seq
				}
			}
			if best == "" {
				t.Fatalf("unknown escape at %d in %q", i, out)
			}
			style = known[best]
			i += len(best)
			continue
		}
		r, n := utf8.DecodeRuneInString(out[i:])
		b.WriteRune(r)
		styles = append(styles, style)
		i += n
	}
	return b.String(), styles
}

// The overlay keeps every column of the row: labels replace the head of
// their match, the rest of the match stays, highlighted, and the text after
// it stays in place.
func TestRenderOverlayKeepsEveryColumn(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		matches    []Match
		queryLen   int
		wantText   string
		wantStyles string // one letter per cell: l(abel), h(it), d(im)
	}{
		{
			"word query", "say hello world",
			[]Match{{Pos: Position{Col: 4}, Label: "j"}},
			5,
			"say jello world", "ddddlhhhhdddddd",
		},
		{
			"two matches, two-char labels", "foo bar foo",
			[]Match{
				{Pos: Position{Col: 0}, Label: "jj"}, {Pos: Position{Col: 8}, Label: "jf"},
			},
			3,
			"jjo bar jfo", "llhdddddllh",
		},
		{
			"overlapping matches", "aaa",
			[]Match{
				{Pos: Position{Col: 0}, Label: "j"}, {Pos: Position{Col: 1}, Label: "f"},
			},
			2,
			"jfa", "llh",
		},
		{
			"dense multi-char labels skip overlap", "aaa",
			[]Match{
				{Pos: Position{Col: 0}, Label: "jj"},
				{Pos: Position{Col: 1}, Label: "jf"},
				{Pos: Position{Col: 2}, Label: "jh"},
			},
			1,
			"jjjh", "llll",
		},
		{
			"dense multi-char label skips left overlap", "aaa",
			[]Match{
				{Pos: Position{Col: 1}, Label: "jj"},
				{Pos: Position{Col: 0}, Label: "jf"},
			},
			1,
			"ajj", "hll",
		},
	}
	letter := map[string]byte{"label": 'l', "hit": 'h', "dim": 'd'}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, styles := overlayCells(t, renderOverlayBuffer([]string{tc.line}, tc.matches, tc.queryLen, 80, 1))
			var got []byte
			for _, s := range styles {
				got = append(got, letter[s])
			}
			if text != tc.wantText || string(got) != tc.wantStyles {
				t.Errorf("overlay = %q styles %q, want %q styles %q", text, got, tc.wantText, tc.wantStyles)
			}
		})
	}
}

// A label takes one screen column for each of its characters, at the column
// where its match starts, and the text after it stays in its columns: a wide
// rune under a label gives up both of its columns, and a combining mark goes
// with its base rune.
func TestRenderOverlayKeepsScreenColumns(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		matches  []Match
		wantText string
	}{
		{
			"labels on wide runes", "日本日本",
			[]Match{
				{Pos: Position{Col: 0}, Label: "j"}, {Pos: Position{Col: 2}, Label: "f"},
			},
			"j 本f 本",
		},
		{
			"label tail on half a wide rune", "a日b",
			[]Match{{Pos: Position{Col: 0}, Label: "jf"}},
			"jf b",
		},
		{
			"label tail after a combining mark", "e\u0301xy",
			[]Match{{Pos: Position{Col: 0}, Label: "jf"}},
			"jfy",
		},
		{
			"label after a wide rune and a combining mark", "日e\u0301 ab",
			[]Match{{Pos: Position{Col: 4}, Label: "jf"}},
			"日e\u0301 jf",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, _ := overlayCells(t, renderOverlayBuffer([]string{tc.line}, tc.matches, 1, 80, 1))
			if text != tc.wantText {
				t.Errorf("overlay of %q = %q, want %q", tc.line, text, tc.wantText)
			}
		})
	}
}

// Every label the overlay shows is whole and starts at its match, also when
// matches stand closer together than a label is long.
func TestOverlayLabelsStayWhole(t *testing.T) {
	tests := []struct {
		name  string
		line  string
		query string
	}{
		{"doubled letter", strings.Repeat("hello ", 10), "l"},
		{"run of one letter", strings.Repeat("a", 30), "a"},
		{"overlapping word matches", strings.Repeat("a", 30), "aa"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content := []string{tc.line}
			matches := AssignLabels(labelable(content, FindMatches(content, tc.query)), 0, 0)
			if len(matches) == 0 || len(matches[0].Label) < 2 {
				t.Fatalf("%d matches with label %q, want labels of two characters", len(matches), matches[0].Label)
			}
			text, _ := overlayCells(t, renderOverlayBuffer(content, matches, utf8.RuneCountInString(tc.query), 80, 1))
			for _, m := range matches {
				if got := text[m.Pos.Col : m.Pos.Col+len(m.Label)]; got != m.Label {
					t.Errorf("label %q at column %d shows as %q in %q", m.Label, m.Pos.Col, got, text)
				}
			}
		})
	}
}

func TestRenderOverlayBufferRightEdge(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		matches    []Match
		queryLen   int
		width      int
		wantText   string
		wantStyles string
	}{
		{
			name:       "two-char label at last column shifts left",
			line:       "abcde",
			matches:    []Match{{Pos: Position{Row: 0, Col: 4}, Label: "jf"}},
			queryLen:   1,
			width:      5,
			wantText:   "abcjf",
			wantStyles: "dddll",
		},
		{
			name:       "three-char label at last column shifts left",
			line:       "abcde",
			matches:    []Match{{Pos: Position{Row: 0, Col: 4}, Label: "jfh"}},
			queryLen:   1,
			width:      5,
			wantText:   "abjfh",
			wantStyles: "ddlll",
		},
		{
			name:       "one-char label at last column stays put",
			line:       "abcde",
			matches:    []Match{{Pos: Position{Row: 0, Col: 4}, Label: "j"}},
			queryLen:   1,
			width:      5,
			wantText:   "abcdj",
			wantStyles: "ddddl",
		},
		{
			name:       "wide-rune row at right edge shifts left",
			line:       "宽宽宽宽ab",
			matches:    []Match{{Pos: Position{Row: 0, Col: 5}, Label: "jf"}},
			queryLen:   1,
			width:      10,
			wantText:   "宽宽宽宽jf",
			wantStyles: "ddddll",
		},
		{
			name:       "combining-mark row at right edge stays put",
			line:       "a\u0301bcde",
			matches:    []Match{{Pos: Position{Row: 0, Col: 5}, Label: "j"}},
			queryLen:   1,
			width:      5,
			wantText:   "a\u0301bcdj",
			wantStyles: "dddddl",
		},
		{
			name: "shifted label skips overlapping neighbor",
			line: "abcde",
			matches: []Match{
				{Pos: Position{Row: 0, Col: 4}, Label: "jj"},
				{Pos: Position{Row: 0, Col: 2}, Label: "jf"},
			},
			queryLen:   1,
			width:      5,
			wantText:   "abcjj",
			wantStyles: "ddhll",
		},
		{
			name:       "label wider than pane is skipped",
			line:       "a",
			matches:    []Match{{Pos: Position{Row: 0, Col: 0}, Label: "jf"}},
			queryLen:   1,
			width:      1,
			wantText:   "a",
			wantStyles: "h",
		},
	}

	letter := map[string]byte{"label": 'l', "hit": 'h', "dim": 'd'}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, styles := overlayCells(t, renderOverlayBuffer([]string{tc.line}, tc.matches, tc.queryLen, tc.width, 1))
			var got []byte
			for _, s := range styles {
				got = append(got, letter[s])
			}
			if text != tc.wantText || string(got) != tc.wantStyles {
				t.Errorf("overlay = %q styles %q, want %q styles %q", text, got, tc.wantText, tc.wantStyles)
			}
		})
	}

	t.Run("multi-row right-edge label keeps row width", func(t *testing.T) {
		out := renderOverlayBuffer(
			[]string{"abcde", "12345"},
			[]Match{{Pos: Position{Row: 0, Col: 4}, Label: "jf"}},
			1, 5, 2,
		)
		rows := strings.Split(out, "\n\r")
		if len(rows) != 2 {
			t.Fatalf("got %d rows, want 2: %q", len(rows), out)
		}
		row0, _ := overlayCells(t, rows[0])
		row1, _ := overlayCells(t, rows[1])
		if row0 != "abcjf" || row1 != "12345" {
			t.Errorf("rows = [%q, %q], want [\"abcjf\", \"12345\"]", row0, row1)
		}
	})
}

// A frame that reaches the terminal in parts can show half drawn. A
// seqpacket socket keeps each write apart, as a terminal does not.
func TestRenderOverlayWritesOneFrame(t *testing.T) {
	t.Parallel()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	peer := os.NewFile(uintptr(fds[1]), "peer")
	t.Cleanup(func() { _ = peer.Close() })
	r := &Renderer{ttyFile: os.NewFile(uintptr(fds[0]), "tty")}

	content := []string{"abcde", "fghij"}
	matches := []Match{{Pos: Position{Row: 1, Col: 2}, Label: "j"}}
	r.RenderOverlay(content, matches, 1, 80, 2)
	if err := r.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	var writes []string
	buf := make([]byte, 64<<10)
	for {
		n, err := peer.Read(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		writes = append(writes, string(buf[:n]))
	}

	want := "\x1b[H" + renderOverlayBuffer(content, matches, 1, 80, 2) + colorRst
	if len(writes) != 1 || writes[0] != want {
		t.Errorf("writes = %q, want one write %q", writes, want)
	}
}
