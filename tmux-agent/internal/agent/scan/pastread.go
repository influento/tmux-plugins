package scan

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// pastRead is all that the resume list takes from a transcript. It changes
// only with the file.
type pastRead struct {
	spec.Recap
	Model     string // ModelTeller's
	Used      int64  // ContextGauge's ContextUsed, with the model below
	UsedModel string
	// Size and Mod (ns) are the file's when it was read.
	Size, Mod int64
}

// pastReads keeps the reads of the last list for the next one, by
// transcript: they are most of its time. The file is in the runtime folder,
// as it holds prompts and answers, whose place is the transcript.
type pastReads struct {
	path  string
	build string
	had   map[string]pastRead
	logf  func(format string, args ...any)

	mu  sync.Mutex
	now map[string]pastRead
}

type pastFile struct {
	Build string // the program that read them: another may read otherwise
	Reads map[string]pastRead
}

func (c *Config) loadPast() *pastReads {
	build := ""
	if self, err := os.Executable(); err == nil {
		if fi, err := os.Stat(self); err == nil {
			build = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	k := &pastReads{build: build, path: filepath.Join(store.RuntimeDir(c.Getenv), "resume.gob"), logf: c.Logf, now: map[string]pastRead{}}
	data, err := os.ReadFile(k.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.Logf("resume: %v", err)
		}
		return k
	}
	var f pastFile
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&f); err == nil && f.Build == build {
		k.had = f.Reads
	}
	return k
}

// read is what the transcript of agent a, whose file is fi, tells.
func (k *pastReads) read(a spec.Agent, transcript string, fi fs.FileInfo) func() (pastRead, error) {
	size, mod := fi.Size(), fi.ModTime().UnixNano()
	return func() (pastRead, error) {
		r, ok := k.had[transcript]
		if !ok || r.Size != size || r.Mod != mod {
			var err error
			if r, err = readPast(a, transcript); err != nil {
				return r, err
			}
			r.Size, r.Mod = size, mod // from before the read: a write since is read next time
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		k.now[transcript] = r
		return r, nil
	}
}

// readPast reads the transcript itself. An agent whose sessions the list
// does not show (no Recapper) has no first prompt.
func readPast(a spec.Agent, transcript string) (r pastRead, err error) {
	rc, ok := a.(spec.Recapper)
	if !ok {
		return r, nil
	}
	if r.Recap, err = rc.Recap(transcript); err != nil {
		return r, err
	}
	if m, ok := a.(spec.ModelTeller); ok {
		r.Model = m.Model(transcript)
	}
	if g, ok := a.(spec.ContextGauge); ok {
		r.Used, r.UsedModel, _ = g.ContextUsed(transcript)
	}
	return r, nil
}

// save keeps this list's reads, when they are others than the last one's.
// A list that is not whole (its context ended) did not reach every
// transcript: the last list's reads stay for those, or a list that takes
// longer than its context would start from nothing each time.
func (k *pastReads) save(whole bool) {
	if !whole {
		for transcript, r := range k.had {
			if _, read := k.now[transcript]; !read {
				k.now[transcript] = r
			}
		}
	}
	same := maps.EqualFunc(k.had, k.now, func(x, y pastRead) bool { return x.Size == y.Size && x.Mod == y.Mod })
	if same {
		return
	}
	var out bytes.Buffer
	err := gob.NewEncoder(&out).Encode(pastFile{Build: k.build, Reads: k.now})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(k.path), 0o700)
	}
	if err == nil {
		err = store.ReplaceFile(k.path, out.Bytes())
	}
	if err != nil {
		k.logf("resume: keep what was read: %v", err)
	}
}
