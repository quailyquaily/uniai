// Package geminidecisions implements Google's native Gemini Decisions API for
// Evaluate.
//
// Wire contract checked on 2026-12-21 against:
//   - https://aistudio.google.com/docs/decisions-api
//   - https://aistudio.google.com/api-reference/decisions
//   - https://aistudio.google.com/docs/models/gemini-decision-2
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
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/internal/diag"
	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	// DefaultBaseURL is the Gemini Developer API origin. The adapter appends
	// /v1beta/decisions.
	DefaultBaseURL = "https://generativelanguage.googleapis.com"
	// ModelGeminiDecision1 and ModelGeminiDecision2 are the model IDs Google
	// lists for the Decisions API.
	ModelGeminiDecision1 = "gemini-decision-1"
	ModelGeminiDecision2 = "gemini-decision-2"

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
func IsDecisionsModel(model string) bool {
	return model == ModelGeminiDecision1 || model == ModelGeminiDecision2
}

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
	// Compare the name the transport will actually resolve. net/http maps a
	// non-ASCII host through IDNA before dialing, so a host spelled with
	// fullwidth or other compatibility characters reaches the official
	// endpoint and must be held to the same HTTPS requirement.
	host, ok := canonicalHostname(u.Hostname())
	if !ok {
		return nil, fmt.Errorf("%w: gemini base URL must name a valid host", evaluate.ErrInvalidRequest)
	}
	official := host == officialHost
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

// canonicalHostname returns the lower-case ASCII form of a URL hostname
// without a trailing dot, or false when the name is empty or cannot be
// converted. ASCII names are not run through IDNA, matching net/http.
func canonicalHostname(host string) (string, bool) {
	for i := 0; i < len(host); i++ {
		if host[i] >= utf8.RuneSelf {
			ascii, err := idna.Lookup.ToASCII(host)
			if err != nil {
				return "", false
			}
			host = ascii
			break
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host, host != "" && !strings.HasPrefix(host, ".")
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
	// net/http re-sends custom headers, including x-goog-api-key, and replays
	// the body on a 307 or 308, so following a redirect could hand the key and
	// the evaluated state to another destination. The Decisions endpoint does
	// not redirect, so no redirect is followed: the 3xx response is returned
	// as it arrived and reported below. The caller's client is not modified
	// and its CheckRedirect is never consulted, so it cannot alter the
	// destination either.
	redirected := false
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		redirected = true
		return http.ErrUseLastResponse
	}
	resp, err := noRedirect.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("gemini evaluate: %w", p.publicError(err))
	}
	defer resp.Body.Close()
	failed := resp.StatusCode < 200 || resp.StatusCode >= 300
	body, err := httputil.ReadBody(resp.Body)
	if err != nil {
		if failed {
			// Keep the status and Retry-After of a failure whose body is lost.
			return nil, fmt.Errorf("%w: read response body: %w", &evaluate.APIError{Provider: "gemini", StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}, err)
		}
		return nil, fmt.Errorf("gemini evaluate: %w", err)
	}
	if failed {
		diag.LogText(p.cfg.Debug, nil, "gemini.evaluate.error", p.redact(string(body)))
		apiErr := &evaluate.APIError{Provider: "gemini", StatusCode: resp.StatusCode, Body: body, RetryAfter: resp.Header.Get("Retry-After")}
		if redirected {
			// The Location target is left out: it may carry credentials or
			// signed query parameters.
			return nil, fmt.Errorf("gemini Decisions: redirect refused: %w", apiErr)
		}
		if code := blockedErrorCode(resp.StatusCode, body); code != "" {
			// The guide documents an input safety block as HTTP 400 with a
			// string error code. Report it as both a blocked evaluation and
			// the HTTP failure it arrived as, with usage when the body
			// carries a valid usage object.
			return blockedResult(r.Model, body), fmt.Errorf("%w: gemini Decisions: input blocked (%s): %w", evaluate.ErrInvalidResponse, code, apiErr)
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

// publicError replaces the URL of a transport error with the endpoint's
// scheme, host and path, so no URL credentials, query or fragment reach a
// caller's logs or reports. URL errors nested inside it (a transport may
// report its own) are dropped in favor of their cause.
func (p *Provider) publicError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	op, cause := urlErr.Op, urlErr.Err
	for errors.As(cause, &urlErr) {
		cause = urlErr.Err
	}
	public := url.URL{Scheme: p.endpoint.Scheme, Host: p.endpoint.Host, Path: p.endpoint.Path, RawPath: p.endpoint.RawPath}
	return &url.Error{Op: op, URL: public.String(), Err: cause}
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
		return fmt.Errorf("model %q is not a documented Decisions model (%s, %s)", wire.Model, ModelGeminiDecision1, ModelGeminiDecision2)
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

// blockedResult returns the usage and raw body of a blocked HTTP 400 response,
// or nil when the body carries no valid usage object.
func blockedResult(model string, body []byte) *evaluate.Result {
	var wire struct {
		Usage *wireUsage `json:"usage"`
	}
	if json.Unmarshal(body, &wire) != nil {
		return nil
	}
	if inUsage, _ := duplicateKeys(body); inUsage {
		return nil
	}
	out, _ := resultWithUsage(model, body, wire.Usage)
	return out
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
	// encoding/json keeps the last of two values for one field, so a repeated
	// key would let one response carry two different answers or usages.
	usageRepeated, repeated := duplicateKeys(body)
	if usageRepeated {
		return nil, errors.New("usage repeats an object key")
	}
	// The response carries no model field, so the requested ID is reported.
	out, usageErr := resultWithUsage(req.Model, body, wire.Usage)
	if repeated != "" {
		return out, fmt.Errorf("%s repeats an object key", repeated)
	}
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
			if a.Noul == nil || math.IsNaN(*a.Noul) || a.Choice != nil || a.Score != nil || a.Probabilities != nil {
				return out, fmt.Errorf("answers[%q]: invalid noul fields", id)
			}
			minBound, maxBound := 0.0, 1.0
			if req.Model == ModelGeminiDecision1 {
				minBound, maxBound = minNoulV1, maxNoulV1
			}
			if *a.Noul < minBound || *a.Noul > maxBound {
				return out, fmt.Errorf("answers[%q]: noul must be in [%v,%v]", id, minBound, maxBound)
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
			for key, value := range a.Probabilities {
				if value == nil || !validProbability(*value) {
					return out, fmt.Errorf("answers[%q].probabilities[%q] must be in [0,1]", id, key)
				}
				answer.Probabilities[key] = *value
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
	// ValidateResult has established that every answer has the question's
	// kind and exactly its option or level keys.
	for id, answer := range answers {
		if err := checkConsistency(req.Model, answer, *wireAnswers[id].Confidence); err != nil {
			out.Answers = nil
			return out, fmt.Errorf("answers[%q]: %v", id, err)
		}
	}
	data, err := json.Marshal(map[string]any{"answers": metadata})
	if err != nil {
		out.Answers = nil
		return out, err
	}
	out.ProviderMetadata = map[string]json.RawMessage{"gemini": data}
	return out, nil
}

// Google documents Gemini Decision 1 noul probabilities as 0.01 to 0.99 and
// Gemini Decision 2 noul probabilities across the full 0 to 1 range. Its
// examples round every number to two or three decimals (one distribution sums
// to 1.01). The values of one answer are therefore compared as intervals: each
// reported number stands for any value that rounds to it.
const (
	minNoulV1 = 0.01
	maxNoulV1 = 0.99
	// slack absorbs float64 arithmetic only; it is not a rounding allowance.
	slack = 1e-9
)

// roundingInterval returns the values that round to v: half a unit of the
// second decimal for a two-decimal number, and of the third decimal otherwise.
func roundingInterval(v float64) (lo, hi float64) {
	half := 0.0005
	if scaled := v * 100; math.Abs(scaled-math.Round(scaled)) < 1e-7 {
		half = 0.005
	}
	return v - half, v + half
}

func probabilityInterval(v float64) (lo, hi float64) {
	lo, hi = roundingInterval(v)
	return math.Max(lo, 0), math.Min(hi, 1)
}

// checkConsistency verifies that the headline value and the confidence of an
// answer agree with its probabilities. Confidence is max(noul, 1-noul) for
// noul and the selected option's probability for choice. For score, Gemini
// Decision 1 sets confidence to the highest level probability, whereas Gemini
// Decision 2 uses a spread-aware confidence in [0,1].
func checkConsistency(model string, answer evaluate.Answer, confidence float64) error {
	confLo, confHi := probabilityInterval(confidence)
	confident := func(lo, hi float64) error {
		if confHi < lo-slack || confLo > hi+slack {
			return errors.New("confidence does not match the returned probabilities")
		}
		return nil
	}
	if answer.Kind == evaluate.Boolean {
		a, b := probabilityInterval(*answer.ProbabilityTrue)
		fa, fb := math.Max(a, 1-a), math.Max(b, 1-b)
		lo := math.Min(fa, fb)
		if a <= 0.5 && b >= 0.5 {
			lo = 0.5
		}
		return confident(lo, math.Max(fa, fb))
	}
	// The true probabilities lie in per-value intervals and total 1. That is
	// possible only when the lower bounds total at most 1 and the upper
	// bounds at least 1; the bounds are clamped to [0,1], so the test does
	// not loosen into a flat allowance per option.
	type bound struct{ lo, hi float64 }
	bounds := make(map[string]bound, len(answer.Probabilities))
	sumLo, sumHi, topLo, topHi := 0.0, 0.0, 0.0, 0.0
	for key, value := range answer.Probabilities {
		lo, hi := probabilityInterval(value)
		bounds[key] = bound{lo, hi}
		sumLo, sumHi = sumLo+lo, sumHi+hi
		topLo, topHi = math.Max(topLo, lo), math.Max(topHi, hi)
	}
	if sumLo > 1+slack || sumHi < 1-slack {
		return errors.New("probabilities must sum to 1")
	}
	if answer.Kind == evaluate.Choice {
		selected := bounds[answer.Selected]
		if selected.hi < topLo-slack {
			return errors.New("choice is not the most probable option")
		}
		return confident(selected.lo, selected.hi)
	}
	// score is the expected level. Find the least and greatest expectation
	// the intervals allow: start every level at its lower bound, then give
	// the remaining mass to the lowest (or highest) levels first.
	levels := make([]bound, len(bounds))
	for key, b := range bounds {
		index, err := strconv.Atoi(key)
		if err != nil || index < 0 || index >= len(levels) {
			return errors.New("invalid score level")
		}
		levels[index] = b
	}
	expectation := func(order func(i int) int) float64 {
		rest, total := math.Max(1-sumLo, 0), 0.0
		for i := range levels {
			index := order(i)
			add := math.Min(rest, levels[index].hi-levels[index].lo)
			rest -= add
			total += float64(index) * (levels[index].lo + add)
		}
		return total
	}
	least := expectation(func(i int) int { return i })
	greatest := expectation(func(i int) int { return len(levels) - 1 - i })
	if lo, hi := roundingInterval(*answer.ScoreValue); hi < least-slack || lo > greatest+slack {
		return errors.New("score does not match the returned probabilities")
	}
	if model == ModelGeminiDecision1 {
		return confident(topLo, topHi)
	}
	return nil
}

// duplicateKeys walks a valid JSON document and reports objects that repeat a
// key: inUsage for the usage object or the usage key itself, and otherwise the
// name of the first affected part of the response. Keys of objects decoded
// into structs (the response, usage, prompt_feedback and each answer) are
// compared the way encoding/json matches field names, ignoring case; option
// and level keys are compared exactly.
func duplicateKeys(data []byte) (inUsage bool, where string) {
	dec := json.NewDecoder(bytes.NewReader(data))
	fold := func(key string) string { return strings.ToLower(strings.ToUpper(key)) }
	var walk func(path []string) error
	walk = func(path []string) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			folded := len(path) == 0 ||
				(len(path) == 1 && (path[0] == "usage" || path[0] == "prompt_feedback")) ||
				(len(path) == 2 && path[0] == "answers")
			seen := map[string]bool{}
			for dec.More() {
				tok, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := tok.(string)
				if folded {
					key = fold(key)
				}
				if seen[key] {
					top := key
					if len(path) > 0 {
						top = path[0]
					}
					switch {
					case top == "usage":
						inUsage = true
					case where != "":
					case top == "answers" || top == "prompt_feedback":
						where = top
					default:
						where = "response"
					}
				}
				seen[key] = true
				if err := walk(append(path[:len(path):len(path)], key)); err != nil {
					return err
				}
			}
			_, err = dec.Token()
		case json.Delim('['):
			for dec.More() {
				if err := walk(append(path[:len(path):len(path)], "[]")); err != nil {
					return err
				}
			}
			_, err = dec.Token()
		}
		return err
	}
	_ = walk(nil)
	return inUsage, where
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
