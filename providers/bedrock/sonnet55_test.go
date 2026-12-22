package bedrock

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestClaude55ReasoningOptions(t *testing.T) {
	for _, model := range []string{"anthropic.claude-sonnet-5-5", "global.anthropic.claude-sonnet-5-5", "global.anthropic.claude-haiku-5-5"} {
		offMode := "between_tools"
		if strings.Contains(model, "haiku") {
			offMode = "disabled"
		}
		for _, mode := range []string{"", "adaptive", offMode} {
			for _, effort := range []chat.ReasoningEffort{"low", "medium", "high", "xhigh", "max", "none", "minimal", "invalid"} {
				payload := map[string]any{}
				err := applyBedrockReasoningOptions(payload, model, chat.Options{
					ReasoningEffort: &effort, ReasoningDetails: true,
					Bedrock: jsonmap.JSONMap{"thinking_type": mode},
				})
				invalid := effort == "none" || effort == "minimal" || effort == "invalid" ||
					(mode == offMode && (effort == "xhigh" || effort == "max"))
				if invalid {
					if err == nil {
						t.Errorf("%s/%s/%s: expected error", model, mode, effort)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				data, _ := json.Marshal(payload["thinking"])
				want := `{"display":"summarized","type":"adaptive"}`
				if mode == offMode {
					want = `{"type":"` + offMode + `"}`
				}
				if string(data) != want {
					t.Errorf("%s/%s/%s: got %s, want %s", model, mode, effort, data, want)
				}
			}
		}
	}
}

func TestClaude56AndFable52ReasoningOptions(t *testing.T) {
	for _, model := range []string{
		"global.anthropic.claude-opus-5-6",
		"global.anthropic.claude-sonnet-5-6",
		"global.anthropic.claude-fable-5-2",
	} {
		for _, mode := range []string{"", "adaptive", "between_tools", "disabled", "enabled"} {
			for _, effort := range []chat.ReasoningEffort{"low", "medium", "high", "xhigh", "max", "none", "minimal"} {
				payload := map[string]any{"temperature": 0.7, "top_p": 0.9, "top_k": 10}
				err := applyBedrockReasoningOptions(payload, model, chat.Options{
					ReasoningEffort:  &effort,
					ReasoningDetails: true,
					Bedrock:          jsonmap.JSONMap{"thinking_type": mode},
				})
				invalid := effort == "none" || effort == "minimal" || (mode != "" && mode != "adaptive")
				if invalid {
					if err == nil {
						t.Errorf("%s/%s/%s: expected error", model, mode, effort)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s/%s/%s: %v", model, mode, effort, err)
				}
				applyBedrockModelOverlay(payload, model)
				for _, field := range []string{"temperature", "top_p", "top_k"} {
					if _, exists := payload[field]; exists {
						t.Errorf("%s: sampling field %s was retained", model, field)
					}
				}
				data, _ := json.Marshal(payload["thinking"])
				if string(data) != `{"display":"summarized","type":"adaptive"}` {
					t.Errorf("%s/%s/%s: got %s", model, mode, effort, data)
				}
			}
		}
	}
}
