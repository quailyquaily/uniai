package uniai

import (
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func TestWrapPrefixedChatStreamUsageKeepsPrefixWhenFinalEventHasNoUsage(t *testing.T) {
	prefix := chat.Usage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120, Cost: &chat.UsageCost{Currency: "USD", Total: 0.5}}
	var got *chat.Usage
	onStream := wrapPrefixedChatStreamUsage(prefix, true, func(ev chat.StreamEvent) error {
		got = ev.Usage
		return nil
	})
	if err := onStream(chat.StreamEvent{Done: true}); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.InputTokens != 100 || got.Cost == nil || got.Cost.Total != 0.5 {
		t.Fatalf("final usage = %#v", got)
	}
}

func TestPricingRejectsDetailKeysThatNormalizeToOneCounter(t *testing.T) {
	_, err := ParsePricingYAML([]byte(`
chat:
  - model: m
    input_usd_per_million: 1
    output_usd_per_million: 1
    cache_creation_input_detail_usd_per_million:
      ephemeral_5m_input_tokens: 1
      Ephemeral_5m_input_tokens: 100
`))
	if err == nil || !strings.Contains(err.Error(), "duplicate keys") {
		t.Fatalf("expected a duplicate key error, got %v", err)
	}
}
