package azure

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/diag"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/internal/oaicompat"
	"github.com/quailyquaily/uniai/jsonmap"
)

type Config struct {
	APIKey     string
	Endpoint   string
	Deployment string
	APIVersion string
	Headers    map[string]string
	HTTPClient *http.Client
	MaxRetries *int
	Debug      bool
}

type Provider struct {
	client     openai.Client
	deployment string
	debug      bool
}

const azureAPIVersion = "2024-08-01-preview"

func New(cfg Config) (*Provider, error) {
	if cfg.APIKey == "" || cfg.Endpoint == "" {
		return nil, fmt.Errorf("azure openai api key and endpoint are required")
	}
	if cfg.Deployment == "" {
		return nil, fmt.Errorf("azure openai deployment is required")
	}
	apiVersion := cfg.APIVersion
	if apiVersion == "" {
		apiVersion = azureAPIVersion
	}
	baseURL, routingMiddleware, err := buildAzureRouting(cfg.Endpoint, cfg.Deployment, apiVersion)
	if err != nil {
		return nil, err
	}
	opts := []option.RequestOption{
		option.WithBaseURL(baseURL),
		option.WithHeaderDel("Authorization"),
		option.WithHeader("Api-Key", cfg.APIKey),
		option.WithMiddleware(routingMiddleware),
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	}
	if cfg.MaxRetries != nil {
		opts = append(opts, option.WithMaxRetries(max(*cfg.MaxRetries, 0)))
	}
	for key, value := range httputil.CloneHeaders(cfg.Headers) {
		opts = append(opts, option.WithHeader(key, value))
	}
	client := openai.NewClient(opts...)
	return &Provider{
		client:     client,
		deployment: cfg.Deployment,
		debug:      cfg.Debug,
	}, nil
}

func buildAzureRouting(rawEndpoint, deployment, apiVersion string) (string, option.Middleware, error) {
	parsed, err := url.Parse(rawEndpoint)
	if err != nil {
		return "", nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	if parsed.User != nil {
		return "", nil, fmt.Errorf("azure openai endpoint: URL credentials are not allowed")
	}
	if parsed.Scheme == "" || parsed.Host == "" || parsed.Opaque != "" {
		return "", nil, fmt.Errorf("azure openai endpoint %q: scheme and host are required", rawEndpoint)
	}

	endpointQuery := parsed.Query()
	escapedPrefix := strings.TrimRight(parsed.EscapedPath(), "/")
	basePath, baseRawPath, err := parseEscapedPath(escapedPrefix + "/")
	if err != nil {
		return "", nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	normalizedBase := &url.URL{
		Scheme:  parsed.Scheme,
		Host:    parsed.Host,
		Path:    basePath,
		RawPath: baseRawPath,
	}

	resolvedChat, err := normalizedBase.Parse("chat/completions")
	if err != nil {
		return "", nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	expectedChatPath := resolvedChat.EscapedPath()
	normalizedPrefix := strings.TrimSuffix(expectedChatPath, "/chat/completions")
	targetEscapedPath := normalizedPrefix + "/openai/deployments/" + escapePathSegment(deployment) + "/chat/completions"
	targetPath, targetRawPath, err := parseEscapedPath(targetEscapedPath)
	if err != nil {
		return "", nil, fmt.Errorf("azure openai deployment %q: %w", deployment, err)
	}

	middleware := func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		if req.URL == nil {
			return nil, fmt.Errorf("azure openai request URL is nil")
		}
		if gotPath := req.URL.EscapedPath(); gotPath != expectedChatPath {
			return nil, fmt.Errorf("azure openai unexpected request path %q (want %q)", gotPath, expectedChatPath)
		}

		clonedURL := *req.URL
		clonedURL.Path = targetPath
		clonedURL.RawPath = targetRawPath

		q := clonedURL.Query()
		for key, values := range endpointQuery {
			if _, exists := q[key]; !exists {
				q[key] = append([]string(nil), values...)
			}
		}
		// An explicit non-empty api-version on the endpoint (or request) query
		// wins over the configured version; otherwise set apiVersion. Normalize
		// to a single value so duplicate api-version parameters are never sent.
		if existing := q.Get("api-version"); existing != "" {
			q.Set("api-version", existing)
		} else {
			q.Set("api-version", apiVersion)
		}
		clonedURL.RawQuery = q.Encode()
		req.URL = &clonedURL

		return next(req)
	}

	return normalizedBase.String(), middleware, nil
}

func escapePathSegment(segment string) string {
	switch segment {
	case ".":
		return "%2E"
	case "..":
		return "%2E%2E"
	default:
		return url.PathEscape(segment)
	}
}

func parseEscapedPath(escapedPath string) (string, string, error) {
	parsed, err := url.Parse("https://example.invalid" + escapedPath)
	if err != nil {
		return "", "", err
	}
	return parsed.Path, parsed.RawPath, nil
}

func (p *Provider) Chat(ctx context.Context, req *chat.Request) (*chat.Result, error) {
	debugFn := req.Options.DebugFn
	if err := chat.ValidateNoScopedCacheControl(req, "azure"); err != nil {
		return nil, err
	}
	messages, err := oaicompat.ToMessages(req.Messages, p.deployment)
	if err != nil {
		return nil, fmt.Errorf("azure provider model %q: %w", p.deployment, err)
	}

	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel(p.deployment),
		Messages: messages,
	}

	if req.Options.Temperature != nil {
		params.Temperature = openai.Float(*req.Options.Temperature)
	}
	if req.Options.TopP != nil {
		params.TopP = openai.Float(*req.Options.TopP)
	}
	if req.Options.MaxTokens != nil {
		params.MaxTokens = openai.Int(int64(*req.Options.MaxTokens))
	}
	if len(req.Options.Stop) > 0 {
		params.Stop = openai.ChatCompletionNewParamsStopUnion{OfStringArray: append([]string{}, req.Options.Stop...)}
	}
	if req.Options.PresencePenalty != nil {
		params.PresencePenalty = openai.Float(*req.Options.PresencePenalty)
	}
	if req.Options.FrequencyPenalty != nil {
		params.FrequencyPenalty = openai.Float(*req.Options.FrequencyPenalty)
	}
	if req.Options.User != nil {
		params.User = openai.String(*req.Options.User)
	}

	if len(req.Tools) > 0 {
		tools, err := oaicompat.ToToolParams(req.Tools)
		if err != nil {
			return nil, err
		}
		if len(tools) > 0 {
			params.Tools = tools
		}
	}

	if req.ToolChoice != nil {
		params.ToolChoice = oaicompat.ToToolChoice(req.ToolChoice)
	}

	if err := applyAzureOptions(&params, req.Options.Azure, req.Options.OpenAI); err != nil {
		return nil, err
	}
	diag.LogJSON(p.debug, debugFn, "azure.chat.request", params)

	if req.Options.OnStream != nil {
		result, err := oaicompat.ChatStream(ctx, &p.client, params, req.Options.ReasoningDetails, req.Options.OnStream)
		if err != nil {
			diag.LogError(p.debug, debugFn, "azure.chat.response", err)
			return nil, err
		}
		return result, nil
	}

	resp, err := p.client.Chat.Completions.New(ctx, params)
	if err != nil {
		diag.LogError(p.debug, debugFn, "azure.chat.response", err)
		return nil, err
	}
	if raw := resp.RawJSON(); raw != "" {
		diag.LogText(p.debug, debugFn, "azure.chat.response", raw)
	} else {
		diag.LogJSON(p.debug, debugFn, "azure.chat.response", resp)
	}
	result := toResult(resp)
	if req.Options.ReasoningDetails {
		oaicompat.ApplyReasoningDetails(result)
	}
	return result, nil
}

func applyAzureOptions(params *openai.ChatCompletionNewParams, azureOpts, openaiOpts jsonmap.JSONMap) error {
	opts := azureOpts
	if len(opts) == 0 && len(openaiOpts) > 0 {
		opts = openaiOpts
	}
	return oaicompat.ApplyOptions(params, opts)
}

func toResult(resp *openai.ChatCompletion) *chat.Result {
	return oaicompat.ChatCompletionToResult(resp)
}
