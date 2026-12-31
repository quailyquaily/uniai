package uniai

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/quailyquaily/uniai/chat"
)

// arkServiceTierUnpriced reports whether an ark request ran, or asked to run,
// on a service tier the pricing catalog does not model. The catalog holds
// BytePlus ModelArk's standard (online) rates. Fast, Flex, and Batch have their
// own rates (Fast is billed above standard), so a standard-rate estimate would
// be wrong and none is made. The tier is read from raw
// WithOpenAIOptions{"service_tier": ...} and from the response's service_tier:
// raw is the response a provider returned (Result.Raw or StreamEvent.Raw),
// either a blocking json.RawMessage or the received []json.RawMessage stream
// chunks. "", "default", and "auto" count as standard; "auto" uses a prepaid
// capacity package when one exists and otherwise the standard tier.
func arkServiceTierUnpriced(providerName string, req *chat.Request, raw any) bool {
	if providerName != "ark" {
		return false
	}
	if req != nil && req.Options.OpenAI.HasKey("service_tier") && !arkStandardServiceTier(req.Options.OpenAI.GetString("service_tier")) {
		return true
	}
	switch v := raw.(type) {
	case json.RawMessage:
		return !arkStandardServiceTierFromJSON(v)
	case []json.RawMessage:
		for _, chunk := range v {
			if !arkStandardServiceTierFromJSON(chunk) {
				return true
			}
		}
	case []byte:
		return !arkStandardServiceTierFromJSON(v)
	case interface{ RawJSON() string }:
		return !arkStandardServiceTierFromJSON([]byte(v.RawJSON()))
	}
	return false
}

func arkStandardServiceTierFromJSON(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return true
	}
	var payload struct {
		ServiceTier json.RawMessage `json:"service_tier"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return true
	}
	rawTier := bytes.TrimSpace(payload.ServiceTier)
	if len(rawTier) == 0 || bytes.Equal(rawTier, []byte("null")) {
		return true
	}
	var tier string
	if err := json.Unmarshal(rawTier, &tier); err != nil {
		return false
	}
	return arkStandardServiceTier(tier)
}

func arkStandardServiceTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "", "default", "auto":
		return true
	}
	return false
}
