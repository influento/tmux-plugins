package agy

import (
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// The list prices of the Gemini API (USD per 1M tokens), checked against
// ai.google.dev/gemini-api/docs/pricing on 2026-12-07.
var prices = map[string]tally.Price{
	"gemini-4-carbon":       {Rates: tally.Rates{Input: 4, Read: 0.20, Output: 20}},
	"gemini-4-argon":        {Rates: tally.Rates{Input: 4, Read: 0.20, Output: 20}},
	"gemini-4-neon":         {Rates: tally.Rates{Input: 3, Read: 0.15, Output: 15}},
	"gemini-4-hydrogen":     {Rates: tally.Rates{Input: 1.50, Read: 0.075, Output: 7.50}},
	"gemini-3.8-flash":      {Rates: tally.Rates{Input: 0.75, Read: 0.075, Output: 3.75}},
	"gemini-3.5-flash-lite": {Rates: tally.Rates{Input: 0.30, Read: 0.03, Output: 2.50}},
	"gemini-3.1-pro": {
		Rates: tally.Rates{Input: 2, Read: 0.20, Output: 12},
		Long:  tally.Rates{Input: 4, Read: 0.40, Output: 18},
	},
	"gemini-3.1-flash-lite": {Rates: tally.Rates{Input: 0.25, Read: 0.025, Output: 1.50}},
	"gemini-3-pro": {
		Rates: tally.Rates{Input: 2, Read: 0.20, Output: 12},
		Long:  tally.Rates{Input: 4, Read: 0.40, Output: 18},
	},
	"gemini-3-flash": {Rates: tally.Rates{Input: 0.50, Read: 0.05, Output: 3}},
	"gemini-2.5-pro": {
		Rates: tally.Rates{Input: 1.25, Read: 0.125, Output: 10},
		Long:  tally.Rates{Input: 2.50, Read: 0.25, Output: 15},
	},
	"gemini-2.5-flash":      {Rates: tally.Rates{Input: 0.30, Read: 0.03, Output: 2.50}},
	"gemini-2.5-flash-lite": {Rates: tally.Rates{Input: 0.10, Read: 0.01, Output: 0.40}},
}

// longAbove is the prompt context above which a call uses its model's Long price.
const longAbove = 200_000

func longContext(model string, context int64) bool {
	if context <= longAbove {
		return false
	}
	p, ok := (Agy{}).Price(model)
	return ok && p.Long != (tally.Rates{})
}

// Price is the list price of a Gemini model, stripping any trailing effort
// level, "-preview" or "-tiered" suffix when needed. No price list names
// "-tiered" (agy's gemini-4-hydrogen-tiered, 2026-12): Google opens
// Hydrogen to Antigravity by plan tier, so it is taken as the same model.
func (Agy) Price(model string) (tally.Price, bool) {
	if p, ok := prices[model]; ok {
		return p, true
	}
	base, _ := splitModelEffort(model)
	base = strings.TrimSuffix(strings.TrimSuffix(base, "-preview"), "-tiered")
	p, ok := prices[base]
	return p, ok
}
