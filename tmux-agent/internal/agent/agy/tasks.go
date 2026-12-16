package agy

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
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
}

// callOf is the kind and metadata of the task a tool call starts.
func callOf(name string, args fields) taskCall {
	switch {
	case name == "manage_task":
		return taskCall{kind: killTask}
	case name != "run_command" && name != "schedule":
		return taskCall{kind: noTask}
	case args.str("IsDaemon") == "true":
		return taskCall{kind: daemonTask}
	case name == "schedule" && args.str("CronExpression") != "":
		return taskCall{
			kind:     watcherTask,
			summary:  truncRunes(firstLineOf(args.str("Prompt")), 64),
			schedule: args.str("CronExpression"),
		}
	case name == "schedule":
		sched := ""
		if d := args.str("DurationSeconds"); d != "" {
			sched = d + "s"
		}
		return taskCall{
			kind:     timerTask,
			summary:  truncRunes(firstLineOf(args.str("Prompt")), 64),
			schedule: sched,
		}
	}
	return taskCall{
		kind:    awaitedTask,
		summary: truncRunes(firstLineOf(args.str("CommandLine")), 64),
	}
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if line, _, ok := strings.Cut(s, "\n"); ok {
		return strings.TrimSpace(line)
	}
	return s
}

// runningTasks counts the background tasks that run, from the
// transcript's last contextTail bytes, and returns them as ActiveJobs.
// agy writes one result step for each tool call of an answer, in the
// calls' order: a result that says the call goes on as a task starts one
// of the call's kind. A command ends at its "finished" message, a timer
// at its first message, any task at a manage_task result that cancels it.
// awaited are those whose end wakes the agent; watchers, recurring
// schedules that are no daemon, run on and wake it at each tick. Daemons
// count as neither. Args are JSON values in transcript_full.jsonl and
// strings in transcript.jsonl.
func runningTasks(transcript string) (awaited, watchers int, jobs []agent.ActiveJob) {
	var calls []taskCall             // the tool calls of the last answer, in order
	results := 0                     // the result steps since that answer
	running := map[string]taskCall{} // by task id
	for _, line := range tailLines(transcript) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var s struct {
			Type      string `json:"type"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Name string `json:"name"`
				Args fields `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &s) != nil {
			continue
		}
		switch s.Type {
		case "PLANNER_RESPONSE", "USER_INPUT":
			calls, results = calls[:0], 0
			for _, c := range s.ToolCalls {
				calls = append(calls, callOf(c.Name, c.Args))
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
			c := taskCall{kind: awaitedTask} // a result past the calls the tail shows
			if results < len(calls) {
				c = calls[results]
			}
			results++
			if c.kind == killTask {
				for _, m := range taskCancelled.FindAllStringSubmatch(s.Content, -1) {
					delete(running, m[1])
				}
				continue
			}
			if m := taskStarted.FindStringSubmatch(s.Content); m != nil && c.kind != daemonTask && c.kind != noTask {
				running[m[1]] = c
			}
		}
	}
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

// lastStep is the type of the transcript's last step; "" for none.
func lastStep(transcript string) string {
	for _, line := range slices.Backward(tailLines(transcript)) {
		var s struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &s) == nil && s.Type != "" {
			return s.Type
		}
	}
	return ""
}
