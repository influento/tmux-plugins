package agy

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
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

// kindOf is the kind of task a tool call starts.
func kindOf(name string, args fields) taskKind {
	switch {
	case name == "manage_task":
		return killTask
	case name != "run_command" && name != "schedule":
		return noTask
	case args.str("IsDaemon") == "true":
		return daemonTask
	case name == "schedule" && args.str("CronExpression") != "":
		return watcherTask
	case name == "schedule":
		return timerTask
	}
	return awaitedTask
}

// runningTasks counts the background tasks that run, from the
// transcript's last contextTail bytes. agy writes one result step for
// each tool call of an answer, in the calls' order: a result that says
// the call goes on as a task starts one of the call's kind. A command
// ends at its "finished" message, a timer at its first message, any task
// at a manage_task result that cancels it. awaited are those whose end
// wakes the agent; watchers, recurring schedules that are no daemon, run
// on and wake it at each tick. Daemons count as neither. Args are JSON
// values in transcript_full.jsonl and strings in transcript.jsonl.
func runningTasks(transcript string) (awaited, watchers int) {
	var calls []taskKind             // the tool calls of the last answer, in order
	results := 0                     // the result steps since that answer
	running := map[string]taskKind{} // by task id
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
				calls = append(calls, kindOf(c.Name, c.Args))
			}
		case "SYSTEM_MESSAGE":
			for _, m := range taskFinished.FindAllStringSubmatch(s.Content, -1) {
				delete(running, m[1])
			}
			for _, m := range taskSender.FindAllStringSubmatch(s.Content, -1) {
				if running[m[1]] == timerTask {
					delete(running, m[1])
				}
			}
		default:
			k := awaitedTask // a result past the calls the tail shows
			if results < len(calls) {
				k = calls[results]
			}
			results++
			if k == killTask {
				for _, m := range taskCancelled.FindAllStringSubmatch(s.Content, -1) {
					delete(running, m[1])
				}
				continue
			}
			if m := taskStarted.FindStringSubmatch(s.Content); m != nil && k != daemonTask && k != noTask {
				running[m[1]] = k
			}
		}
	}
	for _, k := range running {
		if k == watcherTask {
			watchers++
		} else {
			awaited++
		}
	}
	return awaited, watchers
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
