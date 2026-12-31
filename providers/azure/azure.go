package azure

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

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
	client     oaicompat.Client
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
	targetURL, err := buildAzureRouting(cfg.Endpoint, cfg.Deployment, apiVersion)
	if err != nil {
		return nil, err
	}

	headers := make(http.Header)
	headers.Set("Api-Key", cfg.APIKey)
	httputil.ApplyHeaders(headers, httputil.CloneHeaders(cfg.Headers))

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = oaicompat.DefaultHTTPClient()
	}

	return &Provider{
		client: oaicompat.Client{
			EndpointURL: targetURL,
			Headers:     headers,
			HTTPClient:  httpClient,
			MaxRetries:  oaicompat.ResolveRetries(cfg.MaxRetries),
		},
		deployment: cfg.Deployment,
		debug:      cfg.Debug,
	}, nil
}

func buildAzureRouting(rawEndpoint, deployment, apiVersion string) (*url.URL, error) {
	parsed, err := url.Parse(rawEndpoint)
	if err != nil {
		return nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("azure openai endpoint: URL credentials are not allowed")
	}
	if parsed.Scheme == "" || parsed.Host == "" || parsed.Opaque != "" {
		return nil, fmt.Errorf("azure openai endpoint %q: scheme and host are required", rawEndpoint)
	}

	endpointQuery := parsed.Query()
	escapedPrefix := strings.TrimRight(parsed.EscapedPath(), "/")
	basePath, baseRawPath, err := parseEscapedPath(escapedPrefix + "/")
	if err != nil {
		return nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	normalizedBase := &url.URL{
		Scheme:  parsed.Scheme,
		Host:    parsed.Host,
		Path:    basePath,
		RawPath: baseRawPath,
	}

	resolvedChat, err := normalizedBase.Parse("chat/completions")
	if err != nil {
		return nil, fmt.Errorf("azure openai endpoint %q: %w", rawEndpoint, err)
	}
	expectedChatPath := resolvedChat.EscapedPath()
	normalizedPrefix := strings.TrimSuffix(expectedChatPath, "/chat/completions")
	targetEscapedPath := normalizedPrefix + "/openai/deployments/" + escapePathSegment(deployment) + "/chat/completions"
	targetPath, targetRawPath, err := parseEscapedPath(targetEscapedPath)
	if err != nil {
		return nil, fmt.Errorf("azure openai deployment %q: %w", deployment, err)
	}

	q := make(url.Values, len(endpointQuery)+1)
	for key, values := range endpointQuery {
		q[key] = append([]string(nil), values...)
	}
	// An explicit non-empty api-version on the endpoint query wins over the
	// configured version; otherwise set apiVersion. Normalize to a single value
	// so duplicate api-version parameters are never sent.
	if existing := q.Get("api-version"); existing != "" {
		q.Set("api-version", existing)
	} else {
		q.Set("api-version", apiVersion)
	}

	return &url.URL{
		Scheme:   parsed.Scheme,
		Host:     parsed.Host,
		Path:     targetPath,
		RawPath:  targetRawPath,
		RawQuery: q.Encode(),
	}, nil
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

	params := oaicompat.ChatParams{
		Model:    p.deployment,
		Messages: messages,
	}

	if req.Options.Temperature != nil {
		params.Temperature = oaicompat.Float64(*req.Options.Temperature)
	}
	if req.Options.TopP != nil {
		params.TopP = oaicompat.Float64(*req.Options.TopP)
	}
	if req.Options.MaxTokens != nil {
		params.MaxTokens = oaicompat.Int64(int64(*req.Options.MaxTokens))
	}
	if len(req.Options.Stop) > 0 {
		params.Stop = append([]string{}, req.Options.Stop...)
	}
	if req.Options.PresencePenalty != nil {
		params.PresencePenalty = oaicompat.Float64(*req.Options.PresencePenalty)
	}
	if req.Options.FrequencyPenalty != nil {
		params.FrequencyPenalty = oaicompat.Float64(*req.Options.FrequencyPenalty)
	}
	if req.Options.User != nil {
		params.User = oaicompat.String(*req.Options.User)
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
			return nil, oaicompat.WrapHTTPError("azure", err)
		}
		return result, nil
	}

	result, raw, err := p.client.ChatCompletion(ctx, params)
	if err != nil {
		diag.LogError(p.debug, debugFn, "azure.chat.response", err)
		return nil, oaicompat.WrapHTTPError("azure", err)
	}
	if raw != "" {
		diag.LogText(p.debug, debugFn, "azure.chat.response", raw)
	} else {
		diag.LogJSON(p.debug, debugFn, "azure.chat.response", result.Raw)
	}
	if req.Options.ReasoningDetails {
		oaicompat.ApplyReasoningDetails(result)
	}
	return result, nil
}

func applyAzureOptions(params *oaicompat.ChatParams, azureOpts, openaiOpts jsonmap.JSONMap) error {
	opts := azureOpts
	if len(opts) == 0 && len(openaiOpts) > 0 {
		opts = openaiOpts
	}
	return oaicompat.ApplyOptions(params, opts)
}

func toResult(resp *oaicompat.ChatCompletion) *chat.Result {
	return oaicompat.ChatCompletionToResult(resp)
}
