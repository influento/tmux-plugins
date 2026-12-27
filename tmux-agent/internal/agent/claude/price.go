package claude

import (
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

var _ agent.Pricer = Claude{}

// The list prices of the Claude API. The reports count the tokens of a model
// that is not here as unpriced.
var prices = map[string]tally.Price{
	"claude-opus-5-6":   {Rates: tally.Rates{Input: 4, Write5m: 5, Write1h: 8, Read: 0.20, Output: 20}},
	"claude-opus-5-5":   {Rates: tally.Rates{Input: 4, Write5m: 5, Write1h: 8, Read: 0.20, Output: 20}},
	"claude-fable-5-2":  {Rates: tally.Rates{Input: 8, Write5m: 10, Write1h: 16, Read: 0.20, Output: 40}},
	"claude-sonnet-5-6": {Rates: tally.Rates{Input: 2, Write5m: 2.50, Write1h: 4, Read: 0.10, Output: 10}},
	"claude-sonnet-5-5": {Rates: tally.Rates{Input: 2, Write5m: 2.50, Write1h: 4, Read: 0.10, Output: 10}},
	"claude-haiku-5-5": {
		Rates: tally.Rates{Input: 0.10, Write5m: 0.125, Write1h: 0.20, Read: 0.01, Output: 0.50},
		Long:  tally.Rates{Input: 0.50, Write5m: 0.625, Write1h: 1, Read: 0.05, Output: 2.50},
	},
}

// longAbove is the context above which a call has its model's Long price.
const longAbove = 100_000

func longContext(model string, context int64) bool {
	return context > longAbove && prices[model].Long != tally.Rates{}
}

// Price is the list price of a model.
func (Claude) Price(model string) (tally.Price, bool) {
	p, ok := prices[model]
	return p, ok
}
