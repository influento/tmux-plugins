// Package agent is tmux-agent's agent layer: the launcher every agent starts
// through, the neutral events and what they do to flags, records and window
// titles. It knows no agent; adapters implement the SPI in
// tmux-agent/internal/agent/spec, and only the CLI imports them, to register
// them.
package agent

import "github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

// Aliases for adapter SPI symbols referenced by callers outside agent/.
type (
	Agent          = spec.Agent
	Answer         = spec.Answer
	Answerer       = spec.Answerer
	ContextAdviser = spec.ContextAdviser
	Generic        = spec.Generic
	InputCommander = spec.InputCommander
	LimitReader    = spec.LimitReader
	Marker         = spec.Marker
	PastSession    = spec.PastSession
	Pricer         = spec.Pricer
	Registry       = spec.Registry
	Resumer        = spec.Resumer
	RunOwner       = spec.RunOwner
	SessionFiles   = spec.SessionFiles
)

const (
	JobKindShell = spec.JobKindShell
	JobKindWatch = spec.JobKindWatch
	UsageVersion = spec.UsageVersion
)

// CommandName is the name tmux shows for an agent's pane.
func CommandName(a Agent) string { return spec.CommandName(a) }

// NewRegistry returns a registry of agents.
func NewRegistry(agents ...Agent) *Registry { return spec.NewRegistry(agents...) }
