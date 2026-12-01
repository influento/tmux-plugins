package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// markTime is the layout of a mark's time, in local time, as the list shows
// it.
const markTime = "2006-01-02 15:04"

// exitUsage is the exit code of arguments that mean nothing.
const exitUsage = 2

// mark runs `tokens mark`: with a text it adds a mark, without one it lists
// them.
func (a *app) mark(args []string, now time.Time) error {
	fs := flag.NewFlagSet("tokens mark", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	at := fs.String("at", "", "")
	asJSON := fs.Bool("json", false, "")
	text, rest, adds := "", args, false
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		text, rest, adds = args[0], args[1:], true // the text may come before the flags
	}
	if err := fs.Parse(rest); err != nil {
		return errUsage
	}
	if !adds && fs.NArg() == 1 {
		text, adds = fs.Arg(0), true
	} else if fs.NArg() > 0 {
		return errUsage
	}
	if !adds {
		if *at != "" {
			return errUsage
		}
		return a.listMarks(*asJSON)
	}
	if *asJSON {
		return errUsage
	}
	if strings.TrimSpace(text) == "" || strings.ContainsFunc(text, unicode.IsControl) {
		return exitWith(exitUsage, "a mark's text is one line, with no control characters")
	}
	when := now
	if *at != "" {
		var err error
		if when, err = parseMarkTime(*at); err != nil {
			return exitWith(exitUsage, "--at: YYYY-MM-DD, YYYY-MM-DD HH:MM or RFC 3339, not %q", *at)
		}
	}
	return a.env.Store.AddMark(store.Mark{At: when.UTC().Truncate(time.Millisecond), Text: text})
}

// parseMarkTime reads the time of --at: a day, or a minute, in local time,
// or RFC 3339.
func parseMarkTime(s string) (time.Time, error) {
	for _, layout := range []string{markTime, "2006-01-02T15:04", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Parse(time.RFC3339, s)
}

// listMarks prints the marks in order of time.
func (a *app) listMarks(asJSON bool) error {
	marks, err := a.env.Store.Marks()
	if err != nil {
		return err
	}
	if marks == nil {
		marks = []store.Mark{} // [] in JSON, not null
	}
	slices.SortStableFunc(marks, func(a, b store.Mark) int { return a.At.Compare(b.At) })
	if asJSON {
		return json.NewEncoder(a.stdout).Encode(marksJSON{Version: contractVersion, Marks: marks})
	}
	for _, m := range marks {
		if _, err := fmt.Fprintf(a.stdout, "%s  %s\n", m.At.Local().Format(markTime), m.Text); err != nil {
			return err
		}
	}
	return nil
}

// marksJSON is what `tokens mark --json` prints.
type marksJSON struct {
	Version int          `json:"version"`
	Marks   []store.Mark `json:"marks"`
}
