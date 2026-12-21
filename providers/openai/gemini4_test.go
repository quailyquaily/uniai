package openai

import (
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

// Gemini's OpenAI-compatible endpoint accepts minimal only on Gemini Helium,
// accepts xhigh on Neon, Hydrogen, and Helium, and cannot disable reasoning.
func TestGemini4OpenAICompatParameters(t *testing.T) {
	for _, tt := range []struct {
		model   string
		allowed []string
	}{
		{"gemini-4-carbon", []string{"", "low", "medium", "high"}},
		{"gemini-4-argon", []string{"", "low", "medium", "high"}},
		{"gemini-4-neon", []string{"", "low", "medium", "high", "xhigh"}},
		{"google/gemini-4-hydrogen", []string{"", "low", "medium", "high", "xhigh"}},
		{"gemini-helium", []string{"", "minimal", "low", "medium", "high", "xhigh"}},
	} {
		for _, effort := range []chat.ReasoningEffort{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"} {
			temperature, topP := 0.4, 0.7
			req := &chat.Request{Model: tt.model, Messages: []chat.Message{chat.User("hi")},
				Options: chat.Options{Temperature: &temperature, TopP: &topP}}
			if effort != "" {
				req.Options.ReasoningEffort = &effort
			}
			params, err := buildParams(req, "")
			if !containsString(tt.allowed, string(effort)) {
				if err == nil || !strings.Contains(err.Error(), "reasoning effort") {
					t.Errorf("%s/%q: expected local error, got %v", tt.model, effort, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s/%q: %v", tt.model, effort, err)
			}
			if string(params.ReasoningEffort) != string(effort) {
				t.Errorf("%s/%q: reasoning_effort = %q", tt.model, effort, params.ReasoningEffort)
			}
			if params.Temperature.Valid() || params.TopP.Valid() {
				t.Errorf("%s/%q: sampling should be omitted", tt.model, effort)
			}
			if *req.Options.Temperature != 0.4 || *req.Options.TopP != 0.7 {
				t.Fatal("caller options were mutated")
			}
		}
	}

	// Raw options must not bypass the effort restriction.
	for _, tc := range []struct {
		model, effort string
		wantErr       bool
	}{
		{"gemini-4-carbon", "xhigh", true},
		{"gemini-4-neon", "minimal", true},
		{"gemini-4-hydrogen", "minimal", true},
		{"gemini-helium", "minimal", false},
		{"gemini-helium", "none", true},
	} {
		req := &chat.Request{Model: tc.model, Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{OpenAI: jsonmap.JSONMap{"reasoning_effort": tc.effort}}}
		_, err := buildParams(req, "")
		if tc.wantErr && err == nil {
			t.Fatalf("expected raw %s reasoning_effort to be rejected for %s", tc.effort, tc.model)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("expected raw %s reasoning_effort to be accepted for %s: %v", tc.effort, tc.model, err)
		}
	}
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}
