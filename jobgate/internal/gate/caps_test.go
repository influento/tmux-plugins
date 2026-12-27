package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A box is capped only once the sample is recorded: caps no record names
// would stay on for good.
func TestCapRecordsFirst(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box := filepath.Join(slice, "agent-2.scope")
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"cpu.max": "max 100000\n", "cpu.stat": "throttled_usec 0\n"} {
		if err := os.WriteFile(filepath.Join(box, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	jobs := filepath.Join(dir, "jobs")
	if err := os.WriteFile(jobs, nil, 0o600); err != nil { // a file: no record can be written in it
		t.Fatal(err)
	}
	_, err := Dir{Path: jobs}.Cap(Boxes{Slice: slice}, Job{ID: "x", Name: "x"}, "agent-1.scope", time.Now())
	if err == nil {
		t.Error("Cap with no place for its record: no error")
	}
	got, err := os.ReadFile(filepath.Join(box, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got)); v != "max 100000" {
		t.Errorf("agent-2's cpu.max: %q, want max 100000: capped with no record", v)
	}
}

// fakeBox makes the box name in slice, uncapped.
func fakeBox(t *testing.T, slice, name string) string {
	t.Helper()
	box := filepath.Join(slice, name)
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{"cpu.max": "max 100000\n", "cpu.stat": "throttled_usec 0\n"} {
		if err := os.WriteFile(filepath.Join(box, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return box
}

// A jobgate that finds no boxes of its own (outside the user's systemd)
// still lifts a sample's caps where they were made.
func TestUncapFromOutsideTheBoxes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box := fakeBox(t, slice, "agent-2.scope")
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	caps, err := d.Cap(Boxes{Slice: slice}, Job{ID: "x", Name: "x"}, "agent-1.scope", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Uncap(caps, time.Now()); err != nil {
		t.Logf("Uncap: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(box, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got)); v != "max 100000" {
		t.Errorf("agent-2's cpu.max after an uncap from outside the boxes: %q, want max 100000", v)
	}
}

// When listing the boxes fails, no record is written, so Cap returns an
// empty Caps (Holder == "") and callers do not emit cap_on or spawn a guard.
func TestCapListErrorReturnsEmptyCaps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	badSlice := filepath.Join(dir, "not-a-dir.slice")
	if err := os.WriteFile(badSlice, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	caps, err := d.Cap(Boxes{Slice: badSlice}, Job{ID: "x", Name: "x"}, "agent-1.scope", time.Now())
	if err == nil {
		t.Fatal("Cap with unreadable slice: got nil error, want error")
	}
	if caps.Holder != "" {
		t.Errorf("Cap with unreadable slice: Holder = %q, want empty", caps.Holder)
	}
	if _, ok, err := d.ReadCaps(); err != nil {
		t.Fatalf("ReadCaps: %v", err)
	} else if ok {
		t.Error("ReadCaps: got a cap record after List failure, want none")
	}
}

func TestBoxesListFiltersInvalidNames(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	for _, name := range []string{"agent-10.scope", "agent-2.scope", "agent-foo.scope", "other.scope"} {
		if err := os.Mkdir(filepath.Join(slice, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (Boxes{Slice: slice}).List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"agent-10.scope", "agent-2.scope"}
	if !slices.Equal(got, want) {
		t.Errorf("List = %v, want %v", got, want)
	}
}
