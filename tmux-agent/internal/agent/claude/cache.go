package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Claude Code caches a prompt for 5 minutes or for an hour, as the
// request asks; each call's usage tells how many tokens it wrote at each
// (cache_creation). A read renews an entry for its own time.
const (
	ttlLong  = time.Hour
	ttlShort = 5 * time.Minute
)

// CacheExpiry: the main agent's last model call that wrote to the cache
// tells the cache's time; the last call's request plus that time is when
// it goes cold. A call that only read renews what it read. The request is
// the call's api-request line, which comes before the call's lines, written
// as its answer ends (median 3 s later, worst seen 11 min); a call without
// one counts from its line.
func (Claude) CacheExpiry(transcript string) (last, expiry time.Time, short, ok bool) {
	lines := adapter.TailLines(transcript, contextTail)
	var since time.Time // when the last call's request went out
	for i, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"assistant"`)) || !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var e transcriptRow
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain || e.Message.Usage == nil || e.Message.Model == syntheticModel {
			continue
		}
		if last.IsZero() {
			last = e.Timestamp
			since = requestOf(lines[:i+1], e.Message.ID, last)
		}
		c := e.Message.Usage.Writes
		switch {
		case c.Hour == 0 && c.Short == 0:
			continue // read only: an earlier write tells the time
		case c.Short > 0:
			return last, since.Add(ttlShort), true, true
		default:
			return last, since.Add(ttlLong), false, true
		}
	}
	return time.Time{}, time.Time{}, false, false
}

// requestOf is when the request of the call id, whose last line is at
// at, went out: the api-request line before the call's lines, else at.
// lines end with the call's last line.
func requestOf(lines [][]byte, id string, at time.Time) time.Time {
	for _, line := range slices.Backward(lines) {
		var e transcriptRow
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.Type == "api-request" && !e.Timestamp.After(at):
			return e.Timestamp
		case e.Type == "api-request":
			return at
		case e.Type == "assistant" && !e.Sidechain && e.Message.ID != id:
			return at // an earlier call: the last one's request is not here
		}
	}
	return at
}
