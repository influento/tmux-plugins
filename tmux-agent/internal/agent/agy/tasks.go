package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

var (
	// taskStarted is the result of a tool call that goes on as a
	// background task.
	taskStarted = regexp.MustCompile(`Tool is running as a background task with task id: (\S+)`)
	// taskFinished is the system message that tells the agent a command's
	// task ended.
	taskFinished = regexp.MustCompile(`Task id "([^"]+)" finished`)
	// taskSender names the task a system message comes from: a timer's
	// firing, a schedule's tick, a command's end.
	taskSender = regexp.MustCompile(`sender=(\S+)`)
	// taskCancelled is the result of a manage_task call that killed one.
	taskCancelled = regexp.MustCompile(`Task "([^"]+)" cancelled\.`)

	systemMessageMark = []byte(`"SYSTEM_MESSAGE"`)
	runCommandMark    = []byte(`"run_command"`)
	scheduleMark      = []byte(`"schedule"`)
	manageTaskMark    = []byte(`"manage_task"`)
	taskFinishedMark  = []byte("finished")
	taskSenderMark    = []byte("sender=")
)

// taskKind is what a tool call's background task means for the agent's
// turn.
type taskKind int

const (
	noTask      taskKind = iota // a tool call that starts none
	awaitedTask                 // a command: its end wakes the agent
	timerTask                   // a one-shot schedule: fires once, wakes the agent
	watcherTask                 // a recurring schedule: wakes it at each tick, never ends
	daemonTask                  // runs on without a word
	killTask                    // manage_task: its result can cancel a task
)

type taskCall struct {
	kind     taskKind
	summary  string
	schedule string
	duration time.Duration // one-shot timer duration
	started  time.Time     // start step's created_at for timerTask
}

// callOf is the kind and metadata of the task a tool call starts.
func callOf(name string, args adapter.Fields) taskCall {
	switch {
	case name == "manage_task":
		return taskCall{kind: killTask}
	case name != "run_command" && name != "schedule":
		return taskCall{kind: noTask}
	case args.Str("IsDaemon") == "true":
		return taskCall{kind: daemonTask}
	case name == "schedule":
		if cron := toolArg(args, "CronExpression"); cron != "" {
			return taskCall{
				kind:     watcherTask,
				summary:  adapter.TruncRunes(adapter.FirstLine(toolArg(args, "Prompt")), 64),
				schedule: cron,
			}
		}
		sched := ""
		if d := args.Str("DurationSeconds"); d != "" {
			sched = d + "s"
		}
		var dur time.Duration
		if secs, ok := args.Num("DurationSeconds"); ok && secs > 0 {
			dur = time.Duration(secs) * time.Second
		}
		return taskCall{
			kind:     timerTask,
			summary:  adapter.TruncRunes(adapter.FirstLine(toolArg(args, "Prompt")), 64),
			schedule: sched,
			duration: dur,
		}
	}
	return taskCall{
		kind:    awaitedTask,
		summary: adapter.TruncRunes(adapter.FirstLine(toolArg(args, "CommandLine")), 64),
	}
}

// runningTasks counts the background tasks that run across the full
// transcript and returns them as ActiveJobs.
// agy writes one result step for each tool call of an answer, in the
// calls' order: a result that says the call goes on as a task starts one
// of the call's kind. A command ends at its "finished" message, a timer
// at its first message, any task at a manage_task result that cancels it.
// awaited are those whose end wakes the agent; watchers, recurring
// schedules that are no daemon, run on and wake it at each tick. Daemons
// count as neither. Args are JSON values in transcript_full.jsonl and
// strings in transcript.jsonl.
func runningTasks(transcript string) (awaited, watchers int, jobs []agent.ActiveJob) {
	if transcript == "" {
		return 0, 0, nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		return 0, 0, nil
	}
	defer func() { _ = f.Close() }()

	var calls []taskCall             // pending tool calls of the last answer, trimmed of trailing no-ops
	var callAt time.Time             // created_at of that answer, fallback when a result step has none
	var lastAt time.Time             // latest created_at seen on any parsed step
	results := 0                     // the result steps since that answer
	running := map[string]taskCall{} // by task id
	_ = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		if len(bytes.TrimSpace(line)) == 0 {
			return
		}
		if len(calls) == 0 && !mayStartOrEndTask(line, len(running) > 0) {
			return
		}
		var s struct {
			Type      string `json:"type"`
			Content   string `json:"content"`
			CreatedAt string `json:"created_at"`
			ToolCalls []struct {
				Name string         `json:"name"`
				Args adapter.Fields `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &s) != nil {
			return
		}
		stepAt := parseStepTime(s.CreatedAt)
		if stepAt.After(lastAt) {
			lastAt = stepAt
		}
		switch s.Type {
		case "PLANNER_RESPONSE", "USER_INPUT":
			calls, results, callAt = calls[:0], 0, stepAt
			for _, c := range s.ToolCalls {
				calls = append(calls, callOf(c.Name, c.Args))
			}
			for len(calls) > 0 && (calls[len(calls)-1].kind == noTask || calls[len(calls)-1].kind == daemonTask) {
				calls = calls[:len(calls)-1]
			}
		case "SYSTEM_MESSAGE":
			for _, m := range taskFinished.FindAllStringSubmatch(s.Content, -1) {
				delete(running, m[1])
			}
			for _, m := range taskSender.FindAllStringSubmatch(s.Content, -1) {
				if running[m[1]].kind == timerTask {
					delete(running, m[1])
				}
			}
		default:
			if results >= len(calls) {
				return
			}
			c := calls[results]
			results++
			if results >= len(calls) {
				calls, results = calls[:0], 0
			}
			if c.kind == killTask {
				for _, m := range taskCancelled.FindAllStringSubmatch(s.Content, -1) {
					delete(running, m[1])
				}
				return
			}
			if m := taskStarted.FindStringSubmatch(s.Content); m != nil && c.kind != daemonTask && c.kind != noTask {
				if c.kind == timerTask {
					if !stepAt.IsZero() {
						c.started = stepAt
					} else {
						c.started = callAt
					}
				}
				running[m[1]] = c
			}
		}
	})
	expireTimers(running, transcript, lastAt)
	for id, c := range running {
		var kind string
		var isAwaited bool
		switch c.kind {
		case watcherTask:
			watchers++
			kind, isAwaited = agent.JobKindCron, false
		case timerTask:
			awaited++
			kind, isAwaited = agent.JobKindTimer, true
		default:
			awaited++
			kind, isAwaited = agent.JobKindShell, true
		}
		jobs = append(jobs, agent.ActiveJob{
			ID:       id,
			Kind:     kind,
			Source:   agent.JobSourceNative,
			Summary:  c.summary,
			Schedule: c.schedule,
			Awaits:   isAwaited,
		})
	}
	slices.SortFunc(jobs, func(a, b agent.ActiveJob) int {
		return strings.Compare(a.ID, b.ID)
	})
	return awaited, watchers, jobs
}

// mayStartOrEndTask reports whether line could start or cancel a task (a
// PLANNER_RESPONSE calling run_command, schedule, or manage_task) or end a
// running one (a SYSTEM_MESSAGE mentioning a finished command or a sender).
func mayStartOrEndTask(line []byte, hasRunning bool) bool {
	if bytes.Contains(line, plannerMark) &&
		(bytes.Contains(line, runCommandMark) || bytes.Contains(line, scheduleMark) || bytes.Contains(line, manageTaskMark)) {
		return true
	}
	if hasRunning && bytes.Contains(line, systemMessageMark) &&
		(bytes.Contains(line, taskFinishedMark) || bytes.Contains(line, taskSenderMark)) {
		return true
	}
	return false
}

// expireTimers drops one-shot timers whose start step's created_at plus
// DurationSeconds has passed by the transcript's last step timestamp.
// Timers with a TimerCondition can end without a message naming them.
func expireTimers(running map[string]taskCall, transcript string, lastAt time.Time) {
	hasTimer := false
	for _, c := range running {
		if c.kind == timerTask && c.duration > 0 && !c.started.IsZero() {
			hasTimer = true
			break
		}
	}
	if !hasTimer {
		return
	}
	if tailAt := lastStepTime(transcript); tailAt.After(lastAt) {
		lastAt = tailAt
	}
	for id, c := range running {
		if c.kind == timerTask && c.duration > 0 && !c.started.IsZero() && lastAt.After(c.started.Add(c.duration)) {
			delete(running, id)
		}
	}
}

func parseStepTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// lastStepTime is the created_at of the last step in the transcript tail
// that carries one; zero for none.
func lastStepTime(transcript string) time.Time {
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
		var s struct {
			CreatedAt string `json:"created_at"`
		}
		if json.Unmarshal(line, &s) == nil {
			if t := parseStepTime(s.CreatedAt); !t.IsZero() {
				return t
			}
		}
	}
	return time.Time{}
}

// lastStep is the type of the transcript's last step; "" for none.
func lastStep(transcript string) string {
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
		var s struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &s) == nil && s.Type != "" {
			return s.Type
		}
	}
	return ""
}
