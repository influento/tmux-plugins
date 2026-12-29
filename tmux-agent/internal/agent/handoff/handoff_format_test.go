package handoff

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

func TestPlanDraftCopies(t *testing.T) {
	t.Parallel()
	named := []string{"/s/a", "/s/a/deep.txt", "/x/b.txt"}
	got := planDraftCopies(named, []string{"/s/a", "/s/a/deep.txt"})
	want := []draftCopy{ // the longest first: a path before its prefixes
		{src: "/s/a/deep.txt"},
		{src: "/x/b.txt", notKept: "not in this session's own scratchpad"},
		{src: "/s/a"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if named[0] != "/s/a" {
		t.Errorf("the caller's list was sorted: %q", named)
	}
}

func TestDraftName(t *testing.T) {
	t.Parallel()
	used := map[string]bool{"plan.md": true, "2-plan.md": true}
	for src, want := range map[string]string{
		"/s/notes.md":  "notes.md",
		"/s/plan.md":   "3-plan.md",
		"/s/deck/.":    "deck",
		"/s/x/plan.md": "3-plan.md",
	} {
		if got := draftName(src, used); got != want {
			t.Errorf("draftName(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestFormatHandoffDoc(t *testing.T) {
	t.Parallel()
	doc := handoffDoc{
		move: move{Old: "s-1", OldTranscript: "/t/s-1.jsonl", Cwd: "/proj-a\nb", PromptID: "p-1"},
		pane: "%1", at: noon, body: "Read /s/a.md and /x/b.md.",
		drafts: []draftCopy{{src: "/s/a.md", dst: "/h/a.md"}, {src: "/x/b.md", notKept: "too big"}},
		path:   "/h/handoff.md", hint: "Go on.", textMax: 10_000,
	}
	const shown = "Read /h/a.md and /x/b.md.\n\n" + notKeptHead + "\n\n- /x/b.md: too big"
	const file = "session: s-1\ntranscript: /t/s-1.jsonl\ncwd: /proj-a b\npane: %1\ntime: 2026-01-02T12:00:00Z\nprompt: p-1\n\n" + shown + "\n"

	gotFile, gotText, gotShown := formatHandoffDoc(doc)
	if gotFile != file {
		t.Errorf("file:\n%s\nwant:\n%s", gotFile, file)
	}
	if gotShown != shown {
		t.Errorf("shown:\n%s\nwant:\n%s", gotShown, shown)
	}
	if want := deliveryIntro + shown + "\n\nGo on."; gotText != want {
		t.Errorf("text:\n%s\nwant:\n%s", gotText, want)
	}

	// Past what the session takes, the text names the file instead.
	doc.textMax = len(gotText) - 1
	gotFile, gotText, _ = formatHandoffDoc(doc)
	if want := deliveryIntro + "It is too long to show here. Read all of /h/handoff.md before anything else.\n\nGo on."; gotText != want || gotFile != file {
		t.Errorf("too long: text %q, want %q; file kept %v", gotText, want, gotFile == file)
	}
}

func TestJobsText(t *testing.T) {
	t.Parallel()
	if got := jobsText(nil); got != "" {
		t.Errorf("no jobs: %q, want nothing", got)
	}
	got := jobsText([]spec.Job{{ID: "job-a", Schedule: "0 9 * * *", Recurring: true, Prompt: "check proj-a"}})
	for _, want := range []string{jobsHead, "job-a", "0 9 * * *", "check proj-a"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}

func TestFormatStopLabel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, why, want string }{
		{"short", "not done", "↻ stopped: not done"},
		{"control characters", "a\nb\x1bc", "↻ stopped: a b c"},
		{"just fits", strings.Repeat("x", 19), "↻ stopped: " + strings.Repeat("x", 19)},
		{"cut", strings.Repeat("é", 20), "↻ stopped: " + strings.Repeat("é", 18) + "…"},
	} {
		got := formatStopLabel(tc.why, 30)
		if got != tc.want || utf8.RuneCountInString(got) > 30 {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUndoEndedJobs(t *testing.T) {
	t.Parallel()
	jobs := func(ids ...string) (js []spec.Job) {
		for _, id := range ids {
			js = append(js, spec.Job{ID: id})
		}
		return js
	}
	if got := undoEndedJobs(jobs("a", "b", "c"), jobs("b", "new")); !slices.Equal(got, []string{"a", "c"}) {
		t.Errorf("ended %q, want a and c", got)
	}
	if got := undoEndedJobs(jobs("a"), jobs("a")); len(got) != 0 {
		t.Errorf("ended %q, want none", got)
	}
}

// Prompts not seen to arrive come first; one the user sends again now is
// not given twice, though its white space changed.
func TestFilterDeliveredHeld(t *testing.T) {
	t.Parallel()
	given := []held{{From: "proj-b", Prompt: "one"}}
	waiting := []held{{From: FromUser, Prompt: "fix the build"}, {From: "proj-b", Prompt: "fix the build"}, {From: FromUser, Prompt: "two"}}
	want := []held{given[0], waiting[1], waiting[2]}
	if got := filterDeliveredHeld(given, waiting, "fix  the build\n"); !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := filterDeliveredHeld(nil, waiting, "else"); !slices.Equal(got, waiting) {
		t.Errorf("another prompt: %+v, want all that wait", got)
	}
}

func TestClassifyHeldFrom(t *testing.T) {
	t.Parallel()
	jobs := []spec.Job{{ID: "job-a", Prompt: "check proj-a"}}
	for _, tc := range []struct {
		name string
		ev   spec.Event
		want string
	}{
		{"typed", spec.Event{Prompt: "fix the build"}, FromUser},
		{"a job's", spec.Event{Prompt: "check proj-a\n"}, fromSchedule},
		{"delivered", spec.Event{Prompt: "check proj-a", Delivered: true}, fromDelivered},
	} {
		if got := classifyHeldFrom(tc.ev, jobs); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
