package uniai

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/quailyquaily/uniai/audio"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/classify"
	"github.com/quailyquaily/uniai/embedding"
	"github.com/quailyquaily/uniai/image"
	"github.com/quailyquaily/uniai/internal/modelcompat"
	"github.com/quailyquaily/uniai/providers/anthropic"
	"github.com/quailyquaily/uniai/providers/azure"
	"github.com/quailyquaily/uniai/providers/bedrock"
	"github.com/quailyquaily/uniai/providers/cloudflare"
	"github.com/quailyquaily/uniai/providers/codex"
	"github.com/quailyquaily/uniai/providers/gemini"
	"github.com/quailyquaily/uniai/providers/openai"
	openairesp "github.com/quailyquaily/uniai/providers/openai_resp"
	"github.com/quailyquaily/uniai/providers/xaioauth"
	"github.com/quailyquaily/uniai/rerank"
)

type Client struct {
	cfg Config

	embeddingClient *embedding.Client
	imageClient     *image.Client
	rerankClient    *rerank.Client
	classifyClient  *classify.Client
	audioClient     *audio.Client
}

func New(cfg Config) *Client {
	cfg = cfg.withDefaults()
	var estimateAudioCost func(provider, model string, usage audio.Usage) (*chat.UsageCost, bool)
	if pricing := cfg.Pricing; pricing != nil {
		estimateAudioCost = func(provider, model string, usage audio.Usage) (*chat.UsageCost, bool) {
			if provider == "minimax" && modelcompat.IsMiniMaxChinaBase(cfg.MiniMaxAPIBase) {
				provider = "minimax_cn"
			}
			return pricing.EstimateAudioCostWithInferenceProvider(provider, model, usage)
		}
	}
	return &Client{
		cfg: cfg,
		embeddingClient: embedding.New(embedding.Config{
			JinaAPIKey:          cfg.JinaAPIKey,
			JinaAPIBase:         cfg.JinaAPIBase,
			OpenAIAPIKey:        cfg.OpenAIAPIKey,
			OpenAIAPIBase:       cfg.OpenAIAPIBase,
			GeminiAPIKey:        cfg.GeminiAPIKey,
			GeminiAPIBase:       cfg.GeminiAPIBase,
			CloudflareAccountID: cfg.CloudflareAccountID,
			CloudflareAPIToken:  cfg.CloudflareAPIToken,
			CloudflareAPIBase:   cfg.CloudflareAPIBase,
			HTTPClient:          cfg.HTTPClient,
		}),
		imageClient: image.New(image.Config{
			OpenAIAPIKey:        cfg.OpenAIAPIKey,
			OpenAIAPIBase:       cfg.OpenAIAPIBase,
			GeminiAPIKey:        cfg.GeminiAPIKey,
			CloudflareAccountID: cfg.CloudflareAccountID,
			CloudflareAPIToken:  cfg.CloudflareAPIToken,
			CloudflareAPIBase:   cfg.CloudflareAPIBase,
			HTTPClient:          cfg.HTTPClient,
		}),
		rerankClient: rerank.New(rerank.Config{
			JinaAPIKey:  cfg.JinaAPIKey,
			JinaAPIBase: cfg.JinaAPIBase,
			HTTPClient:  cfg.HTTPClient,
		}),
		classifyClient: classify.New(classify.Config{
			JinaAPIKey:  cfg.JinaAPIKey,
			JinaAPIBase: cfg.JinaAPIBase,
			HTTPClient:  cfg.HTTPClient,
		}),
		audioClient: audio.New(audio.Config{
			OpenAIAPIKey:        cfg.OpenAIAPIKey,
			OpenAIAPIBase:       cfg.OpenAIAPIBase,
			CloudflareAccountID: cfg.CloudflareAccountID,
			CloudflareAPIToken:  cfg.CloudflareAPIToken,
			CloudflareAPIBase:   cfg.CloudflareAPIBase,
			DoubaoSpeechAPIKey:  cfg.DoubaoSpeechAPIKey,
			DoubaoSpeechAPIBase: cfg.DoubaoSpeechAPIBase,
			MiniMaxAPIKey:       cfg.MiniMaxAPIKey,
			MiniMaxAPIBase:      cfg.MiniMaxAPIBase,
			HTTPClient:          cfg.HTTPClient,
			EstimateCost:        estimateAudioCost,
		}),
	}
}

func (c *Client) Chat(ctx context.Context, opts ...chat.Option) (*chat.Result, error) {
	req, err := chat.BuildRequest(opts...)
	if err != nil {
		return nil, err
	}

	providerName := req.Provider
	if providerName == "" {
		providerName = c.cfg.Provider
	}
	if providerName == "" {
		providerName = "openai"
	}
	if providerName == arkProviderAlias {
		providerName = "ark"
	}
	req.Provider = providerName
	mode := req.Options.ToolsEmulationMode
	if mode == "" {
		mode = chat.ToolsEmulationOff
	}
	userOnStream := req.Options.OnStream
	if userOnStream != nil {
		if len(req.Tools) > 0 && mode != chat.ToolsEmulationOff {
			// Tool emulation owns streaming so it can emit only the final text response
			// and attach aggregated usage/cost for the whole Chat() call.
			req.Options.OnStream = nil
		} else {
			req.Options.OnStream = c.wrapChatStreamCost(providerName, req, userOnStream)
		}
	}
	if len(req.Tools) > 0 && mode == chat.ToolsEmulationForce {
		if err := c.validateEmulatedCacheControl(providerName, req); err != nil {
			return nil, err
		}
		resp, err := c.chatWithToolEmulation(ctx, providerName, req, nil, userOnStream)
		chat.EnsureResultParts(resp)
		return resp, err
	}
	resp, err := c.chatOnce(ctx, providerName, req)
	if err != nil {
		return nil, err
	}
	if len(req.Tools) == 0 {
		c.annotateChatResultCost(providerName, req, resp)
		chat.EnsureResultParts(resp)
		return resp, nil
	}
	if len(resp.ToolCalls) > 0 {
		c.annotateChatResultCost(providerName, req, resp)
		chat.EnsureResultParts(resp)
		return resp, nil
	}
	if mode == chat.ToolsEmulationOff {
		c.annotateChatResultCost(providerName, req, resp)
		chat.EnsureResultParts(resp)
		return resp, nil
	}
	resp, err = c.chatWithToolEmulation(ctx, providerName, req, resp, userOnStream)
	chat.EnsureResultParts(resp)
	return resp, err
}

// validateEmulatedCacheControl refuses explicit cache controls that forced
// tool emulation would otherwise drop. Emulation never sends tool
// definitions, so a cache mark on a tool cannot be honoured on any provider.
// OpenAI-compatible providers also check the original message parts here,
// before emulation rewrites the request.
func (c *Client) validateEmulatedCacheControl(providerName string, req *chat.Request) error {
	for _, tool := range req.Tools {
		if tool.CacheControl != nil {
			return fmt.Errorf("%s provider does not support explicit cache control on tools with forced tool emulation", providerName)
		}
	}
	switch providerName {
	case "openai", "deepseek", "deepseek_cn", "xai", "groq", "meta", "ark":
		return openai.ValidateCacheControl(req, c.cfg.OpenAIModel)
	}
	return nil
}

func (c *Client) annotateChatResultCost(providerName string, req *chat.Request, resp *chat.Result) {
	if resp == nil || resp.Usage.Cost != nil || c.cfg.Pricing == nil {
		return
	}
	model := c.resolveChatCostModel(providerName, req, resp)
	if cost, ok := c.estimateChatUsageCost(providerName, req, model, resp.Usage, resp.Raw); ok {
		resp.Usage.Cost = cost
	}
}

func (c *Client) wrapChatStreamCost(providerName string, req *chat.Request, onStream chat.OnStreamFunc) chat.OnStreamFunc {
	if onStream == nil {
		return nil
	}
	model := c.resolveChatRequestedModel(providerName, req)
	return func(ev chat.StreamEvent) error {
		if ev.Done && ev.Usage != nil && ev.Usage.Cost == nil && c.cfg.Pricing != nil {
			usage := *ev.Usage
			if cost, ok := c.estimateChatUsageCost(providerName, req, model, usage, ev.Raw); ok {
				usage.Cost = cost
				ev.Usage = &usage
			}
		}
		return onStream(ev)
	}
}

// estimateChatUsageCost prices usage from one provider response. raw is that
// response (Result.Raw or StreamEvent.Raw); it and req decide whether the
// request ran on a tier the catalog prices.
func (c *Client) estimateChatUsageCost(providerName string, req *chat.Request, model string, usage chat.Usage, raw any) (*chat.UsageCost, bool) {
	if c.cfg.Pricing == nil {
		return nil, false
	}
	if usage.Cost != nil {
		return usage.Cost, true
	}
	if arkServiceTierUnpriced(providerName, req, raw) {
		return nil, false
	}
	if model == "" {
		model = c.resolveChatRequestedModel(providerName, req)
	}
	inferenceProvider := ""
	if req != nil {
		inferenceProvider = req.InferenceProvider
	}
	if inferenceProvider == "" {
		inferenceProvider = c.inferChatPricingProvider(providerName)
	}
	return c.cfg.Pricing.EstimateChatCostWithInferenceProvider(inferenceProvider, model, usage)
}

func (c *Client) inferChatPricingProvider(providerName string) string {
	switch providerName {
	case "deepseek_cn":
		return "deepseek_cn"
	case "minimax":
		if modelcompat.IsMiniMaxChinaBase(c.cfg.MiniMaxAPIBase) {
			return "minimax_cn"
		}
		return "minimax"
	case "openai", "openai_resp":
		if modelcompat.IsMiniMaxChinaBase(c.cfg.OpenAIAPIBase) {
			return "minimax_cn"
		}
	case "anthropic":
		if modelcompat.IsMiniMaxChinaBase(c.cfg.AnthropicAPIBase) {
			return "minimax_cn"
		}
	}
	return ""
}

func (c *Client) resolveChatCostModel(providerName string, req *chat.Request, resp *chat.Result) string {
	if resp != nil && resp.Model != "" {
		return resp.Model
	}
	return c.resolveChatRequestedModel(providerName, req)
}

func (c *Client) resolveChatRequestedModel(providerName string, req *chat.Request) string {
	if req != nil && req.Model != "" {
		return req.Model
	}
	switch providerName {
	case "gemini":
		if c.cfg.GeminiModel != "" {
			return c.cfg.GeminiModel
		}
		return c.cfg.OpenAIModel
	case "azure":
		return c.cfg.AzureOpenAIModel
	case "anthropic", "claude_oauth":
		return c.cfg.AnthropicModel
	case "minimax":
		return c.cfg.MiniMaxModel
	case "bedrock":
		return c.cfg.AwsBedrockModelArn
	default:
		return c.cfg.OpenAIModel
	}
}

func (c *Client) subscriptionHTTPClient() *http.Client {
	if c.cfg.SubscriptionHTTPClient != nil {
		return c.cfg.SubscriptionHTTPClient
	}
	return c.cfg.HTTPClient
}

func (c *Client) chatOnce(ctx context.Context, providerName string, req *chat.Request) (*chat.Result, error) {
	switch providerName {
	case "openai", "deepseek", "deepseek_cn", "xai", "groq", "meta", "ark":
		base := c.cfg.OpenAIAPIBase
		switch providerName {
		case "deepseek", "deepseek_cn":
			base = deepseekAPIBase
		case "xai":
			base = xaiAPIBase
		case "groq":
			base = groqAPIBase
		case "meta":
			base = resolveMetaAPIBase(c.cfg.OpenAIAPIBase)
		case "ark":
			base = resolveArkAPIBase(c.cfg.OpenAIAPIBase)
		}

		p, err := openai.New(openai.Config{
			APIKey:       c.cfg.OpenAIAPIKey,
			BaseURL:      base,
			DefaultModel: c.cfg.OpenAIModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			MaxRetries:   c.cfg.MaxRetries,
			Debug:        c.cfg.Debug,
			Ark:          providerName == "ark",
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "openai_codex":
		if c.cfg.CodexSubscription != nil {
			p, err := codex.New(codex.Config{
				CredentialSource: c.cfg.CodexSubscription,
				DefaultModel:     c.cfg.OpenAIModel,
				Headers:          c.cfg.ChatHeaders,
				HTTPClient:       c.subscriptionHTTPClient(),
				MaxRetries:       c.cfg.MaxRetries,
				Debug:            c.cfg.Debug,
			})
			if err != nil {
				return nil, err
			}
			return p.Chat(ctx, req)
		}
		fallthrough
	case "openai_resp":
		p, err := openairesp.New(openairesp.Config{
			APIKey:       c.cfg.OpenAIAPIKey,
			BaseURL:      c.cfg.OpenAIAPIBase,
			DefaultModel: c.cfg.OpenAIModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			MaxRetries:   c.cfg.MaxRetries,
			Debug:        c.cfg.Debug,
			OpenAICodex:  providerName == "openai_codex",
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "xai_oauth":
		p, err := xaioauth.New(xaioauth.Config{
			CredentialSource: c.cfg.XAISubscription,
			DefaultModel:     c.cfg.OpenAIModel,
			Headers:          c.cfg.ChatHeaders,
			HTTPClient:       c.subscriptionHTTPClient(),
			MaxRetries:       c.cfg.MaxRetries,
			Debug:            c.cfg.Debug,
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "sakana":
		p, err := openairesp.New(openairesp.Config{
			APIKey:       c.cfg.OpenAIAPIKey,
			BaseURL:      resolveSakanaAPIBase(c.cfg.OpenAIAPIBase),
			DefaultModel: c.cfg.OpenAIModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			MaxRetries:   c.cfg.MaxRetries,
			Debug:        c.cfg.Debug,
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "gemini":
		apiKey := c.cfg.GeminiAPIKey
		if apiKey == "" {
			apiKey = c.cfg.OpenAIAPIKey
		}
		geminiModel := c.cfg.GeminiModel
		if geminiModel == "" {
			geminiModel = c.cfg.OpenAIModel
		}
		p, err := gemini.New(gemini.Config{
			APIKey:       apiKey,
			BaseURL:      c.cfg.GeminiAPIBase,
			DefaultModel: geminiModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			Debug:        c.cfg.Debug,
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "azure":
		p, err := azure.New(azure.Config{
			APIKey:     c.cfg.AzureOpenAIAPIKey,
			Endpoint:   c.cfg.AzureOpenAIEndpoint,
			Deployment: c.cfg.AzureOpenAIModel,
			APIVersion: c.cfg.AzureOpenAIAPIVersion,
			Headers:    c.cfg.ChatHeaders,
			HTTPClient: c.cfg.HTTPClient,
			MaxRetries: c.cfg.MaxRetries,
			Debug:      c.cfg.Debug,
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	case "claude_oauth":
		if c.cfg.ClaudeSubscription == nil {
			return nil, fmt.Errorf("Claude subscription credential source is required")
		}
		p := anthropic.New(anthropic.Config{
			CredentialSource: c.cfg.ClaudeSubscription,
			DefaultModel:     c.cfg.AnthropicModel,
			Headers:          c.cfg.ChatHeaders,
			HTTPClient:       c.subscriptionHTTPClient(),
			ClaudeCode:       c.cfg.ClaudeCode,
			Debug:            c.cfg.Debug,
		})
		return p.Chat(ctx, req)

	case "anthropic":
		p := anthropic.New(anthropic.Config{
			APIKey:       c.cfg.AnthropicAPIKey,
			APIBase:      c.cfg.AnthropicAPIBase,
			DefaultModel: c.cfg.AnthropicModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			Debug:        c.cfg.Debug,
		})
		return p.Chat(ctx, req)

	case "minimax":
		if strings.TrimSpace(c.cfg.MiniMaxAPIKey) == "" {
			return nil, fmt.Errorf("minimax api key is required")
		}
		p := anthropic.New(anthropic.Config{
			APIKey:       c.cfg.MiniMaxAPIKey,
			APIBase:      resolveMiniMaxAPIBase(c.cfg.MiniMaxAPIBase),
			DefaultModel: c.cfg.MiniMaxModel,
			Headers:      c.cfg.ChatHeaders,
			HTTPClient:   c.cfg.HTTPClient,
			Debug:        c.cfg.Debug,
		})
		return p.Chat(ctx, req)

	case "bedrock":
		p := bedrock.New(bedrock.Config{
			AwsKey:          c.cfg.AwsKey,
			AwsSecret:       c.cfg.AwsSecret,
			AwsSessionToken: c.cfg.AwsSessionToken,
			AwsRegion:       c.cfg.AwsRegion,
			ModelArn:        c.cfg.AwsBedrockModelArn,
			Headers:         c.cfg.ChatHeaders,
			HTTPClient:      c.cfg.HTTPClient,
			MaxRetries:      c.cfg.MaxRetries,
			Debug:           c.cfg.Debug,
		})
		return p.Chat(ctx, req)

	case "cloudflare":
		p, err := cloudflare.New(cloudflare.Config{
			AccountID:  c.cfg.CloudflareAccountID,
			APIToken:   c.cfg.CloudflareAPIToken,
			APIBase:    c.cfg.CloudflareAPIBase,
			Headers:    c.cfg.ChatHeaders,
			HTTPClient: c.cfg.HTTPClient,
			Debug:      c.cfg.Debug,
		})
		if err != nil {
			return nil, err
		}
		return p.Chat(ctx, req)

	default:
		return nil, fmt.Errorf("provider %s not supported", providerName)
	}
}

func (c *Client) Embedding(ctx context.Context, opts ...embedding.Option) (*embedding.Result, error) {
	if c.embeddingClient == nil {
		return nil, fmt.Errorf("embedding client not configured")
	}
	return c.embeddingClient.Create(ctx, opts...)
}

func (c *Client) Image(ctx context.Context, opts ...image.Option) (*image.Result, error) {
	if c.imageClient == nil {
		return nil, fmt.Errorf("image client not configured")
	}
	req := image.BuildRequest(opts...)
	resp, err := c.imageClient.Create(ctx, opts...)
	c.annotateImageResultCost(req.Provider, req.Model, resp)
	return resp, err
}

func (c *Client) EditImage(ctx context.Context, opts ...image.ImageEditOption) (*image.Result, error) {
	if c.imageClient == nil {
		return nil, fmt.Errorf("image client not configured")
	}
	req := image.BuildEditRequest(opts...)
	resp, err := c.imageClient.Edit(ctx, opts...)
	c.annotateImageResultCost(req.Provider, req.Model, resp)
	return resp, err
}

func (c *Client) annotateImageResultCost(inferenceProvider, model string, resp *image.Result) {
	if resp == nil || resp.Usage.Cost != nil || c.cfg.Pricing == nil {
		return
	}
	if cost, ok := c.cfg.Pricing.EstimateImageCostWithInferenceProvider(inferenceProvider, model, resp.Usage); ok {
		resp.Usage.Cost = cost
	}
}

// Audio transcribes audio bytes, base64 audio, or a reader. Doubao Speech
// (WithAudioProvider("doubao_speech")) uses its synchronous turbo API; use
// AudioTask to transcribe a URL. MiniMax (WithAudioProvider("minimax")) uses
// POST /v1/speech_to_text with stream=false.
func (c *Client) Audio(ctx context.Context, opts ...audio.Option) (*audio.Result, error) {
	if c.audioClient == nil {
		return nil, fmt.Errorf("audio client not configured")
	}
	return c.audioClient.Create(ctx, opts...)
}

// AudioTask transcribes audio with a provider task API. For Doubao Speech (the
// default provider), it transcribes by URL (WithAudioURL), polling in standard
// mode until the task ends or ctx is done. For MiniMax
// (WithAudioProvider("minimax")), which has no async task API, it performs the
// same synchronous /v1/speech_to_text upload as Audio. See audio.Client.Task.
func (c *Client) AudioTask(ctx context.Context, opts ...audio.Option) (*audio.Result, error) {
	if c.audioClient == nil {
		return nil, fmt.Errorf("audio client not configured")
	}
	return c.audioClient.Task(ctx, opts...)
}

// Speech synthesizes text. OpenAI requests run over the Realtime API with a
// Realtime model such as "gpt-realtime-2.1-mini"; Doubao Speech requests
// (WithSpeechProvider("doubao_speech")) use its TTS 3.0 HTTP streaming API;
// MiniMax requests (WithSpeechProvider("minimax")) use POST /v1/t2a_v2 with
// stream=true. See audio.Client.Speech.
// Read resp.Audio to the end, then resp.Usage() carries the usage and cost.
func (c *Client) Speech(ctx context.Context, opts ...audio.SpeechOption) (*audio.SpeechResult, error) {
	if c.audioClient == nil {
		return nil, fmt.Errorf("audio client not configured")
	}
	return c.audioClient.Speech(ctx, opts...)
}

func (c *Client) Rerank(ctx context.Context, opts ...rerank.Option) (*rerank.Result, error) {
	if c.rerankClient == nil {
		return nil, fmt.Errorf("rerank client not configured")
	}
	return c.rerankClient.Rerank(ctx, opts...)
}

func (c *Client) Classify(ctx context.Context, opts ...classify.Option) (*classify.Result, error) {
	if c.classifyClient == nil {
		return nil, fmt.Errorf("classify client not configured")
	}
	return c.classifyClient.Classify(ctx, opts...)
}
