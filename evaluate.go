package uniai

import (
	"context"
	"fmt"

	"github.com/quailyquaily/uniai/evaluate"
	geminidecisions "github.com/quailyquaily/uniai/providers/gemini_decisions"
	openaidecisions "github.com/quailyquaily/uniai/providers/openai_decisions"
	"github.com/quailyquaily/uniai/providers/typesafe"
)

// Evaluate returns one typed judgment for every question over the shared state.
// Emulation, when enabled, is selected before sending any request.
// On error, a non-nil result may preserve reported usage and response details;
// its Answers is nil. Callers should record usage even when err is non-nil.
func (c *Client) Evaluate(ctx context.Context, req evaluate.Request) (*evaluate.Result, error) {
	if req.Provider == "" {
		req.Provider = c.cfg.EvaluateProvider
	}
	if req.Provider == "" {
		req.Provider = "typesafe"
	}
	if req.Provider == arkProviderAlias {
		req.Provider = "ark"
	}
	if req.Model == "" {
		req.Model = c.cfg.EvaluateModel
	}
	if req.EmulationMode == "" {
		req.EmulationMode = c.cfg.EvaluateEmulationMode
	}
	if req.EmulationMode == "" {
		req.EmulationMode = evaluate.EmulationOff
	}
	if err := evaluate.ValidateRequest(&req); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Gemini is native only for the documented Decisions model IDs; any other
	// Gemini model keeps the Chat emulation path.
	geminiDecisions := req.Provider == "gemini" && geminidecisions.IsDecisionsModel(req.Model)
	if geminiDecisions && req.EmulationMode == evaluate.EmulationForce {
		return nil, fmt.Errorf("%w: gemini model %q is served only by the Decisions API and has no Chat emulation path; use emulation mode off or fallback", evaluate.ErrUnsupported, req.Model)
	}
	if (req.Provider == "typesafe" || req.Provider == "openai" || geminiDecisions) && req.EmulationMode != evaluate.EmulationForce {
		req.EmulationMode = evaluate.EmulationOff
		evalHTTPClient := c.cfg.EvaluateHTTPClient
		if evalHTTPClient == nil {
			evalHTTPClient = c.cfg.HTTPClient
		}
		var out *evaluate.Result
		var err error
		switch req.Provider {
		case "typesafe":
			p, initErr := typesafe.New(typesafe.Config{APIKey: c.cfg.TypeSafeAPIKey, BaseURL: c.cfg.TypeSafeAPIBase, HTTPClient: evalHTTPClient, Debug: c.cfg.Debug})
			if initErr != nil {
				return nil, initErr
			}
			out, err = p.Evaluate(ctx, &req)
		case "openai":
			p, initErr := openaidecisions.New(openaidecisions.Config{APIKey: c.cfg.OpenAIAPIKey, BaseURL: c.cfg.OpenAIAPIBase, HTTPClient: evalHTTPClient, Debug: c.cfg.Debug})
			if initErr != nil {
				return nil, initErr
			}
			out, err = p.Evaluate(ctx, &req)
		case "gemini":
			p, initErr := geminidecisions.New(geminidecisions.Config{APIKey: c.cfg.GeminiAPIKey, BaseURL: c.cfg.GeminiAPIBase, HTTPClient: evalHTTPClient, Debug: c.cfg.Debug})
			if initErr != nil {
				return nil, initErr
			}
			out, err = p.Evaluate(ctx, &req)
		}
		if out != nil && out.Usage != nil {
			if cost, ok := c.cfg.Pricing.EstimateEvaluateCost(out.Provider, out.Model, *out.Usage); ok {
				out.Usage.Cost = cost
			}
		}
		return out, err
	}
	if req.EmulationMode == evaluate.EmulationOff {
		if req.Provider == "gemini" {
			return nil, fmt.Errorf("%w: provider %q has a native Evaluate path only for models %q and %q", evaluate.ErrUnsupported, req.Provider, geminidecisions.ModelGeminiDecision1, geminidecisions.ModelGeminiDecision2)
		}
		return nil, fmt.Errorf("%w: provider %q has no native Evaluate path", evaluate.ErrUnsupported, req.Provider)
	}
	switch req.Provider {
	case "openai", "deepseek", "deepseek_cn", "xai", "groq", "meta", "ark", "openai_resp", "openai_codex", "xai_oauth", "sakana", "gemini", "azure", "anthropic", "claude_oauth", "minimax", "bedrock", "cloudflare":
	default:
		return nil, fmt.Errorf("%w: provider %q has no Chat emulation path", evaluate.ErrUnsupported, req.Provider)
	}
	options := cloneEvaluateEmulationOptions(req.EmulationOptions)
	if options == nil {
		options = &evaluate.EmulationOptions{}
	}
	if defaults := cloneEvaluateEmulationOptions(c.cfg.EvaluateEmulationOptions); defaults != nil {
		if options.MaxTokens == nil {
			options.MaxTokens = defaults.MaxTokens
		}
		if options.ReasoningEffort == nil {
			options.ReasoningEffort = defaults.ReasoningEffort
		}
	}
	req.EmulationOptions = options
	if err := evaluate.ValidateRequest(&req); err != nil {
		return nil, err
	}
	if req.Provider == "openai_codex" && options.MaxTokens != nil {
		return nil, fmt.Errorf("%w: openai_codex does not enforce max_tokens", evaluate.ErrUnsupported)
	}
	if (req.Provider == "azure" || req.Provider == "cloudflare") && options.ReasoningEffort != nil {
		return nil, fmt.Errorf("%w: %s Chat adapter does not map reasoning_effort", evaluate.ErrUnsupported, req.Provider)
	}
	return c.evaluateWithChat(ctx, &req)
}

func cloneEvaluateEmulationOptions(options *evaluate.EmulationOptions) *evaluate.EmulationOptions {
	if options == nil {
		return nil
	}
	out := *options
	if options.ReasoningEffort != nil {
		value := *options.ReasoningEffort
		out.ReasoningEffort = &value
	}
	if options.MaxTokens != nil {
		value := *options.MaxTokens
		out.MaxTokens = &value
	}
	return &out
}
