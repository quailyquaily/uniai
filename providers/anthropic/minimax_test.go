package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestMiniMaxAdaptiveThinkingRules(t *testing.T) {
	for _, model := range []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash"} {
		t.Run(model+"/drop_none_effort", func(t *testing.T) {
			effort := chat.ReasoningEffortNone
			optsMap := jsonmap.JSONMap{"thinking_type": "disabled"}
			req := &chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options: chat.Options{
					ReasoningEffort: &effort,
					Anthropic:       optsMap,
				},
			}
			body, err := buildRequest(req, model)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body.Thinking != nil || body.OutputConfig != nil {
				t.Fatalf("expected thinking and output_config omitted, got thinking=%#v output_config=%#v", body.Thinking, body.OutputConfig)
			}
			// Must not mutate caller-owned options.
			if *req.Options.ReasoningEffort != chat.ReasoningEffortNone || optsMap["thinking_type"] != "disabled" {
				t.Fatalf("caller options were mutated: effort=%v map=%#v", *req.Options.ReasoningEffort, optsMap)
			}
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if strings.Contains(string(data), `"thinking"`) || strings.Contains(string(data), `"output_config"`) {
				t.Fatalf("unexpected reasoning fields serialized: %s", data)
			}
		})

		t.Run(model+"/valid_efforts", func(t *testing.T) {
			for _, effort := range []chat.ReasoningEffort{
				chat.ReasoningEffortLow,
				chat.ReasoningEffortMedium,
				chat.ReasoningEffortHigh,
				chat.ReasoningEffortXHigh,
				chat.ReasoningEffortMax,
			} {
				e := effort
				req := &chat.Request{
					Model:    model,
					Messages: []chat.Message{chat.User("hello")},
					Options:  chat.Options{ReasoningEffort: &e},
				}
				body, err := buildRequest(req, model)
				if err != nil {
					t.Fatalf("effort %q: unexpected error: %v", effort, err)
				}
				if body.OutputConfig == nil || body.OutputConfig.Effort != string(effort) {
					t.Fatalf("effort %q: got %#v", effort, body.OutputConfig)
				}
			}
		})

		t.Run(model+"/adaptive_and_details", func(t *testing.T) {
			req := &chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options: chat.Options{
					ReasoningDetails: true,
					Anthropic:        jsonmap.JSONMap{"thinking_type": "adaptive"},
				},
			}
			body, err := buildRequest(req, model)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body.Thinking == nil || body.Thinking.Type != "adaptive" || body.Thinking.Display != "" {
				t.Fatalf("unexpected thinking: %#v", body.Thinking)
			}
		})

		t.Run(model+"/reject_minimal_and_budget_and_between_tools", func(t *testing.T) {
			minimal := chat.ReasoningEffortMinimal
			if _, err := buildRequest(&chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options:  chat.Options{ReasoningEffort: &minimal},
			}, model); err == nil {
				t.Fatalf("expected minimal effort to fail")
			}

			budget := 2048
			if _, err := buildRequest(&chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options:  chat.Options{ReasoningBudget: &budget},
			}, model); err == nil {
				t.Fatalf("expected manual reasoning budget to fail")
			}

			if _, err := buildRequest(&chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options:  chat.Options{Anthropic: jsonmap.JSONMap{"thinking_type": "between_tools"}},
			}, model); err == nil {
				t.Fatalf("expected between_tools thinking_type to fail")
			}
		})

		t.Run(model+"/preserves_sampling", func(t *testing.T) {
			temp := 0.5
			topP := 0.9
			body, err := buildRequest(&chat.Request{
				Model:    model,
				Messages: []chat.Message{chat.User("hello")},
				Options:  chat.Options{Temperature: &temp, TopP: &topP},
			}, model)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body.Temperature == nil || *body.Temperature != 0.5 || body.TopP == nil || *body.TopP != 0.9 {
				t.Fatalf("expected sampling preserved, got temp=%v top_p=%v", body.Temperature, body.TopP)
			}
		})
	}
}
