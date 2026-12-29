package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// carryTask is a job as Claude Code keeps it in a transcript's
// session_cron_carry row.
type carryTask struct {
	ID        string `json:"id"`
	Cron      string `json:"cron"`
	Prompt    string `json:"prompt"`
	CreatedAt int64  `json:"createdAt"`
	Recurring bool   `json:"recurring"`
	MaxAgeMs  int64  `json:"maxAgeMs,omitempty"`
}

// carryRow is the attachment: the session's jobs, and the ids of those that
// are none any more.
type carryRow struct {
	Type  string      `json:"type"`
	Tasks []carryTask `json:"tasks"`
	Ended []string    `json:"ended"`
}

const (
	carryType = "session_cron_carry"
	// jobAge is how long Claude Code keeps a recurring job that says
	// nothing else: without it in the row, 7 days.
	jobAge = 30 * 24 * time.Hour
)

// cronFields is a schedule as Claude Code takes it. It does not check one
// in a carry row.
var cronFields = regexp.MustCompile(`^[\d*,/-]+( [\d*,/-]+){4}$`)

// CarryJobs appends the row that Claude Code itself writes to keep a
// session's jobs over a compaction: at a resume it takes the jobs from the
// last one, with their ids, and asks no model (2.1.332, undocumented: a
// session whose jobs did not come shows at its first Stop). A Stop's list
// has a long prompt's start only, and no times: the transcript of the
// session that made the job has the rest. A wakeup is carried as a one-shot.
func (Claude) CarryJobs(from, to string, jobs []spec.Job, ended []string) error {
	if len(jobs) == 0 && len(ended) == 0 {
		return nil
	}
	known, wakeups, err := knownJobs(from)
	if err != nil {
		return err
	}
	tasks := make([]carryTask, 0, len(jobs)) // a list, also of none
	for _, j := range jobs {
		t := carryTask{ID: j.ID, Cron: j.Schedule, Prompt: j.Prompt, CreatedAt: time.Now().UnixMilli(), Recurring: j.Recurring}
		if k, ok := known[j.ID]; ok {
			t.Prompt, t.CreatedAt, t.MaxAgeMs = k.Prompt, k.CreatedAt, k.MaxAgeMs
		} else if j.Cut {
			whole, ok := wholePrompt(j.Prompt, wakeups)
			if !ok {
				return fmt.Errorf("the prompt of %s is not whole", j.ID)
			}
			t.Prompt = whole
		}
		if j.ID == "" || !cronFields.MatchString(t.Cron) || t.Prompt == "" {
			return fmt.Errorf("%s has the schedule %q", j.ID, t.Cron)
		}
		if t.Recurring && t.MaxAgeMs == 0 {
			t.MaxAgeMs = jobAge.Milliseconds()
		}
		tasks = append(tasks, t)
	}
	return appendRow(to, newRow{Type: "attachment", Attachment: &carryRow{Type: carryType, Tasks: tasks, Ended: append([]string{}, ended...)}})
}

// wholePrompt is the one of prompts that a cut one starts.
func wholePrompt(cut string, prompts []string) (string, bool) {
	start := cutPrompt.ReplaceAllString(cut, "")
	for _, p := range slices.Backward(prompts) {
		if strings.HasPrefix(p, start) {
			return p, true
		}
	}
	return "", false
}

// knownJobs reads the jobs a transcript made or took over, by id, and the
// prompts of its wakeups, whose id no line tells.
func knownJobs(transcript string) (known map[string]carryTask, wakeups []string, err error) {
	f, err := os.Open(transcript)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }() // read only
	known = map[string]carryTask{}
	type call struct {
		Cron   string `json:"cron"`
		Prompt string `json:"prompt"`
	}
	calls := map[string]call{}
	err = spec.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		made := bytes.Contains(line, []byte(`"name":"CronCreate"`))
		wake := bytes.Contains(line, []byte(`"name":"ScheduleWakeup"`))
		row := bytes.Contains(line, []byte(`"`+carryType+`"`))
		result := len(calls) > 0 && bytes.Contains(line, []byte(`"tool_result"`))
		if !made && !wake && !row && !result {
			return
		}
		var e struct {
			transcriptRow
			Result     json.RawMessage `json:"toolUseResult"`
			Attachment struct {
				Type       string      `json:"type"`
				Tasks      []carryTask `json:"tasks"`
				OtherArmed []carryTask `json:"otherArmed"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain {
			return
		}
		if e.Attachment.Type == carryType {
			for _, t := range append(e.Attachment.Tasks, e.Attachment.OtherArmed...) {
				known[t.ID] = t
			}
			return
		}
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Input     call   `json:"input"`
			ToolUseID string `json:"tool_use_id"`
		}
		_ = json.Unmarshal(e.Message.Content, &blocks) // a string: no blocks
		for _, b := range blocks {
			switch {
			case b.Type == "tool_use" && b.Name == "CronCreate":
				calls[b.ID] = b.Input
			case b.Type == "tool_use" && b.Name == "ScheduleWakeup":
				wakeups = append(wakeups, b.Input.Prompt)
			case b.Type == "tool_result" && calls[b.ToolUseID].Prompt != "":
				var r struct {
					ID        string `json:"id"`
					Recurring bool   `json:"recurring"`
					MaxAgeMs  int64  `json:"maxAgeMs"`
				}
				if json.Unmarshal(e.Result, &r) == nil && r.ID != "" {
					c := calls[b.ToolUseID]
					known[r.ID] = carryTask{ID: r.ID, Cron: c.Cron, Prompt: c.Prompt, CreatedAt: e.Timestamp.UnixMilli(), Recurring: r.Recurring, MaxAgeMs: r.MaxAgeMs}
				}
				delete(calls, b.ToolUseID)
			}
		}
	})
	return known, wakeups, err
}
