package gate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/agentbox"
)

// CapValue is the cpu.max a sample gives every other agent's box: 5% of one
// core. The spike found it removes a build's effect on a single-core
// benchmark; 1% did no better.
const CapValue = "5000 100000"

// uncappedValue is the cpu.max of a box with no cap: systemd's default.
const uncappedValue = "max 100000"

// Boxes are the agents' boxes in the user's cgroup tree.
type Boxes struct {
	// Slice is the agents' slice folder; "" when the machine has none.
	Slice string
}

// FindBoxes finds the agents' slice from the cgroup self is in (a
// /proc/self/cgroup path), under the cgroup root. A process outside the
// user's systemd finds none.
func FindBoxes(root, self string) Boxes {
	parts := strings.Split(self, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "user@") && strings.HasSuffix(p, ".service") {
			slice := filepath.Join(root, strings.Join(parts[:i+1], "/"), agentbox.Slice)
			if fi, err := os.Stat(slice); err == nil && fi.IsDir() {
				return Boxes{Slice: slice}
			}
			return Boxes{}
		}
	}
	return Boxes{}
}

// List is the boxes' names.
func (b Boxes) List() ([]string, error) {
	return agentbox.List(b.Slice)
}

// throttled is how long the box's processes waited under its cap so far.
func (b Boxes) throttled(box string) (time.Duration, error) {
	data, err := os.ReadFile(filepath.Join(b.Slice, box, "cpu.stat"))
	if err != nil {
		return 0, err
	}
	s := bufio.NewScanner(bytes.NewReader(data))
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "throttled_usec "); ok {
			us, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("%s cpu.stat: %w", box, err)
			}
			return time.Duration(us) * time.Microsecond, nil
		}
	}
	return 0, fmt.Errorf("%s cpu.stat: no throttled_usec", box)
}

func (b Boxes) cpuMax(box string) string { return filepath.Join(b.Slice, box, "cpu.max") }

// Capped is a box under a sample's cap: what its cpu.max was, and its
// throttled time when the cap began. Carried is true for an unrestored
// box carried over from an earlier sample that this sample did not cap;
// NoBaseline is true when reading the initial cpu.stat failed; in either
// case Uncap still restores cpu.max without charging throttling to this
// sample.
type Capped struct {
	Box        string        `json:"box"`
	Prev       string        `json:"prev"`
	Throttled  time.Duration `json:"throttled"`
	Carried    bool          `json:"carried,omitempty"`
	NoBaseline bool          `json:"no_baseline,omitempty"`
}

// Caps is the sample under way: the exclusive job that holds it, and the
// boxes it capped. One at most, in the jobs folder, so that any jobgate
// can lift the caps of a holder that died. It can also outlive an ended
// sample (Ended) to retry boxes whose cpu.max could not be restored.
type Caps struct {
	Holder string    `json:"holder"`
	Name   string    `json:"name"`
	Since  time.Time `json:"since"`
	// Slice is where the boxes are: the jobgate that lifts the caps may
	// see none of its own (it runs outside the user's systemd).
	Slice string   `json:"slice"`
	Boxes []Capped `json:"boxes"`
	// Held: a job waited for the sample.
	Held bool `json:"held,omitempty"`
	// Ended: the sample's end is already recorded in gate.sample; the
	// record stays only to retry restoring cpu.max for failed boxes.
	Ended bool `json:"ended,omitempty"`
}

// Sample is the last sample's end: the next exclusive run waits a gap as
// long as it, if it held a job or throttled a box.
type Sample struct {
	Name      string        `json:"name"`
	Ended     time.Time     `json:"ended"`
	Length    time.Duration `json:"length"`
	Held      bool          `json:"held,omitempty"`
	Throttled time.Duration `json:"throttled,omitempty"`
}

// costly says whether the sample cost the others anything.
func (s Sample) costly() bool { return s.Held || s.Throttled > 0 }

// capsName and sampleName are the sample under way and the last one's end,
// beside the jobs: a name that ends in .json would be a job's.
const (
	capsName   = "gate.caps"
	sampleName = "gate.sample"
)

// Cap caps every box but own for holder's sample, and records it. Run it
// under the decision lock. The record comes first: a cap that no record
// names would stay on for good. A box it cannot cap is in err, and the
// others are capped.
func (d Dir) Cap(b Boxes, holder Job, own string, now time.Time) (Caps, error) {
	c := Caps{Holder: holder.ID, Name: holder.Name, Since: now, Slice: b.Slice}
	names, err := b.List()
	if err != nil {
		return Caps{}, err
	}
	var errs []error
	var oldBoxes []Capped
	prior := make(map[string]string)
	if old, ok, err := d.ReadCaps(); err != nil {
		errs = append(errs, err)
	} else if ok && old.Slice == b.Slice {
		for _, cb := range old.Boxes {
			if cb.Prev != "" && cb.Prev != CapValue {
				prior[cb.Box] = cb.Prev
				oldBoxes = append(oldBoxes, cb)
			}
		}
	}
	seen := make(map[string]bool, len(names))
	var fromPrior map[string]bool
	var toCap []string
	for _, box := range names {
		if box == own {
			continue
		}
		raw, err := os.ReadFile(b.cpuMax(box))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		prev := strings.TrimSpace(string(raw))
		if prev == CapValue {
			saved, ok := prior[box]
			if !ok {
				continue
			}
			prev = saved
			if fromPrior == nil {
				fromPrior = make(map[string]bool)
			}
			fromPrior[box] = true
		}
		thr, err := b.throttled(box)
		var noBaseline bool
		if err != nil {
			errs = append(errs, err)
			noBaseline = true
		}
		c.Boxes = append(c.Boxes, Capped{Box: box, Prev: prev, Throttled: thr, NoBaseline: noBaseline})
		seen[box] = true
		toCap = append(toCap, box)
	}
	for _, cb := range oldBoxes {
		if !seen[cb.Box] {
			c.Boxes = append(c.Boxes, Capped{Box: cb.Box, Prev: cb.Prev, Carried: true})
		}
	}
	if err := d.writeJSON(capsName, c); err != nil {
		return Caps{}, errors.Join(err, errors.Join(errs...))
	}
	var failed map[string]bool
	for _, box := range toCap {
		if err := os.WriteFile(b.cpuMax(box), []byte(CapValue+"\n"), 0); err != nil {
			errs = append(errs, fmt.Errorf("cap %s: %w", box, err))
			if failed == nil {
				failed = make(map[string]bool)
			}
			failed[box] = true
		}
	}
	if len(failed) > 0 {
		kept := c.Boxes[:0]
		for _, cb := range c.Boxes {
			if !failed[cb.Box] {
				kept = append(kept, cb)
			} else if fromPrior[cb.Box] {
				kept = append(kept, Capped{Box: cb.Box, Prev: cb.Prev, Carried: true})
			}
		}
		c.Boxes = kept
		if err := d.writeJSON(capsName, c); err != nil {
			errs = append(errs, err)
		}
	}
	return c, errors.Join(errs...)
}

// ReadCaps reads the sample under way; ok is false for none.
func (d Dir) ReadCaps() (c Caps, ok bool, err error) {
	ok, err = d.readJSON(capsName, &c)
	return c, ok, err
}

// MarkHeld notes that a job waited for the sample of holder.
func (d Dir) MarkHeld(holder string) error {
	c, ok, err := d.ReadCaps()
	if err != nil || !ok || c.Holder != holder || c.Held || c.Ended {
		return err
	}
	c.Held = true
	return d.writeJSON(capsName, c)
}

// Uncap lifts the sample's caps, gives each box its cpu.max back, and
// records the sample's end for the gap. Run it under the decision lock.
// A box gone meanwhile (its agent ended) costs nothing. Any box whose
// cpu.max could not be restored stays in the record so a later uncap
// can retry it without overwriting the recorded sample.
func (d Dir) Uncap(c Caps, now time.Time) (Sample, error) {
	var s Sample
	if !c.Ended {
		s = Sample{Name: c.Name, Ended: now, Length: now.Sub(c.Since), Held: c.Held}
	}
	b := Boxes{Slice: c.Slice}
	var errs []error
	if b.Slice == "" && len(c.Boxes) > 0 {
		errs = append(errs, errors.New("uncap: the caps name no slice"))
		c.Boxes = nil // a relative path would write nothing of theirs
	}
	var failed []Capped
	for _, cb := range c.Boxes {
		if !c.Ended && !cb.Carried && !cb.NoBaseline {
			if thr, err := b.throttled(cb.Box); err == nil && thr > cb.Throttled {
				s.Throttled += thr - cb.Throttled
			}
		}
		err := os.WriteFile(b.cpuMax(cb.Box), []byte(cb.Prev+"\n"), 0)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("uncap %s: %w", cb.Box, err))
			failed = append(failed, cb)
		}
	}
	if !c.Ended {
		errs = append(errs, d.writeJSON(sampleName, s))
	}
	if len(failed) > 0 {
		if !c.Ended || len(failed) != len(c.Boxes) {
			c.Boxes = failed
			c.Ended = true
			errs = append(errs, d.writeJSON(capsName, c))
		}
	} else if err := os.Remove(filepath.Join(d.Path, capsName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	return s, errors.Join(errs...)
}

// UncapLost lifts the caps whose record cannot be read, and removes the
// record. What each box had before is lost with it, so a box at CapValue
// gets the default. Run it under the decision lock, while no sample runs.
// The record stays when a box could not be uncapped, for the next try.
func (d Dir) UncapLost(b Boxes) error {
	if b.Slice == "" {
		return errors.New("uncap: no boxes to be seen from here")
	}
	names, err := b.List()
	if err != nil {
		return err
	}
	var errs []error
	for _, box := range names {
		v, err := os.ReadFile(b.cpuMax(box))
		if err == nil && strings.TrimSpace(string(v)) == CapValue {
			err = os.WriteFile(b.cpuMax(box), []byte(uncappedValue+"\n"), 0)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("uncap %s: %w", box, err))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return os.Remove(filepath.Join(d.Path, capsName))
}

// LastSample reads the last sample's end; ok is false for none.
func (d Dir) LastSample() (s Sample, ok bool, err error) {
	ok, err = d.readJSON(sampleName, &s)
	return s, ok, err
}

func (d Dir) writeJSON(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(d.Path, name)
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

func (d Dir) readJSON(name string, v any) (bool, error) {
	data, err := os.ReadFile(filepath.Join(d.Path, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}
