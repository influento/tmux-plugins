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

func TestFindBoxes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	slice := filepath.Join(root, "user.slice/user-1000.slice/user@1000.service/agents.slice")
	if err := os.MkdirAll(slice, 0o755); err != nil {
		t.Fatal(err)
	}
	self := "/user.slice/user-1000.slice/user@1000.service/app.slice/tmux.service"
	if got := FindBoxes(root, self); got.Slice != slice {
		t.Errorf("FindBoxes = %q, want %q", got.Slice, slice)
	}
	if got := FindBoxes(root, "/system.slice/sshd.service"); got.Slice != "" {
		t.Errorf("FindBoxes outside user manager = %q, want empty", got.Slice)
	}
	if got := FindBoxes(t.TempDir(), self); got.Slice != "" {
		t.Errorf("FindBoxes with missing slice = %q, want empty", got.Slice)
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
	missing, err := (Boxes{Slice: filepath.Join(slice, "missing")}).List()
	if err != nil || len(missing) != 0 {
		t.Errorf("List(missing) = (%v, %v), want (nil, nil)", missing, err)
	}
}

// When Uncap fails to restore a box's cpu.max, it keeps that box in
// gate.caps (and drops the boxes that succeeded) so a later Uncap can
// retry it, and a later Cap preserves its original Prev instead of
// saving CapValue.
func TestUncapKeepsFailedBoxesAndRetries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	box3 := fakeBox(t, slice, "agent-3.scope")
	if err := os.WriteFile(filepath.Join(box3, "cpu.max"), []byte("200000 100000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	caps, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench"}, "agent-1.scope", time.Now())
	if err != nil {
		t.Fatalf("Cap: %v", err)
	}

	// Make agent-3's cpu.max unwritable so Uncap fails on it.
	cpuMax3 := filepath.Join(box3, "cpu.max")
	if err := os.Chmod(cpuMax3, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cpuMax3, 0o600) })

	if _, err := d.Uncap(caps, time.Now()); err == nil {
		t.Fatal("Uncap with unwritable cpu.max: got nil error, want error")
	}

	// agent-2 was restored; agent-3 is still capped and still in gate.caps.
	got2, err := os.ReadFile(filepath.Join(box2, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got2)); v != "max 100000" {
		t.Errorf("agent-2 cpu.max = %q, want max 100000", v)
	}
	kept, ok, err := d.ReadCaps()
	if err != nil {
		t.Fatalf("ReadCaps: %v", err)
	}
	if !ok {
		t.Fatal("ReadCaps: gate.caps was removed despite failed uncap")
	}
	if len(kept.Boxes) != 1 || kept.Boxes[0].Box != "agent-3.scope" || kept.Boxes[0].Prev != "200000 100000" {
		t.Fatalf("kept boxes = %+v, want only agent-3.scope with prev 200000 100000", kept.Boxes)
	}

	// A new Cap while agent-3 is still at CapValue keeps its original Prev.
	caps2, _ := d.Cap(Boxes{Slice: slice}, Job{ID: "j2", Name: "bench2"}, "agent-1.scope", time.Now())
	var prev3 string
	for _, cb := range caps2.Boxes {
		if cb.Box == "agent-3.scope" {
			prev3 = cb.Prev
		}
	}
	if prev3 != "200000 100000" {
		t.Errorf("second Cap saved agent-3 prev = %q, want 200000 100000", prev3)
	}

	// A new Cap whose own box is agent-3 also keeps agent-3's un-restored Prev.
	caps3, _ := d.Cap(Boxes{Slice: slice}, Job{ID: "j3", Name: "bench3"}, "agent-3.scope", time.Now())
	prev3 = ""
	for _, cb := range caps3.Boxes {
		if cb.Box == "agent-3.scope" {
			prev3 = cb.Prev
		}
	}
	if prev3 != "200000 100000" {
		t.Errorf("Cap from agent-3 saved agent-3 prev = %q, want 200000 100000", prev3)
	}

	// Once agent-3's cpu.max is writable again, Uncap restores it and removes gate.caps.
	if err := os.Chmod(cpuMax3, 0o600); err != nil {
		t.Fatal(err)
	}
	stored, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps before retry: ok=%v err=%v", ok, err)
	}
	if _, err := d.Uncap(stored, time.Now()); err != nil {
		t.Fatalf("retry Uncap: %v", err)
	}
	got3, err := os.ReadFile(cpuMax3)
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got3)); v != "200000 100000" {
		t.Errorf("agent-3 cpu.max after retry = %q, want 200000 100000", v)
	}
	if _, ok, err := d.ReadCaps(); err != nil {
		t.Fatalf("ReadCaps after retry: %v", err)
	} else if ok {
		t.Error("ReadCaps: gate.caps still exists after successful retry")
	}
}

// Cap never records CapValue as a box's Prev, even if no prior gate.caps exists.
func TestCapNeverSavesCapValueAsPrev(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	fakeBox(t, slice, "agent-3.scope")
	if err := os.WriteFile(filepath.Join(box2, "cpu.max"), []byte(CapValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	caps, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench"}, "agent-1.scope", time.Now())
	if err != nil {
		t.Fatalf("Cap: %v", err)
	}
	for _, cb := range caps.Boxes {
		if cb.Prev == CapValue {
			t.Errorf("Cap saved CapValue as Prev for %s", cb.Box)
		}
	}
	if len(caps.Boxes) != 1 || caps.Boxes[0].Box != "agent-3.scope" || caps.Boxes[0].Prev != "max 100000" {
		t.Errorf("caps.Boxes = %+v, want only agent-3.scope", caps.Boxes)
	}
	stored, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps: ok=%v err=%v", ok, err)
	}
	for _, cb := range stored.Boxes {
		if cb.Prev == CapValue {
			t.Errorf("gate.caps saved CapValue as Prev for %s", cb.Box)
		}
	}
}

// Retrying a kept gate.caps record restores cpu.max without overwriting
// gate.sample: LastSample stays the same after a failed retry and after
// a subsequent successful retry.
func TestUncapRetryKeepsLastSample(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	box3 := fakeBox(t, slice, "agent-3.scope")
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Second)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(5 * time.Minute)

	if _, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench"}, "agent-1.scope", t0); err != nil {
		t.Fatalf("Cap: %v", err)
	}
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 6000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkHeld("j1"); err != nil {
		t.Fatalf("MarkHeld: %v", err)
	}
	caps, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps: ok=%v err=%v", ok, err)
	}

	cpuMax3 := filepath.Join(box3, "cpu.max")
	if err := os.Chmod(cpuMax3, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cpuMax3, 0o600) })

	if _, err := d.Uncap(caps, t1); err == nil {
		t.Fatal("first Uncap with unwritable cpu.max: got nil error, want error")
	}

	want, ok, err := d.LastSample()
	if err != nil || !ok {
		t.Fatalf("LastSample after first Uncap: ok=%v err=%v", ok, err)
	}
	if !want.Ended.Equal(t1) || want.Length != 5*time.Second || !want.Held || want.Throttled != 5*time.Millisecond {
		t.Fatalf("first LastSample = %+v, want Ended=%v Length=5s Held=true Throttled=5ms", want, t1)
	}

	kept, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps after first Uncap: ok=%v err=%v", ok, err)
	}
	if !kept.Ended {
		t.Fatal("kept gate.caps has Ended=false, want true")
	}

	// Failed retry at t2 must not overwrite gate.sample.
	if _, err := d.Uncap(kept, t2); err == nil {
		t.Fatal("failed retry Uncap: got nil error, want error")
	}
	got1, ok, err := d.LastSample()
	if err != nil || !ok {
		t.Fatalf("LastSample after failed retry: ok=%v err=%v", ok, err)
	}
	if !got1.Ended.Equal(want.Ended) || got1.Name != want.Name || got1.Length != want.Length || got1.Held != want.Held || got1.Throttled != want.Throttled {
		t.Errorf("LastSample after failed retry = %+v, want %+v", got1, want)
	}

	// Successful retry at t3 restores cpu.max, removes gate.caps, and keeps gate.sample unchanged.
	if err := os.Chmod(cpuMax3, 0o600); err != nil {
		t.Fatal(err)
	}
	kept2, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps before successful retry: ok=%v err=%v", ok, err)
	}
	if _, err := d.Uncap(kept2, t3); err != nil {
		t.Fatalf("successful retry Uncap: %v", err)
	}
	got2, ok, err := d.LastSample()
	if err != nil || !ok {
		t.Fatalf("LastSample after successful retry: ok=%v err=%v", ok, err)
	}
	if !got2.Ended.Equal(want.Ended) || got2.Name != want.Name || got2.Length != want.Length || got2.Held != want.Held || got2.Throttled != want.Throttled {
		t.Errorf("LastSample after successful retry = %+v, want %+v", got2, want)
	}
	if _, ok, err := d.ReadCaps(); err != nil || ok {
		t.Errorf("ReadCaps after successful retry: ok=%v err=%v, want ok=false", ok, err)
	}
}

// A box carried over from an earlier failed uncap that the new sample did
// not cap (such as the new holder's own box) is still restored on Uncap,
// but its throttling is not charged to the new sample.
func TestCarriedBoxNotChargedToNewSample(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	box3 := fakeBox(t, slice, "agent-3.scope")
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.max"), []byte("200000 100000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.stat"), []byte("throttled_usec 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	caps1, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench1"}, "agent-1.scope", t0)
	if err != nil {
		t.Fatalf("first Cap: %v", err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.stat"), []byte("throttled_usec 8000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cpuMax3 := filepath.Join(box3, "cpu.max")
	if err := os.Chmod(cpuMax3, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cpuMax3, 0o600) })

	if _, err := d.Uncap(caps1, t0.Add(2*time.Second)); err == nil {
		t.Fatal("first Uncap with unwritable cpu.max: got nil error, want error")
	}

	// Sample 2 runs from agent-3.scope, so it caps agent-2.scope and carries
	// agent-3.scope over without capping it.
	caps2, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j2", Name: "bench2"}, "agent-3.scope", t0.Add(10*time.Second))
	if err != nil {
		t.Fatalf("second Cap: %v", err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.stat"), []byte("throttled_usec 12000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cpuMax3, 0o600); err != nil {
		t.Fatal(err)
	}

	s2, err := d.Uncap(caps2, t0.Add(15*time.Second))
	if err != nil {
		t.Fatalf("second Uncap: %v", err)
	}
	if s2.Throttled != 0 {
		t.Errorf("second sample Throttled = %v, want 0", s2.Throttled)
	}
	if s2.costly() {
		t.Errorf("second sample costly() = true, want false (sample = %+v)", s2)
	}
	last, ok, err := d.LastSample()
	if err != nil || !ok {
		t.Fatalf("LastSample: ok=%v err=%v", ok, err)
	}
	if last.Throttled != 0 || last.costly() {
		t.Errorf("LastSample = %+v, want Throttled=0 and costly=false", last)
	}
	got3, err := os.ReadFile(cpuMax3)
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got3)); v != "200000 100000" {
		t.Errorf("agent-3 cpu.max = %q, want 200000 100000", v)
	}
	if _, ok, err := d.ReadCaps(); err != nil || ok {
		t.Errorf("ReadCaps after second Uncap: ok=%v err=%v, want ok=false", ok, err)
	}
}

// When reading cpu.stat fails during Cap, the box is still capped and
// restored, but Uncap does not charge its lifetime throttling to the
// sample (and does not force an unneeded gap).
func TestCapThrottledReadErrorSkipsThrottledAccounting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	box3 := fakeBox(t, slice, "agent-3.scope")
	if err := os.Remove(filepath.Join(box2, "cpu.stat")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.stat"), []byte("throttled_usec 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	caps, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench"}, "agent-1.scope", t0)
	if err == nil {
		t.Fatal("Cap with missing cpu.stat: got nil error, want error")
	}
	for _, box := range []string{box2, box3} {
		got, err := os.ReadFile(filepath.Join(box, "cpu.max"))
		if err != nil {
			t.Fatal(err)
		}
		if v := strings.TrimSpace(string(got)); v != CapValue {
			t.Errorf("%s cpu.max = %q, want %q", filepath.Base(box), v, CapValue)
		}
	}

	// Simulate cpu.stat becoming readable before Uncap with a large
	// lifetime throttled_usec, while agent-3 has no new throttling.
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 5000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := d.Uncap(caps, t0.Add(5*time.Second))
	if err != nil {
		t.Fatalf("Uncap: %v", err)
	}
	if s.Throttled != 0 {
		t.Errorf("sample Throttled = %v, want 0", s.Throttled)
	}
	if s.costly() {
		t.Errorf("sample costly() = true, want false (sample = %+v)", s)
	}
	for _, box := range []string{box2, box3} {
		got, err := os.ReadFile(filepath.Join(box, "cpu.max"))
		if err != nil {
			t.Fatal(err)
		}
		if v := strings.TrimSpace(string(got)); v != "max 100000" {
			t.Errorf("%s cpu.max after Uncap = %q, want max 100000", filepath.Base(box), v)
		}
	}
}

// When writing CapValue to a box's cpu.max fails during Cap, that box is
// removed from both the returned Caps and gate.caps so it is not reported
// in EventCapOn or restored/charged during Uncap.
func TestCapWriteErrorDropsUncappedBox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box2 := fakeBox(t, slice, "agent-2.scope")
	box3 := fakeBox(t, slice, "agent-3.scope")
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box3, "cpu.stat"), []byte("throttled_usec 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cpuMax2 := filepath.Join(box2, "cpu.max")
	if err := os.Chmod(cpuMax2, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cpuMax2, 0o600) })

	d := Dir{Path: filepath.Join(dir, "jobs")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	caps, err := d.Cap(Boxes{Slice: slice}, Job{ID: "j1", Name: "bench"}, "agent-1.scope", t0)
	if err == nil {
		t.Fatal("Cap with unwritable cpu.max: got nil error, want error")
	}
	if len(caps.Boxes) != 1 || caps.Boxes[0].Box != "agent-3.scope" {
		t.Fatalf("returned caps.Boxes = %+v, want only agent-3.scope", caps.Boxes)
	}
	stored, ok, err := d.ReadCaps()
	if err != nil || !ok {
		t.Fatalf("ReadCaps: ok=%v err=%v", ok, err)
	}
	if len(stored.Boxes) != 1 || stored.Boxes[0].Box != "agent-3.scope" {
		t.Fatalf("stored gate.caps Boxes = %+v, want only agent-3.scope", stored.Boxes)
	}
	got3, err := os.ReadFile(filepath.Join(box3, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got3)); v != CapValue {
		t.Errorf("agent-3 cpu.max = %q, want %q", v, CapValue)
	}

	// Uncap succeeds cleanly without trying to restore agent-2 or charging
	// its throttling.
	if err := os.WriteFile(filepath.Join(box2, "cpu.stat"), []byte("throttled_usec 9000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := d.Uncap(stored, t0.Add(5*time.Second))
	if err != nil {
		t.Fatalf("Uncap: %v", err)
	}
	if s.Throttled != 0 || s.costly() {
		t.Errorf("sample = %+v, want Throttled=0 and costly=false", s)
	}
	if _, ok, err := d.ReadCaps(); err != nil || ok {
		t.Errorf("ReadCaps after Uncap: ok=%v err=%v, want ok=false", ok, err)
	}
}

func TestCapsBoxNames(t *testing.T) {
	t.Parallel()
	c := Caps{Boxes: []Capped{{Box: "agent-2.scope"}, {Box: "agent-3.scope", Carried: true}}}
	if got, want := c.BoxNames(), []string{"agent-2.scope", "agent-3.scope"}; !slices.Equal(got, want) {
		t.Errorf("BoxNames = %q, want %q", got, want)
	}
}
