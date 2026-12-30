package uniai

import (
	"net/http"

	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/internal/providers/doubao"
	"github.com/quailyquaily/uniai/internal/providers/minimax"
	"github.com/quailyquaily/uniai/providers/anthropic"
	"github.com/quailyquaily/uniai/subscription"
	"github.com/quailyquaily/uniai/subscription/claude/claudecode"
)

// Config provides shared configuration for uniai clients.
// Fields are optional and used by specific providers/features.
type Config struct {
	Provider string
	Debug    bool

	// HTTPClient is an optional per-client HTTP client used across Chat,
	// CountTokens, ListModels, Evaluate, Embedding, Image, EditImage, Audio,
	// AudioTask, Speech, Rerank, and Classify unless overridden by a
	// route-specific client (ModelsHTTPClient, EvaluateHTTPClient, or
	// SubscriptionHTTPClient). Neither HTTPClient nor its Transport is mutated
	// in place. When nil, each route keeps its default HTTP client.
	HTTPClient *http.Client

	// MaxRetries controls transport-level request retries on retry-enabled
	// routes (OpenAI Chat Completions and compatible providers, OpenAI
	// Responses and API-key Codex/Sakana, Azure OpenAI, subscription Codex
	// and xAI OAuth, and AWS Bedrock). When nil, each route keeps its default
	// retry policy (for example, 3 total attempts on Bedrock). Values <= 0
	// disable retries (single attempt). Positive values retry up to
	// *MaxRetries times (total attempts = *MaxRetries + 1). OpenAI Responses
	// CountTokens stays pinned to a single attempt, and OAuth 401 credential
	// refresh still runs once.
	MaxRetries *int

	// ChatHeaders are applied to chat provider HTTP requests only.
	ChatHeaders map[string]string

	// ModelsHeaders and ModelsHTTPClient apply only to ListModels requests.
	// When ModelsHTTPClient is nil, ListModels falls back to HTTPClient and
	// then the default context-aware client.
	ModelsHeaders    map[string]string
	ModelsHTTPClient *http.Client

	// Evaluate defaults are independent of the Chat provider and model defaults.
	EvaluateProvider         string
	EvaluateModel            string
	EvaluateEmulationMode    evaluate.EmulationMode
	EvaluateEmulationOptions *evaluate.EmulationOptions
	// EvaluateHTTPClient affects native Evaluate requests only, taking
	// precedence over HTTPClient when non-nil.
	EvaluateHTTPClient *http.Client
	TypeSafeAPIKey     string
	TypeSafeAPIBase    string

	// Pricing overrides the default cost estimation rules. When nil, uniai uses
	// the embedded default pricing catalog. Use an empty catalog to disable
	// Usage.Cost derivation.
	Pricing *PricingCatalog

	// OpenAI / OpenAI-compatible
	OpenAIAPIKey  string
	OpenAIAPIBase string
	OpenAIModel   string

	// Subscription credential sources are implemented and owned by the caller.
	// SubscriptionHTTPClient is optional and only affects subscription-backed
	// inference requests, taking precedence over HTTPClient when non-nil;
	// their upstream base URLs remain fixed.
	CodexSubscription      subscription.CredentialSource
	XAISubscription        subscription.CredentialSource
	ClaudeSubscription     subscription.CredentialSource
	SubscriptionHTTPClient *http.Client

	// ClaudeCode controls the HTTP compatibility profile for claude_oauth only.
	ClaudeCode claudecode.Profile

	// Azure OpenAI
	AzureOpenAIAPIKey     string
	AzureOpenAIEndpoint   string
	AzureOpenAIModel      string
	AzureOpenAIAPIVersion string

	// Anthropic
	AnthropicAPIKey  string
	AnthropicAPIBase string
	AnthropicModel   string

	// MiniMax: one MiniMaxAPIBase serves Chat (Anthropic-compatible Messages API),
	// ListModels, speech synthesis (Speech with "minimax"), and transcription
	// (Audio / AudioTask with "minimax"). Official hosts (checked 2026-12-15):
	// https://api.minimax.io (international, default), https://api.minimax.cn,
	// and https://api.minimaxi.com (China). On the official hosts, any common
	// spelling (bare host, /anthropic, /anthropic/v1, or /v1, any case) is
	// normalized per service: Chat and ListModels route to
	// /anthropic/v1/{messages,models}, while TTS and ASR route to
	// /v1/{t2a_v2,speech_to_text}. On custom proxies, a bare host routes Chat
	// and ListModels to /anthropic/v1/{messages,models} and TTS/ASR to
	// /v1/{t2a_v2,speech_to_text}; custom proxy paths are never rewritten for
	// TTS/ASR. When MiniMaxAPIBase is empty, Chat and ListModels use
	// DefaultMiniMaxAPIBase and TTS/ASR use DefaultMiniMaxSpeechAPIBase.
	MiniMaxAPIKey  string
	MiniMaxAPIBase string
	MiniMaxModel   string

	// AWS Bedrock
	AwsKey             string
	AwsSecret          string
	AwsSessionToken    string
	AwsRegion          string
	AwsBedrockModelArn string

	// Cloudflare Workers AI
	CloudflareAccountID string
	CloudflareAPIToken  string
	CloudflareAPIBase   string

	// Doubao Speech (豆包语音): text-to-speech (Speech with the
	// "doubao_speech" provider) and file recognition (Audio and AudioTask).
	// A separate Volcengine service from Ark, with its own API key, sent as
	// X-Api-Key; not OpenAI-compatible. The two services have different
	// hosts, so an empty DoubaoSpeechAPIBase means each uses its own
	// default (DefaultDoubaoSpeechAPIBase for speech,
	// DefaultDoubaoSpeechRecognitionAPIBase for recognition). A base that
	// is set is used for both.
	DoubaoSpeechAPIKey  string
	DoubaoSpeechAPIBase string

	// Embeddings / Images / Rerank / Classify
	OpenAIEmbeddingModel      string
	AzureOpenAIEmbeddingModel string
	AwsBedrockEmbeddingModel  string

	JinaAPIKey    string
	JinaAPIBase   string
	GeminiAPIKey  string
	GeminiAPIBase string
	GeminiModel   string
}

const (
	DefaultOpenAIAPIBase     = "https://api.openai.com/v1"
	DefaultAnthropicAPIBase  = anthropic.DefaultAPIBase
	DefaultMiniMaxAPIBase    = "https://api.minimax.io/anthropic"
	DefaultJinaAPIBase       = "https://api.jina.ai"
	DefaultGeminiAPIBase     = "https://generativelanguage.googleapis.com"
	DefaultCloudflareAPIBase = "https://api.cloudflare.com/client/v4"
	// DefaultDoubaoSpeechAPIBase is the Doubao Speech TTS 3.0 host.
	DefaultDoubaoSpeechAPIBase = "https://voice.cn-beijing.volces.com"
	// DefaultDoubaoSpeechRecognitionAPIBase is the Doubao Speech file
	// recognition host.
	DefaultDoubaoSpeechRecognitionAPIBase = doubao.DefaultAPIBase
	// DefaultMiniMaxSpeechAPIBase is the MiniMax speech (TTS) and ASR host.
	DefaultMiniMaxSpeechAPIBase = minimax.DefaultAPIBase
)

func (cfg Config) withDefaults() Config {
	if cfg.MaxRetries != nil {
		v := *cfg.MaxRetries
		cfg.MaxRetries = &v
	}
	cfg.ChatHeaders = httputil.CloneHeaders(cfg.ChatHeaders)
	cfg.ModelsHeaders = httputil.CloneHeaders(cfg.ModelsHeaders)
	cfg.EvaluateEmulationOptions = cloneEvaluateEmulationOptions(cfg.EvaluateEmulationOptions)
	if cfg.Pricing == nil {
		cfg.Pricing = DefaultPricingCatalog()
	} else {
		cfg.Pricing = cfg.Pricing.Clone()
	}
	if cfg.OpenAIAPIBase == "" {
		cfg.OpenAIAPIBase = DefaultOpenAIAPIBase
	}
	if cfg.AnthropicAPIBase == "" {
		cfg.AnthropicAPIBase = DefaultAnthropicAPIBase
	}
	if cfg.JinaAPIBase == "" {
		cfg.JinaAPIBase = DefaultJinaAPIBase
	}
	if cfg.GeminiAPIBase == "" {
		cfg.GeminiAPIBase = DefaultGeminiAPIBase
	}
	if cfg.CloudflareAPIBase == "" {
		cfg.CloudflareAPIBase = DefaultCloudflareAPIBase
	}
	return cfg
}
