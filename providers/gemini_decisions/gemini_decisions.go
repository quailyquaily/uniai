// Package geminidecisions implements Google's native Gemini Decisions API for
// Evaluate.
//
// Wire contract checked on 2026-12-10 against:
//   - https://aistudio.google.com/docs/decisions-api
//   - https://aistudio.google.com/api-reference/decisions
//   - https://aistudio.google.com/docs/models/gemini-decision-1
package geminidecisions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/internal/diag"
	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	// DefaultBaseURL is the Gemini Developer API origin. The adapter appends
	// /v1beta/decisions.
	DefaultBaseURL = "https://generativelanguage.googleapis.com"
	// ModelGeminiDecision1 is the only model ID Google lists for the API.
	ModelGeminiDecision1 = "gemini-decision-1"

	officialHost = "generativelanguage.googleapis.com"

	// Documented limits, enforced locally only on the official host.
	maxQuestions      = 1000
	maxQuestionKeyLen = 64
	minOptions        = 2
	maxOptions        = 255
	maxOptionKeyRunes = 128
	maxOptionKeyBytes = 512
	minLevels         = 2
	maxLevels         = 255
)

// IsDecisionsModel reports whether model is a documented Decisions model ID.
// The match is exact: Google lists no alias, dated ID or `models/` form, and
// nothing is inferred from the name.
func IsDecisionsModel(model string) bool { return model == ModelGeminiDecision1 }

type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	Debug      bool
}

type Provider struct {
	cfg      Config
	endpoint *url.URL
	official bool
}

func New(cfg Config) (*Provider, error) {
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("%w: gemini API key is required", evaluate.ErrInvalidRequest)
	}
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: gemini base URL must be an HTTP(S) URL without credentials, query or fragment", evaluate.ErrInvalidRequest)
	}
	official := strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), officialHost)
	if official && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: gemini base URL on %s must use https", evaluate.ErrInvalidRequest, officialHost)
	}
	// Accept the same base forms as the Gemini Chat adapter, which shares
	// GeminiAPIBase: a bare origin, or one ending in a version or OpenAI
	// compatibility suffix. Only the parsed path is normalized. Trimming the
	// whole base string would let a suffix match eat into the authority
	// ("https://v1" would become host "v1beta"), sending the key and the
	// request body to a host the caller never configured.
	const decisionsPath = "/v1beta/decisions"
	path := strings.TrimRight(u.EscapedPath(), "/")
	for _, suffix := range []string{"/v1beta/openai", "/v1/openai", "/openai", "/v1beta", "/v1"} {
		if trimmed, ok := strings.CutSuffix(path, suffix); ok {
			path = strings.TrimRight(trimmed, "/")
			break
		}
	}
	built := &url.URL{Scheme: u.Scheme, Host: u.Host, RawPath: path + decisionsPath}
	if built.Path, err = url.PathUnescape(built.RawPath); err != nil {
		return nil, fmt.Errorf("%w: gemini base URL path is not valid", evaluate.ErrInvalidRequest)
	}
	// Check the URL that will actually be requested, after serialization,
	// against the configured origin.
	endpoint, err := url.Parse(built.String())
	if err != nil || endpoint.Scheme != u.Scheme || endpoint.Host != u.Host || endpoint.User != nil || endpoint.Opaque != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, fmt.Errorf("%w: gemini base URL origin could not be preserved", evaluate.ErrInvalidRequest)
	}
	cfg.BaseURL = strings.TrimSuffix(endpoint.String(), decisionsPath)
	return &Provider{cfg: cfg, endpoint: endpoint, official: official}, nil
}

func (p *Provider) Evaluate(ctx context.Context, req *evaluate.Request) (*evaluate.Result, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: request is nil", evaluate.ErrInvalidRequest)
	}
	r := *req
	if r.Provider == "" {
		r.Provider = "gemini"
	}
	if err := evaluate.ValidateRequest(&r); err != nil {
		return nil, err
	}
	if r.Provider != "gemini" || (r.EmulationMode != "" && r.EmulationMode != evaluate.EmulationOff) || r.EmulationOptions != nil || r.InferenceProvider != "" {
		return nil, fmt.Errorf("%w: gemini Decisions accepts only native evaluate requests", evaluate.ErrUnsupported)
	}
	wire, err := buildRequest(&r)
	if err != nil {
		return nil, fmt.Errorf("%w: encode gemini Decisions request: %w", evaluate.ErrInvalidRequest, err)
	}
	if p.official {
		if err := checkOfficialLimits(&r, wire); err != nil {
			return nil, fmt.Errorf("%w: gemini Decisions: %w", evaluate.ErrInvalidRequest, err)
		}
	}
	// encoding/json writes map keys in sorted order, so questions and choice
	// options are serialized deterministically.
	data, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("%w: encode gemini Decisions request: %w", evaluate.ErrInvalidRequest, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("x-goog-api-key", p.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	diag.LogText(p.cfg.Debug, nil, "gemini.evaluate.request", p.redact(string(data)))
	client := p.cfg.HTTPClient
	if client == nil {
		client = httputil.ClientForContext(ctx)
	}
	resp, err := sameOriginClient(client, p.endpoint).Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("gemini evaluate: %w", err)
	}
	defer resp.Body.Close()
	body, err := httputil.ReadBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("gemini evaluate: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		diag.LogText(p.cfg.Debug, nil, "gemini.evaluate.error", p.redact(string(body)))
		apiErr := &evaluate.APIError{Provider: "gemini", StatusCode: resp.StatusCode, Body: body, RetryAfter: resp.Header.Get("Retry-After")}
		if code := blockedErrorCode(resp.StatusCode, body); code != "" {
			// The guide documents an input safety block as HTTP 400 with a
			// string error code. Report it as both a blocked evaluation and
			// the HTTP failure it arrived as.
			return nil, fmt.Errorf("%w: gemini Decisions: input blocked (%s): %w", evaluate.ErrInvalidResponse, code, apiErr)
		}
		return nil, apiErr
	}
	diag.LogText(p.cfg.Debug, nil, "gemini.evaluate.response", p.redact(string(body)))
	out, err := decodeResponse(&r, body)
	if err != nil {
		return out, fmt.Errorf("%w: gemini Decisions: %v", evaluate.ErrInvalidResponse, err)
	}
	return out, nil
}

func (p *Provider) redact(text string) string {
	return strings.ReplaceAll(text, p.cfg.APIKey, "[redacted]")
}

// sameOriginClient returns a copy of client that follows only redirects that
// stay on the request's origin. net/http re-sends custom headers, including
// x-goog-api-key, and replays the body on a 307 or 308, so a redirect elsewhere
// would hand the key and the evaluated state to another host. Allowed redirects
// still go through the client's own policy.
func sameOriginClient(client *http.Client, origin *url.URL) *http.Client {
	out := *client
	policy := client.CheckRedirect
	out.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != origin.Scheme || !strings.EqualFold(next.URL.Host, origin.Host) || next.URL.User != nil {
			return errors.New("gemini evaluate redirect must stay on the configured origin")
		}
		if policy != nil {
			return policy(next, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &out
}

type wireCriteria struct {
	TrueDescription  *string `json:"true_description,omitempty"`
	FalseDescription *string `json:"false_description,omitempty"`
}

type wireQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	// Criteria is *wireCriteria (noul), map[string]string (choice) or
	// []string (score).
	Criteria any `json:"criteria,omitempty"`
}

type wireRequest struct {
	Model     string                  `json:"model"`
	Input     string                  `json:"input"`
	Questions map[string]wireQuestion `json:"questions"`
}

// contentText keeps strings unchanged and encodes structured Evaluate content
// as JSON text. State is always sent as text: the API reads a JSON array of
// typed objects in `input` as content blocks (which may name URLs to fetch),
// so structured caller data must never be passed through as blocks.
func contentText(value any) (*string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if string(data) == "null" {
		return nil, nil
	}
	var s string
	if len(data) > 0 && data[0] == '"' {
		err = json.Unmarshal(data, &s)
		return &s, err
	}
	s = string(data)
	return &s, nil
}

func buildRequest(req *evaluate.Request) (*wireRequest, error) {
	input, err := contentText(req.State)
	if err != nil {
		return nil, err
	}
	if input == nil {
		return nil, errors.New("state is required")
	}
	wire := &wireRequest{Model: req.Model, Input: *input, Questions: make(map[string]wireQuestion, len(req.Questions))}
	for id, q := range req.Questions {
		instructions, err := contentText(q.Instructions)
		if err != nil {
			return nil, err
		}
		if instructions == nil {
			return nil, fmt.Errorf("questions[%q].instructions is required", id)
		}
		question := wireQuestion{Instructions: *instructions}
		switch q.Kind {
		case evaluate.Boolean:
			question.Type = "noul"
			criteria := &wireCriteria{}
			if criteria.TrueDescription, err = contentText(q.TrueDescription); err != nil {
				return nil, err
			}
			if criteria.FalseDescription, err = contentText(q.FalseDescription); err != nil {
				return nil, err
			}
			if criteria.TrueDescription != nil || criteria.FalseDescription != nil {
				question.Criteria = criteria
			}
		case evaluate.Choice:
			question.Type = "choice"
			criteria := make(map[string]string, len(q.Options))
			for option, description := range q.Options {
				text, err := contentText(description)
				if err != nil {
					return nil, err
				}
				// The API uses "" for an option without a description.
				if text == nil {
					text = new(string)
				}
				criteria[option] = *text
			}
			question.Criteria = criteria
		case evaluate.Score:
			question.Type = "score"
			criteria := make([]string, 0, len(q.Levels))
			for i, level := range q.Levels {
				text, err := contentText(level)
				if err != nil {
					return nil, err
				}
				if text == nil {
					return nil, fmt.Errorf("questions[%q].levels[%d] is required", id, i)
				}
				criteria = append(criteria, *text)
			}
			question.Criteria = criteria
		}
		wire.Questions[id] = question
	}
	return wire, nil
}

// checkOfficialLimits applies the limits Google documents for the official
// endpoint. The 262,144-token context window and media limits cannot be
// checked locally and are left to the API.
func checkOfficialLimits(req *evaluate.Request, wire *wireRequest) error {
	if !IsDecisionsModel(wire.Model) {
		return fmt.Errorf("model %q is not a documented Decisions model (%s)", wire.Model, ModelGeminiDecision1)
	}
	if wire.Input == "" {
		return errors.New("state must not be empty")
	}
	if len(wire.Questions) > maxQuestions {
		return fmt.Errorf("%d questions exceed the limit of %d", len(wire.Questions), maxQuestions)
	}
	for id, q := range req.Questions {
		if !validQuestionKey(id) {
			return fmt.Errorf("questions[%q]: ID must be 1 to %d characters of [A-Za-z0-9_-]", id, maxQuestionKeyLen)
		}
		switch q.Kind {
		case evaluate.Choice:
			if len(q.Options) < minOptions || len(q.Options) > maxOptions {
				return fmt.Errorf("questions[%q].options must have %d to %d options", id, minOptions, maxOptions)
			}
			for option := range q.Options {
				if !validOptionKey(option) {
					return fmt.Errorf("questions[%q].options[%q]: ID must be 1 to %d characters (up to %d bytes) without leading or trailing spaces, control characters or non-ASCII spaces", id, option, maxOptionKeyRunes, maxOptionKeyBytes)
				}
			}
		case evaluate.Score:
			if len(q.Levels) < minLevels || len(q.Levels) > maxLevels {
				return fmt.Errorf("questions[%q].levels must have %d to %d levels", id, minLevels, maxLevels)
			}
			for i, level := range wire.Questions[id].Criteria.([]string) {
				if level == "" {
					return fmt.Errorf("questions[%q].levels[%d] must not be empty", id, i)
				}
			}
		}
	}
	return nil
}

func validQuestionKey(id string) bool {
	if id == "" || len(id) > maxQuestionKeyLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func validOptionKey(key string) bool {
	if key == "" || len(key) > maxOptionKeyBytes || !utf8.ValidString(key) || utf8.RuneCountInString(key) > maxOptionKeyRunes {
		return false
	}
	if key[0] == ' ' || key[len(key)-1] == ' ' {
		return false
	}
	for _, r := range key {
		if unicode.IsControl(r) || (r != ' ' && unicode.IsSpace(r)) {
			return false
		}
	}
	return true
}

// blockedErrorCode returns the documented safety error code of an HTTP 400
// body, or "" when the failure is not a documented input block.
func blockedErrorCode(status int, body []byte) string {
	if status != http.StatusBadRequest {
		return ""
	}
	var wire struct {
		Error struct {
			Code json.RawMessage `json:"code"`
		} `json:"error"`
	}
	var code string
	if json.Unmarshal(body, &wire) != nil || json.Unmarshal(wire.Error.Code, &code) != nil {
		return ""
	}
	switch code {
	case "safety", "prohibited_content", "blocklist", "image_safety", "content_blocked":
		return code
	}
	return ""
}

type wireAnswer struct {
	Type          string              `json:"type"`
	Noul          *float64            `json:"noul"`
	Choice        *string             `json:"choice"`
	Score         *float64            `json:"score"`
	Probabilities map[string]*float64 `json:"probabilities"`
	Confidence    *float64            `json:"confidence"`
}

type wireUsage struct {
	InputTokens  *int `json:"total_input_tokens"`
	OutputTokens *int `json:"total_output_tokens"`
	TotalTokens  *int `json:"total_tokens"`
}

// decodeResponse returns a result without answers alongside any error raised
// after usage was read, so callers can still record what the request consumed.
func decodeResponse(req *evaluate.Request, body []byte) (*evaluate.Result, error) {
	var wire struct {
		Answers        json.RawMessage `json:"answers"`
		Usage          *wireUsage      `json:"usage"`
		PromptFeedback *struct {
			BlockReason string `json:"block_reason"`
		} `json:"prompt_feedback"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, err
	}
	// The response carries no model field, so the requested ID is reported.
	out, usageErr := resultWithUsage(req.Model, body, wire.Usage)
	if wire.PromptFeedback != nil && wire.PromptFeedback.BlockReason != "" {
		reason := "unrecognized reason"
		switch wire.PromptFeedback.BlockReason {
		case "safety", "other", "blocklist", "prohibited_content", "image_safety":
			reason = wire.PromptFeedback.BlockReason
		}
		return out, fmt.Errorf("input blocked (%s)", reason)
	}
	if usageErr != nil {
		return nil, usageErr
	}
	wireAnswers, err := decodeAnswers(wire.Answers)
	if err != nil {
		return out, err
	}
	answers := make(map[string]evaluate.Answer, len(wireAnswers))
	metadata := make(map[string]any, len(wireAnswers))
	for id, a := range wireAnswers {
		q, ok := req.Questions[id]
		if !ok {
			return out, fmt.Errorf("answers[%q]: unknown question", id)
		}
		if a.Confidence == nil || !validProbability(*a.Confidence) {
			return out, fmt.Errorf("answers[%q]: confidence in [0,1] is required", id)
		}
		var answer evaluate.Answer
		switch a.Type {
		case "noul":
			answer.Kind = evaluate.Boolean
			if a.Noul == nil || !validProbability(*a.Noul) || a.Choice != nil || a.Score != nil || a.Probabilities != nil {
				return out, fmt.Errorf("answers[%q]: invalid noul fields", id)
			}
			answer.ProbabilityTrue = a.Noul
		case "choice":
			answer.Kind = evaluate.Choice
			if a.Choice == nil || *a.Choice == "" || a.Noul != nil || a.Score != nil {
				return out, fmt.Errorf("answers[%q]: invalid choice fields", id)
			}
			answer.Selected = *a.Choice
		case "score":
			answer.Kind = evaluate.Score
			if a.Score == nil || a.Noul != nil || a.Choice != nil {
				return out, fmt.Errorf("answers[%q]: invalid score fields", id)
			}
			answer.ScoreValue = a.Score
		default:
			return out, fmt.Errorf("answers[%q]: invalid type", id)
		}
		if answer.Kind != q.Kind {
			return out, fmt.Errorf("answers[%q]: type does not match the question", id)
		}
		if answer.Kind != evaluate.Boolean {
			if a.Probabilities == nil {
				return out, fmt.Errorf("answers[%q]: probabilities are required", id)
			}
			answer.Probabilities = make(map[string]float64, len(a.Probabilities))
			sum := 0.0
			for key, value := range a.Probabilities {
				if value == nil || !validProbability(*value) {
					return out, fmt.Errorf("answers[%q].probabilities[%q] must be in [0,1]", id, key)
				}
				answer.Probabilities[key] = *value
				sum += *value
			}
			// Google's examples round each probability to two or three
			// decimals (one sums to 1.01), so allow half a unit of
			// two-decimal rounding per entry.
			if math.Abs(sum-1) > float64(len(a.Probabilities))*0.005+1e-9 {
				return out, fmt.Errorf("answers[%q]: probabilities must sum to 1", id)
			}
		}
		answers[id] = answer
		metadata[id] = map[string]any{"confidence": *a.Confidence}
	}
	out.Answers = answers
	if err := evaluate.ValidateResult(req, out); err != nil {
		out.Answers = nil
		return out, err
	}
	data, err := json.Marshal(map[string]any{"answers": metadata})
	if err != nil {
		out.Answers = nil
		return out, err
	}
	out.ProviderMetadata = map[string]json.RawMessage{"gemini": data}
	return out, nil
}

func resultWithUsage(model string, body []byte, usage *wireUsage) (*evaluate.Result, error) {
	if usage == nil {
		return nil, errors.New("usage is required")
	}
	for name, count := range map[string]*int{"total_input_tokens": usage.InputTokens, "total_output_tokens": usage.OutputTokens, "total_tokens": usage.TotalTokens} {
		if count != nil && *count < 0 {
			return nil, fmt.Errorf("usage.%s must be nonnegative", name)
		}
	}
	u := &evaluate.Usage{InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, TotalTokens: usage.TotalTokens}
	if u.TotalTokens == nil && u.InputTokens != nil && u.OutputTokens != nil && *u.InputTokens <= math.MaxInt-*u.OutputTokens {
		total := *u.InputTokens + *u.OutputTokens
		u.TotalTokens = &total
	}
	return &evaluate.Result{Provider: "gemini", Model: model, Raw: append(json.RawMessage(nil), body...), Usage: u}, nil
}

// decodeAnswers reads the answers object key by key, because decoding into a
// map would silently keep the last of two answers for the same question.
func decodeAnswers(raw json.RawMessage) (map[string]wireAnswer, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("answers must be an object")
	}
	answers := map[string]wireAnswer{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		id, _ := tok.(string)
		if _, ok := answers[id]; ok {
			return nil, fmt.Errorf("answers[%q]: duplicate answer", id)
		}
		var answer *wireAnswer
		if err := dec.Decode(&answer); err != nil {
			return nil, fmt.Errorf("answers[%q]: %v", id, err)
		}
		if answer == nil {
			return nil, fmt.Errorf("answers[%q]: answer is null", id)
		}
		answers[id] = *answer
	}
	return answers, nil
}

func validProbability(p float64) bool { return !math.IsNaN(p) && p >= 0 && p <= 1 }
