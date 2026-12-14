package agy_test

import (
	"math"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

func TestPrice(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	cases := []struct {
		model   string
		wantOK  bool
		wantIn  float64
		wantOut float64
		wantRd  float64
		hasLong bool
	}{
		{"gemini-4-carbon", true, 4, 20, 0.20, false},
		{"gemini-4-argon", true, 4, 20, 0.20, false},
		{"gemini-4-neon", true, 3, 15, 0.15, false},
		{"gemini-4-neon-medium", true, 3, 15, 0.15, false},
		{"gemini-4-hydrogen-high", true, 1.50, 7.50, 0.075, false},
		{"gemini-4-hydrogen-tiered-xhigh", true, 1.50, 7.50, 0.075, false},
		{"gemini-3.8-flash", true, 0.75, 3.75, 0.075, false},
		{"gemini-3.5-flash-lite", true, 0.30, 2.50, 0.03, false},
		{"gemini-3.1-pro-preview", true, 2, 12, 0.20, true},
		{"gemini-3.1-pro-preview-high", true, 2, 12, 0.20, true},
		{"gemini-3.1-flash-lite", true, 0.25, 1.50, 0.025, false},
		{"gemini-3-pro", true, 2, 12, 0.20, true},
		{"gemini-3-flash-preview", true, 0.50, 3, 0.05, false},
		{"gemini-2.5-pro", true, 1.25, 10, 0.125, true},
		{"gemini-2.5-flash", true, 0.30, 2.50, 0.03, false},
		{"gemini-2.5-flash-lite", true, 0.10, 0.40, 0.01, false},
		{"unknown-model", false, 0, 0, 0, false},
		{"", false, 0, 0, 0, false},
	}

	for _, tc := range cases {
		p, ok := a.Price(tc.model)
		if ok != tc.wantOK {
			t.Errorf("Price(%q) ok = %v, want %v", tc.model, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if p.Input != tc.wantIn || p.Output != tc.wantOut || p.Read != tc.wantRd {
			t.Errorf("Price(%q) = %+v, want Input=%v Read=%v Output=%v", tc.model, p.Rates, tc.wantIn, tc.wantRd, tc.wantOut)
		}
		if gotLong := p.Long != (tally.Rates{}); gotLong != tc.hasLong {
			t.Errorf("Price(%q) hasLong = %v, want %v", tc.model, gotLong, tc.hasLong)
		}
	}
}

func TestReadUsageLongContext(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	p := writeTranscript(t,
		// <= 200k on long-tiered model: not long.
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-07T10:00:00Z","model":"gemini-3.1-pro-preview","input_tokens":50000,"cache_read_tokens":150000,"output_tokens":1000}`,
		// > 200k on long-tiered model: marked long.
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-12-07T10:00:05Z","model":"gemini-3.1-pro-preview","input_tokens":50001,"cache_read_tokens":150000,"output_tokens":1000}`,
		// > 200k on flat-rate model: not long.
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-07T10:00:10Z","model":"gemini-4-neon-medium","input_tokens":50001,"cache_read_tokens":200000,"output_tokens":1000}`,
	)

	r, err := a.ReadUsage(p, 0, nil)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	if len(r.Calls) != 3 {
		t.Fatalf("len(Calls) = %d, want 3", len(r.Calls))
	}
	if r.Calls[0].Tokens.Long != (store.LongTokens{}) {
		t.Errorf("call 0 (200k pro) unexpectedly marked Long: %+v", r.Calls[0].Tokens.Long)
	}
	wantLong := store.LongTokens{Input: 50001, CacheRead: 150000, Output: 1000}
	if r.Calls[1].Tokens.Long != wantLong {
		t.Errorf("call 1 (200001 pro) Long = %+v, want %+v", r.Calls[1].Tokens.Long, wantLong)
	}
	if r.Calls[2].Tokens.Long != (store.LongTokens{}) {
		t.Errorf("call 2 (250k neon) unexpectedly marked Long: %+v", r.Calls[2].Tokens.Long)
	}
}

func TestSpendersUsesAgyPrices(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	data := tally.Data{
		Entries: []tally.Entry{
			{
				Agent:   "agy",
				Session: "s1",
				Where:   "~/proj-a",
				Model:   "gemini-4-neon",
				At:      now,
				Tokens:  store.Tokens{Input: 1_000_000, CacheRead: 1_000_000, Output: 100_000},
			},
			{
				Agent:   "agy",
				Session: "s2",
				Where:   "~/proj-b",
				Model:   "gemini-3.1-pro-preview",
				At:      now,
				Tokens:  store.Tokens{Input: 1_000_000, Output: 100_000}.AsLong(),
			},
		},
	}
	prices := func(agentName, model string) (tally.Price, bool) {
		if agentName == "agy" {
			return a.Price(model)
		}
		return tally.Price{}, false
	}
	rep := tally.Spenders(data, tally.Options{Since: now.Add(-time.Hour)}, prices)
	if rep.Unpriced != 0 {
		t.Fatalf("Unpriced = %d, want 0", rep.Unpriced)
	}
	// s1: 1M*3 + 1M*0.15 + 0.1M*15 = 3 + 0.15 + 1.50 = 4.65
	// s2 (long): 1M*4 + 0.1M*18 = 4 + 1.80 = 5.80
	// total = 10.45
	const wantTotal = 10.45
	if math.Abs(rep.USD-wantTotal) > 1e-9 {
		t.Errorf("USD = %.6f, want %.6f", rep.USD, wantTotal)
	}
}
