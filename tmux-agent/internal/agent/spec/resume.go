package spec

import "time"

// PastSession is a session that can go on: what the resume popup shows
// and searches. "" and 0 are unknown.
type PastSession struct {
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Window  string `json:"window,omitempty"` // the name of the window it last ran in
	// OwnName: Window is a name the user or a caller gave, which the launcher
	// cannot know; one that a run gave is in the session's record.
	OwnName bool `json:"-"`
	// Repo is the repository of Dir, the folder it resumes in (a worktree's
	// is its main checkout's name); outside git the folder itself, from ~.
	Repo   string `json:"repo"`
	Branch string `json:"branch,omitempty"`
	Dir    string `json:"dir"`
	Model  string `json:"model,omitempty"`
	// ModelName is the model's short name, and Effort its effort's level.
	ModelName string `json:"-"`
	Effort    int    `json:"-"`
	Context   int    `json:"context,omitempty"` // the share of its context used, in percent
	// The first and the last prompt, and the last turn's answer.
	First  string    `json:"first_prompt"`
	Last   string    `json:"last_prompt"`
	Answer string    `json:"last_answer,omitempty"`
	At     time.Time `json:"at"` // of the last prompt or answer
}
