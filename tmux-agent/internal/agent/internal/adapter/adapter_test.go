package adapter

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

func TestFields(t *testing.T) {
	t.Parallel()
	var f Fields
	raw := `{"s":"a\nb","num":42,"bool":true,"null":null,"obj":{"k":"v"},"arr":[1],"questions":[{"question":"why?"}]}`
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		t.Fatal(err)
	}
	if got := f.Str("s"); got != "a b" {
		t.Errorf("Str(s) = %q, want %q", got, "a b")
	}
	if got := f.RawStr("s"); got != "a\nb" {
		t.Errorf("RawStr(s) = %q, want %q", got, "a\nb")
	}
	if got := f.Str("num"); got != "42" {
		t.Errorf("Str(num) = %q, want 42", got)
	}
	if got, ok := f.Num("num"); !ok || got != 42 {
		t.Errorf("Num(num) = (%d, %v), want (42, true)", got, ok)
	}
	if _, ok := f.Num("s"); ok {
		t.Error("Num(s) = ok, want false")
	}
	if got, ok := f.Bool("bool"); !ok || !got {
		t.Errorf("Bool(bool) = (%v, %v), want (true, true)", got, ok)
	}
	if _, ok := f.Bool("s"); ok {
		t.Error("Bool(s) = ok, want false")
	}
	if got := f.Str("null"); got != "" {
		t.Errorf("Str(null) = %q, want empty", got)
	}
	if got := f.Str("obj"); got != "" {
		t.Errorf("Str(obj) = %q, want empty", got)
	}
	if got := f.Str("arr"); got != "" {
		t.Errorf("Str(arr) = %q, want empty", got)
	}
	if got := f.Obj("obj").Str("k"); got != "v" {
		t.Errorf("Obj(obj).Str(k) = %q, want v", got)
	}
	if got := f.Question(); got != "why?" {
		t.Errorf("Question() = %q, want why?", got)
	}
}

func TestRoleFlag(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--agent", "wb-reviewer"}, "wb-reviewer"},
		{[]string{"--agent=code.review:1"}, "code.review:1"},
		{[]string{"--agent", "first", "--agent", "second"}, "second"},
		{[]string{"--", "--agent", "ignored"}, ""},
		{[]string{"--agent", "-bad"}, ""},
		{[]string{"--agent", "has space"}, ""},
		{[]string{"--agent"}, ""},
	}
	for _, tc := range cases {
		if got := RoleFlag(tc.args); got != tc.want {
			t.Errorf("RoleFlag(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestTextHelpers(t *testing.T) {
	t.Parallel()
	if got := TruncRunes("héllo", 3); got != "hél" {
		t.Errorf("TruncRunes = %q, want hél", got)
	}
	if got := FirstLine("  first line \n second "); got != "first line" {
		t.Errorf("FirstLine = %q, want first line", got)
	}
	if got := StripControl("a\x00b\tc\x1bd"); got != "abcd" {
		t.Errorf("StripControl = %q, want abcd", got)
	}
	if got := TitleFrom("ok so let's add tests for jump."); got != "add tests for" {
		t.Errorf("TitleFrom = %q, want %q", got, "add tests for")
	}
	if got := StripSGR("\x1b[94m>\x1b[39m hi"); got != "> hi" {
		t.Errorf("StripSGR = %q, want %q", got, "> hi")
	}
	if !IsRule("────") || IsRule("") || IsRule("──a──") {
		t.Error("IsRule mismatch")
	}
	if lvl, ok := EffortLevel("high"); !ok || lvl != 3 {
		t.Errorf("EffortLevel(high) = (%d, %v), want (3, true)", lvl, ok)
	}
	if _, ok := EffortLevel("unknown"); ok {
		t.Error("EffortLevel(unknown) = ok, want false")
	}
	name, lvl := ModelParts("opus 5.5 high")
	if name != "opus" || lvl != 3 {
		t.Errorf("ModelParts = (%q, %d), want (opus, 3)", name, lvl)
	}
	if name, lvl := ModelParts(""); name != "" || lvl != 0 {
		t.Errorf("ModelParts(empty) = (%q, %d), want (\"\", 0)", name, lvl)
	}
}

func TestReadTailLinesShortRead(t *testing.T) {
	t.Parallel()
	const data = "first\nsecond"
	// Stale size larger than actual reader length simulates truncation between Stat and ReadAt.
	lines := ReadTailLines(bytes.NewReader([]byte(data)), int64(len(data)+32), 1<<20)
	if len(lines) != 2 || string(lines[0]) != "first" || string(lines[1]) != "second" {
		t.Fatalf("off=0 short read = %q, want [\"first\" \"second\"]", lines)
	}

	// Partial read with off > 0 drops the cut first line and leaves no trailing zero bytes.
	const bigger = "head\nkeep1\nkeep2"
	lines = ReadTailLines(bytes.NewReader([]byte(bigger)), int64(len(bigger)+10), 24)
	if len(lines) != 2 || string(lines[0]) != "keep1" || string(lines[1]) != "keep2" {
		t.Fatalf("off>0 short read = %q, want [\"keep1\" \"keep2\"]", lines)
	}

	// File truncated before off yields no zero bytes.
	lines = ReadTailLines(bytes.NewReader([]byte("x")), 100, 10)
	for _, l := range lines {
		if bytes.Contains(l, []byte{0}) {
			t.Fatalf("truncated past off returned zero bytes: %q", lines)
		}
	}
}

func TestLastLineEnd(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "log.jsonl")
	if err := os.WriteFile(p, []byte("one\ntwo\npartial"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	end, err := LastLineEnd(f, 0)
	if err != nil || end != int64(len("one\ntwo\n")) {
		t.Fatalf("LastLineEnd(0) = (%d, %v), want %d", end, err, len("one\ntwo\n"))
	}
	end, err = LastLineEnd(f, end)
	if err != nil || end != int64(len("one\ntwo\n")) {
		t.Fatalf("LastLineEnd(after last newline) = (%d, %v), want unchanged", end, err)
	}
}

func TestTailAnswersWidens(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	// Put answer 1 before the 256 KiB tail boundary and answer 2 after it.
	pad := strings.Repeat("x", 1024) + "\n"
	var b strings.Builder
	b.WriteString("A:one\n")
	for range 300 {
		b.WriteString(pad)
	}
	b.WriteString("A:two\n")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(r *bufio.Reader, n int) []spec.Answer {
		var out []spec.Answer
		_ = spec.EachLine(r, func(line []byte) {
			if rest, ok := strings.CutPrefix(strings.TrimSuffix(string(line), "\n"), "A:"); ok {
				out = append(out, spec.Answer{Text: rest})
				if len(out) > n {
					out = out[1:]
				}
			}
		})
		return out
	}
	got := TailAnswers(p, 2, read)
	var texts []string
	for _, a := range got {
		texts = append(texts, a.Text)
	}
	if !slices.Equal(texts, []string{"one", "two"}) {
		t.Fatalf("TailAnswers = %q, want [one two]", texts)
	}
}
