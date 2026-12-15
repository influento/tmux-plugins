package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

var _ agent.LimitReader = Agy{}

// usageOutput is what `agy usage --json` prints: a group of models shares
// a weekly limit and a 5-hour one.
type usageOutput struct {
	Status  string `json:"status"`
	Command struct {
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID        string     `json:"id"`     // gemini-weekly, 3p-5h
					Window    string     `json:"window"` // weekly, 5h
					Remaining *float64   `json:"remaining_fraction"`
					Resets    *time.Time `json:"reset_time"` // none while unused
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// The groups of agy's models: Gemini's, and the Claude and GPT models'.
const (
	groupGemini = "gemini"
	groupOthers = "3p"
)

// LimitGroup is the group of a model: Claude's and GPT's are the others.
func (Agy) LimitGroup(model string) string {
	m := strings.ToLower(model)
	for _, name := range []string{"claude", "opus", "sonnet", "haiku", "gpt"} {
		if strings.Contains(m, name) {
			return groupOthers
		}
	}
	return groupGemini
}

// LimitName names a group.
func (Agy) LimitName(group string) string {
	switch group {
	case "":
		return "agy"
	case groupGemini:
		return "Gemini"
	case groupOthers:
		return "agy Claude and GPT"
	}
	return "agy " + group
}

// ContextAdvice is what agy's sessions with huge contexts should do.
func (Agy) ContextAdvice() string { return "`/compact`, `/new`, or a lower auto-compact" }

// usageWait is how long agy may take to exit once asked to stop: its
// language server can hold its output open.
const usageWait = time.Second

// ReadLimits runs `agy usage --json`: a reading for each group of models,
// named by its buckets' id (gemini, 3p).
func (Agy) ReadLimits(ctx context.Context) ([]store.Reading, error) {
	cmd := exec.CommandContext(ctx, "agy", "usage", "--json")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = usageWait
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agy usage: %w", err)
	}
	return parseLimits(out)
}

func parseLimits(out []byte) ([]store.Reading, error) {
	var u usageOutput
	if err := json.Unmarshal(out, &u); err != nil {
		return nil, fmt.Errorf("agy usage: %w", err)
	}
	if u.Status != "SUCCESS" {
		return nil, fmt.Errorf("agy usage: status %q", u.Status)
	}
	var readings []store.Reading
	for _, g := range u.Command.Data.Groups {
		var r store.Reading
		for _, b := range g.Buckets {
			if b.Remaining == nil {
				continue
			}
			group, _, _ := strings.Cut(b.ID, "-")
			r.Group = group
			l := &store.Limit{Used: math.Round((1-*b.Remaining)*1000) / 10, Resets: b.Resets}
			switch b.Window {
			case "weekly":
				r.SevenDay = l
			case "5h":
				r.FiveHour = l
			}
		}
		if r.Group != "" && (r.SevenDay != nil || r.FiveHour != nil) {
			readings = append(readings, r)
		}
	}
	if len(readings) == 0 {
		return nil, errors.New("agy usage: no limits")
	}
	return readings, nil
}
