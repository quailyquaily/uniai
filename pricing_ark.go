package uniai

import (
	"strings"

	openaisdk "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
)

// arkServiceTierUnpriced reports whether an ark request ran, or asked to run,
// on a service tier the pricing catalog does not model. The catalog holds
// BytePlus ModelArk's standard (online) rates. Fast, Flex, and Batch have their
// own rates (Fast is billed above standard), so a standard-rate estimate would
// be wrong and none is made. The tier is read from raw
// WithOpenAIOptions{"service_tier": ...} and, when the response is available,
// from its service_tier field. "", "default", and "auto" count as standard;
// "auto" uses a prepaid capacity package when one exists and otherwise the
// standard tier.
func arkServiceTierUnpriced(providerName string, req *chat.Request, resp *chat.Result) bool {
	if providerName != "ark" {
		return false
	}
	if req != nil && req.Options.OpenAI.HasKey("service_tier") && !arkStandardServiceTier(req.Options.OpenAI.GetString("service_tier")) {
		return true
	}
	if resp != nil {
		if raw, ok := resp.Raw.(*openaisdk.ChatCompletion); ok && raw != nil && !arkStandardServiceTier(string(raw.ServiceTier)) {
			return true
		}
	}
	return false
}

func arkStandardServiceTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "", "default", "auto":
		return true
	}
	return false
}
