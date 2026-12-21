package geminidecisions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/evaluate"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const validResponse = `{"answers":{` +
	`"refund":{"type":"noul","noul":0.03,"confidence":0.97},` +
	`"team":{"type":"choice","choice":"billing","probabilities":{"billing":0.99,"other team":0.01},"confidence":0.99},` +
	`"urgency":{"type":"score","score":1.12,"legend":{"0":"low","1":"mid","2":"high"},"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":0.83}},` +
	`"usage":{"total_input_tokens":324,"input_tokens_by_modality":[{"modality":"text","tokens":324}],"total_output_tokens":0,"total_tokens":324}}`

func request() *evaluate.Request {
	return &evaluate.Request{Provider: "gemini", Model: ModelGeminiDecision1, State: map[string]any{"message": "refund <now>"}, Questions: map[string]evaluate.Question{
		"urgency": {Kind: evaluate.Score, Instructions: "Urgency?", Levels: []any{"low", map[string]any{"impact": "mid"}, "high"}},
		"team":    {Kind: evaluate.Choice, Instructions: map[string]any{"task": "Team?"}, Options: map[string]any{"other team": nil, "billing": "Payments"}},
		"refund":  {Kind: evaluate.Boolean, Instructions: "Refund?", TrueDescription: map[string]any{"meaning": "yes"}, FalseDescription: "no"},
	}}
}

// respond returns a provider whose transport answers every call with status
// and body.
func respond(t *testing.T, status int, body string) *Provider {
	t.Helper()
	p, err := New(Config{APIKey: "test-key", BaseURL: "https://service.example", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"7"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEvaluateMapping(t *testing.T) {
	const wantBody = `{"model":"gemini-decision-1","input":"{\"message\":\"refund \\u003cnow\\u003e\"}","questions":{` +
		`"refund":{"type":"noul","instructions":"Refund?","criteria":{"true_description":"{\"meaning\":\"yes\"}","false_description":"no"}},` +
		`"team":{"type":"choice","instructions":"{\"task\":\"Team?\"}","criteria":{"billing":"Payments","other team":""}},` +
		`"urgency":{"type":"score","instructions":"Urgency?","criteria":["low","{\"impact\":\"mid\"}","high"]}}}`
	calls := 0
	p, err := New(Config{APIKey: " test-key ", BaseURL: "https://service.example/proxy/v1beta/", HTTPClient: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://service.example/proxy/v1beta/decisions" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("unexpected headers: %v", r.Header)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != wantBody {
			t.Fatalf("body:\n got %s\nwant %s", data, wantBody)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(validResponse))}, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	req := request()
	before, _ := json.Marshal(req)
	out, err := p.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(req); string(before) != string(after) {
		t.Fatal("request mutated")
	}
	if calls != 1 || out.Provider != "gemini" || out.Model != ModelGeminiDecision1 || out.Emulated || string(out.Raw) != validResponse {
		t.Fatalf("out=%+v calls=%d", out, calls)
	}
	refund, team, urgency := out.Answers["refund"], out.Answers["team"], out.Answers["urgency"]
	if refund.Kind != evaluate.Boolean || *refund.ProbabilityTrue != 0.03 || refund.BooleanValue != nil || refund.Probabilities != nil {
		t.Fatalf("refund=%+v", refund)
	}
	if team.Kind != evaluate.Choice || team.Selected != "billing" || team.Probabilities["billing"] != 0.99 || team.Probabilities["other team"] != 0.01 {
		t.Fatalf("team=%+v", team)
	}
	if urgency.Kind != evaluate.Score || *urgency.ScoreValue != 1.12 || len(urgency.Probabilities) != 3 || urgency.Probabilities["1"] != 0.83 {
		t.Fatalf("urgency=%+v", urgency)
	}
	if u := out.Usage; *u.InputTokens != 324 || *u.OutputTokens != 0 || *u.TotalTokens != 324 || u.Cost != nil {
		t.Fatalf("usage=%+v", u)
	}
	if got := string(out.ProviderMetadata["gemini"]); got != `{"answers":{"refund":{"confidence":0.97},"team":{"confidence":0.99},"urgency":{"confidence":0.83}}}` {
		t.Fatal(got)
	}
}

func TestEvaluateOmitsEmptyNoulCriteriaAndKeepsStringState(t *testing.T) {
	p, err := New(Config{APIKey: "k", BaseURL: "https://service.example", HTTPClient: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		data, _ := io.ReadAll(r.Body)
		// A state that looks like Decisions content blocks is still sent as text.
		if want := `{"model":"other-model","input":"[{\"type\":\"image\",\"uri\":\"https://x.example/a.png\"}]","questions":{"q":{"type":"noul","instructions":"Q?"}}}`; string(data) != want {
			t.Fatalf("body %s", data)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"answers":{"q":{"type":"noul","noul":0.5,"confidence":0.5}},"usage":{"total_input_tokens":3,"total_output_tokens":0}}`))}, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	// A compatible host accepts any model ID and is not held to Google's limits.
	out, err := p.Evaluate(context.Background(), &evaluate.Request{Model: "other-model", State: []any{map[string]any{"type": "image", "uri": "https://x.example/a.png"}}, Questions: map[string]evaluate.Question{"q": {Kind: evaluate.Boolean, Instructions: "Q?"}}})
	if err != nil || out.Model != "other-model" || *out.Usage.TotalTokens != 3 {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestNewValidation(t *testing.T) {
	for _, cfg := range []Config{
		{}, {APIKey: " "},
		{APIKey: "k", BaseURL: "ftp://example.com"},
		{APIKey: "k", BaseURL: "https://user@example.com"},
		{APIKey: "k", BaseURL: "https://example.com?key=1"},
		{APIKey: "k", BaseURL: "https://example.com#x"},
		{APIKey: "k", BaseURL: "example.com"},
		{APIKey: "k", BaseURL: "http://generativelanguage.googleapis.com"},
		// The official host is recognized in every spelling the transport
		// resolves to it, and may not be reached over plain HTTP.
		{APIKey: "k", BaseURL: "http://GenerativeLanguage.GoogleAPIs.com.:8080/v1beta"},
		{APIKey: "k", BaseURL: "http://ｇenerativelanguage.googleapis.com"},
		{APIKey: "k", BaseURL: "http://generativelanguage.googleapis。com"},
		// No hostname.
		{APIKey: "k", BaseURL: "https://:443"},
		{APIKey: "k", BaseURL: "https://:443/v1beta"},
		{APIKey: "k", BaseURL: "https://."},
		{APIKey: "k", BaseURL: "https://.example.com"},
	} {
		if _, err := New(cfg); !errors.Is(err, evaluate.ErrInvalidRequest) {
			t.Fatalf("%+v: %v", cfg, err)
		}
	}
	for base, want := range map[string]string{
		"": "https://generativelanguage.googleapis.com/v1beta/decisions",
		"https://generativelanguage.googleapis.com/":              "https://generativelanguage.googleapis.com/v1beta/decisions",
		"https://generativelanguage.googleapis.com/v1beta/openai": "https://generativelanguage.googleapis.com/v1beta/decisions",
		"http://127.0.0.1:8080/v1":                                "http://127.0.0.1:8080/v1beta/decisions",
		"https://gateway.example/gemini":                          "https://gateway.example/gemini/v1beta/decisions",
		"https://ｇenerativelanguage.googleapis.com":               "https://%EF%BD%87enerativelanguage.googleapis.com/v1beta/decisions",
		"https://GENERATIVELANGUAGE.googleapis.com.":              "https://GENERATIVELANGUAGE.googleapis.com./v1beta/decisions",
		"https://bücher.example/v1":                               "https://b%C3%BCcher.example/v1beta/decisions",
	} {
		p, err := New(Config{APIKey: "k", BaseURL: base})
		if err != nil || p.endpoint.String() != want {
			t.Fatalf("%q: endpoint=%v err=%v", base, p, err)
		}
		if p.official != strings.Contains(strings.ToLower(want), "enerativelanguage.googleapis.com") {
			t.Fatalf("%q: official=%v", base, p.official)
		}
	}
	if !IsDecisionsModel("gemini-decision-1") || !IsDecisionsModel("gemini-decision-2") {
		t.Fatal("documented model rejected")
	}
	for _, model := range []string{"", "models/gemini-decision-1", "models/gemini-decision-2", "gemini-decision-1-latest", "gemini-decision-2-latest", "gemini-decision-3", "Gemini-Decision-1", "Gemini-Decision-2", " gemini-decision-1", "gemini-4-flash", "gemini-helium"} {
		if IsDecisionsModel(model) {
			t.Fatalf("%q accepted", model)
		}
	}
}

// The base URL's path is normalized without ever changing its scheme or
// authority, including when the host itself looks like a trimmed suffix.
func TestNewPreservesConfiguredOrigin(t *testing.T) {
	for base, want := range map[string]string{
		"https://v1":                           "https://v1/v1beta/decisions",
		"https://v1/":                          "https://v1/v1beta/decisions",
		"https://v1beta":                       "https://v1beta/v1beta/decisions",
		"https://openai":                       "https://openai/v1beta/decisions",
		"http://openai:8080":                   "http://openai:8080/v1beta/decisions",
		"https://v1/v1":                        "https://v1/v1beta/decisions",
		"https://v1beta/openai":                "https://v1beta/v1beta/decisions",
		"https://openai/v1/openai/":            "https://openai/v1beta/decisions",
		"https://gateway.example//v1":          "https://gateway.example/v1beta/decisions",
		"https://gateway.example/proxy/v1beta": "https://gateway.example/proxy/v1beta/decisions",
		"https://gateway.example/a%2Fb/v1":     "https://gateway.example/a%2Fb/v1beta/decisions",
		"https://gateway.example/a%2Fv1":       "https://gateway.example/a%2Fv1/v1beta/decisions",
		"https://gateway.example/my%20proxy/":  "https://gateway.example/my%20proxy/v1beta/decisions",
		"https://GATEWAY.example:8443/openai":  "https://GATEWAY.example:8443/v1beta/decisions",
		"http://[::1]:8080/v1":                 "http://[::1]:8080/v1beta/decisions",
		"http://[fe80::1%25eth0]:8080/v1":      "http://[fe80::1%25eth0]:8080/v1beta/decisions",
	} {
		configured, err := url.Parse(base)
		if err != nil {
			t.Fatalf("%q: %v", base, err)
		}
		p, err := New(Config{APIKey: "k", BaseURL: base})
		if err != nil {
			t.Fatalf("%q: %v", base, err)
		}
		if p.endpoint.Scheme != configured.Scheme || p.endpoint.Host != configured.Host || p.endpoint.User != nil {
			t.Fatalf("%q: origin changed to %s://%s", base, p.endpoint.Scheme, p.endpoint.Host)
		}
		if got := p.endpoint.String(); got != want {
			t.Fatalf("%q: endpoint=%q want %q", base, got, want)
		}
		if p.official {
			t.Fatalf("%q: treated as the official host", base)
		}
	}
	for _, base := range []string{"https:///v1", "https:v1", "https://", "https://gateway.example/%zz/v1"} {
		if _, err := New(Config{APIKey: "k", BaseURL: base}); !errors.Is(err, evaluate.ErrInvalidRequest) {
			t.Fatalf("%q: %v", base, err)
		}
	}
}

// The request leaves for the configured host even when that host is named
// like a path suffix. The transport is a stub; nothing is sent.
func TestEvaluateSendsToConfiguredOrigin(t *testing.T) {
	var got string
	p, err := New(Config{APIKey: "test-key", BaseURL: "https://v1", HTTPClient: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		got = r.URL.String()
		return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = p.Evaluate(context.Background(), request())
	if got != "https://v1/v1beta/decisions" {
		t.Fatalf("request sent to %q", got)
	}
}

func TestEvaluateRejectsNonNativeRequests(t *testing.T) {
	p := respond(t, 500, "")
	for _, mutate := range []func(*evaluate.Request){
		func(r *evaluate.Request) { r.Provider = "openai" },
		func(r *evaluate.Request) { r.EmulationMode = evaluate.EmulationForce },
		func(r *evaluate.Request) { r.EmulationMode = evaluate.EmulationFallback },
		func(r *evaluate.Request) { r.EmulationOptions = &evaluate.EmulationOptions{} },
		func(r *evaluate.Request) { r.InferenceProvider = "google" },
	} {
		req := request()
		mutate(req)
		if out, err := p.Evaluate(context.Background(), req); out != nil || !errors.Is(err, evaluate.ErrUnsupported) {
			t.Fatalf("out=%v err=%v", out, err)
		}
	}
	if _, err := p.Evaluate(context.Background(), nil); !errors.Is(err, evaluate.ErrInvalidRequest) {
		t.Fatal(err)
	}
}

func TestOfficialHostLimits(t *testing.T) {
	many := func(n int) map[string]any {
		out := make(map[string]any, n)
		for i := range n {
			out[fmt.Sprintf("o%d", i)] = nil
		}
		return out
	}
	boolean := evaluate.Question{Kind: evaluate.Boolean, Instructions: "Q?"}
	cases := map[string]func(*evaluate.Request){
		"model":             func(r *evaluate.Request) { r.Model = "gemini-4-flash" },
		"empty state":       func(r *evaluate.Request) { r.State = "" },
		"question key":      func(r *evaluate.Request) { r.Questions["is refund"] = boolean },
		"non-ASCII key":     func(r *evaluate.Request) { r.Questions["退款"] = boolean },
		"long question key": func(r *evaluate.Request) { r.Questions[strings.Repeat("a", 65)] = boolean },
		"too many questions": func(r *evaluate.Request) {
			for i := range 1001 {
				r.Questions[fmt.Sprintf("q%d", i)] = boolean
			}
		},
		"one option": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: many(1)}
		},
		"256 options": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: many(256)}
		},
		"option trailing space": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: map[string]any{"a ": nil, "b": nil}}
		},
		"option control char": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: map[string]any{"a\tb": nil, "b": nil}}
		},
		"option non-ASCII space": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: map[string]any{"a　b": nil, "b": nil}}
		},
		"option too long": func(r *evaluate.Request) {
			r.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: map[string]any{strings.Repeat("a", 129): nil, "b": nil}}
		},
		"256 levels": func(r *evaluate.Request) {
			r.Questions["urgency"] = evaluate.Question{Kind: evaluate.Score, Instructions: "U?", Levels: make([]any, 256)}
			for i := range 256 {
				r.Questions["urgency"].Levels[i] = "level"
			}
		},
		"empty level": func(r *evaluate.Request) {
			r.Questions["urgency"] = evaluate.Question{Kind: evaluate.Score, Instructions: "U?", Levels: []any{"low", ""}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			official, err := New(Config{APIKey: "k", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("request sent despite a local limit")
				return nil, nil
			})}})
			if err != nil {
				t.Fatal(err)
			}
			req := request()
			mutate(req)
			if out, err := official.Evaluate(context.Background(), req); out != nil || !errors.Is(err, evaluate.ErrInvalidRequest) {
				t.Fatalf("out=%v err=%v", out, err)
			}
			// The same request reaches a compatible host, which applies its own rules.
			sent := false
			other, _ := New(Config{APIKey: "k", BaseURL: "https://gateway.example", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				sent = true
				return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}})
			var apiErr *evaluate.APIError
			if _, err := other.Evaluate(context.Background(), req); !sent || !errors.As(err, &apiErr) {
				t.Fatalf("sent=%v err=%v", sent, err)
			}
		})
	}
	// Documented boundaries pass: 1,000 questions, 255 options, 255 levels, a
	// 64-character question key and a 128-character non-ASCII option key.
	sent := false
	official, _ := New(Config{APIKey: "k", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		sent = true
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}})
	req := &evaluate.Request{Model: ModelGeminiDecision1, State: "s", Questions: map[string]evaluate.Question{}}
	for i := range 997 {
		req.Questions[fmt.Sprintf("q%d", i)] = boolean
	}
	req.Questions[strings.Repeat("A", 61)+"_-9"] = boolean
	options := many(254)
	options[strings.Repeat("退", 126)+" 款"] = "refund"
	req.Questions["team"] = evaluate.Question{Kind: evaluate.Choice, Instructions: "T?", Options: options}
	levels := make([]any, 255)
	for i := range levels {
		levels[i] = "level"
	}
	req.Questions["urgency"] = evaluate.Question{Kind: evaluate.Score, Instructions: "U?", Levels: levels}
	if _, err := official.Evaluate(context.Background(), req); !sent || errors.Is(err, evaluate.ErrInvalidRequest) {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestHTTPErrors(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 429, 500, 503} {
		body := `{"error":{"code":` + fmt.Sprint(status) + `,"message":"test-key failed","status":"X"}}`
		out, err := respond(t, status, body).Evaluate(context.Background(), request())
		var apiErr *evaluate.APIError
		if out != nil || !errors.As(err, &apiErr) || apiErr.Provider != "gemini" || apiErr.StatusCode != status || string(apiErr.Body) != body || apiErr.RetryAfter != "7" {
			t.Fatalf("%d: out=%v err=%#v", status, out, err)
		}
		if errors.Is(err, evaluate.ErrInvalidResponse) || strings.Contains(err.Error(), "failed") {
			t.Fatalf("%d: %v", status, err)
		}
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
func (failingBody) Close() error             { return nil }

// A failure whose body cannot be read still reports its status and Retry-After.
func TestHTTPErrorWithUnreadableBody(t *testing.T) {
	for _, status := range []int{429, 503} {
		p, err := New(Config{APIKey: "test-key", BaseURL: "https://service.example", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"7"}}, Body: failingBody{}}, nil
		})}})
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Evaluate(context.Background(), request())
		var apiErr *evaluate.APIError
		if out != nil || !errors.As(err, &apiErr) || apiErr.Provider != "gemini" || apiErr.StatusCode != status || apiErr.RetryAfter != "7" || apiErr.Body != nil {
			t.Fatalf("%d: out=%v err=%#v", status, out, err)
		}
		if !strings.Contains(err.Error(), "connection reset") || errors.Is(err, evaluate.ErrInvalidResponse) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	// A successful status with an unreadable body is not an HTTP failure.
	p, _ := New(Config{APIKey: "test-key", BaseURL: "https://service.example", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: failingBody{}}, nil
	})}})
	var apiErr *evaluate.APIError
	if out, err := p.Evaluate(context.Background(), request()); out != nil || err == nil || errors.As(err, &apiErr) {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestBlockedInput(t *testing.T) {
	// Guide form: HTTP 400 with a string error code.
	for _, code := range []string{"safety", "prohibited_content", "blocklist", "image_safety", "content_blocked"} {
		body := `{"error":{"code":"` + code + `","message":"Request blocked: secret detail"}}`
		out, err := respond(t, 400, body).Evaluate(context.Background(), request())
		var apiErr *evaluate.APIError
		if out != nil || !errors.Is(err, evaluate.ErrInvalidResponse) || !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || string(apiErr.Body) != body {
			t.Fatalf("%s: out=%v err=%v", code, out, err)
		}
		if !strings.Contains(err.Error(), "input blocked ("+code+")") || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
	// A blocked 400 that carries usage keeps it, with the raw body, under both
	// error classifications.
	for body, wantUsage := range map[string]bool{
		`{"error":{"code":"safety","message":"secret detail"},"usage":{"total_input_tokens":12,"total_output_tokens":0}}`: true,
		`{"error":{"code":"safety"},"usage":{"total_input_tokens":-1}}`:                                                   false,
		`{"error":{"code":"safety"},"usage":{"total_input_tokens":"12"}}`:                                                 false,
		`{"error":{"code":"safety"},"usage":{"total_input_tokens":1,"total_input_tokens":12}}`:                            false,
		`{"error":{"code":"safety"},"usage":{"total_input_tokens":1},"Usage":{"total_input_tokens":12}}`:                  false,
	} {
		out, err := respond(t, 400, body).Evaluate(context.Background(), request())
		var apiErr *evaluate.APIError
		if !errors.Is(err, evaluate.ErrInvalidResponse) || !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || string(apiErr.Body) != body || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: err=%v", body, err)
		}
		if !wantUsage {
			if out != nil {
				t.Fatalf("%s: out=%+v", body, out)
			}
			continue
		}
		if out == nil || out.Answers != nil || *out.Usage.InputTokens != 12 || *out.Usage.TotalTokens != 12 || string(out.Raw) != body || out.Provider != "gemini" || out.Model != ModelGeminiDecision1 {
			t.Fatalf("%s: out=%+v", body, out)
		}
	}
	// Usage on any other failure is not turned into a result.
	if out, _ := respond(t, 400, `{"error":{"code":"invalid_argument"},"usage":{"total_input_tokens":12}}`).Evaluate(context.Background(), request()); out != nil {
		t.Fatalf("out=%+v", out)
	}
	// The same code on another status, or an undocumented code, stays a plain HTTP failure.
	for status, body := range map[int]string{403: `{"error":{"code":"safety"}}`, 400: `{"error":{"code":"invalid_argument"}}`} {
		if _, err := respond(t, status, body).Evaluate(context.Background(), request()); errors.Is(err, evaluate.ErrInvalidResponse) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	// Reference form: HTTP 200 with prompt_feedback.block_reason and empty answers.
	for _, tc := range []struct {
		body, want string
		usage      bool
	}{
		{`{"answers":{},"prompt_feedback":{"block_reason":"safety","block_reason_message":"secret detail"},"usage":{"total_input_tokens":12,"total_output_tokens":0,"total_tokens":12}}`, "input blocked (safety)", true},
		{`{"prompt_feedback":{"block_reason":"image_safety"}}`, "input blocked (image_safety)", false},
		{`{"prompt_feedback":{"block_reason":"secret detail"}}`, "input blocked (unrecognized reason)", false},
	} {
		out, err := respond(t, 200, tc.body).Evaluate(context.Background(), request())
		var apiErr *evaluate.APIError
		if !errors.Is(err, evaluate.ErrInvalidResponse) || errors.As(err, &apiErr) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: %v", tc.body, err)
		}
		if tc.usage {
			if out == nil || out.Answers != nil || *out.Usage.InputTokens != 12 || string(out.Raw) != tc.body {
				t.Fatalf("out=%+v", out)
			}
		} else if out != nil {
			t.Fatalf("out=%+v", out)
		}
	}
}

func TestInvalidResponses(t *testing.T) {
	const usage = `"usage":{"total_input_tokens":324,"total_output_tokens":0}`
	replace := func(old, new string) string {
		if !strings.Contains(validResponse, old) {
			t.Fatalf("fixture lacks %s", old)
		}
		return strings.Replace(validResponse, old, new, 1)
	}
	withUsage := map[string]string{
		"missing answers":       `{` + usage + `}`,
		"answers array":         `{"answers":[],` + usage + `}`,
		"missing answer":        replace(`"refund":{"type":"noul","noul":0.03,"confidence":0.97},`, ``),
		"unknown answer":        replace(`"refund":{`, `"refund":{"type":"noul","noul":0.03,"confidence":0.97},"extra":{`),
		"duplicate answer":      replace(`"refund":{`, `"refund":{"type":"noul","noul":0.9,"confidence":0.9},"refund":{`),
		"null answer":           replace(`"refund":{"type":"noul","noul":0.03,"confidence":0.97}`, `"refund":null`),
		"refusal type":          replace(`"refund":{"type":"noul","noul":0.03,"confidence":0.97}`, `"refund":{"type":"refusal"}`),
		"type mismatch":         replace(`"refund":{"type":"noul","noul":0.03,"confidence":0.97}`, `"refund":{"type":"score","score":1,"probabilities":{"0":1},"confidence":1}`),
		"missing noul":          replace(`"noul":0.03,`, ``),
		"noul out of range":     replace(`"noul":0.03`, `"noul":1.2`),
		"noul with choice":      replace(`"noul":0.03`, `"noul":0.03,"choice":"billing"`),
		"missing confidence":    replace(`,"confidence":0.97`, ``),
		"confidence range":      replace(`"confidence":0.97`, `"confidence":1.5`),
		"unknown choice":        replace(`"choice":"billing"`, `"choice":"sales"`),
		"empty choice":          replace(`"choice":"billing"`, `"choice":""`),
		"missing probabilities": replace(`"probabilities":{"billing":0.99,"other team":0.01},`, ``),
		"null probability":      replace(`"other team":0.01`, `"other team":null`),
		"extra probability key": replace(`"other team":0.01`, `"other team":0.005,"sales":0.005`),
		"missing option":        replace(`"billing":0.99,"other team":0.01`, `"billing":1`),
		"choice sum":            replace(`"billing":0.99`, `"billing":0.5`),
		"negative probability":  replace(`"billing":0.99,"other team":0.01`, `"billing":1.2,"other team":-0.2`),
		"score sum":             replace(`"0":0.03,"1":0.83,"2":0.15`, `"0":0.03,"1":0.83,"2":0.4`),
		"score level key":       replace(`"0":0.03,"1":0.83,"2":0.15`, `"0":0.03,"1":0.83,"3":0.14`),
		"score out of range":    replace(`"score":1.12`, `"score":2.5`),
		"missing score":         replace(`"score":1.12,`, ``),
		"string number":         replace(`"score":1.12`, `"score":"1.12"`),

		// Repeated keys: encoding/json would silently keep the last value.
		"duplicate answers object":      replace(`"usage":{`, `"answers":{},"usage":{`),
		"duplicate answers, other case": replace(`"usage":{`, `"Answers":{},"usage":{`),
		"duplicate prompt_feedback":     replace(`"usage":{`, `"prompt_feedback":{"block_reason":""},"prompt_feedback":{},"usage":{`),
		"duplicate answer field":        replace(`"noul":0.03`, `"noul":0.9,"noul":0.03`),
		"duplicate field, other case":   replace(`"noul":0.03`, `"NOUL":0.9,"noul":0.03`),
		"duplicate confidence":          replace(`"confidence":0.97`, `"confidence":0.5,"confidence":0.97`),
		"duplicate probability":         replace(`"billing":0.99`, `"billing":0.5,"billing":0.99`),
		"duplicate score level":         replace(`"0":0.03`, `"0":0.9,"0":0.03`),

		// Documented noul bounds are 0.01 to 0.99.
		"noul below bound": replace(`"noul":0.03,"confidence":0.97`, `"noul":0,"confidence":1`),
		"noul 0.009":       replace(`"noul":0.03,"confidence":0.97`, `"noul":0.009,"confidence":0.991`),
		"noul above bound": replace(`"noul":0.03,"confidence":0.97`, `"noul":1,"confidence":1`),

		// Headline values and confidence must agree with the probabilities.
		"noul confidence":       replace(`"noul":0.03,"confidence":0.97`, `"noul":0.03,"confidence":0.95`),
		"noul low confidence":   replace(`"noul":0.03,"confidence":0.97`, `"noul":0.03,"confidence":0.03`),
		"choice not the top":    replace(`"choice":"billing","probabilities":{"billing":0.99,"other team":0.01},"confidence":0.99`, `"choice":"other team","probabilities":{"billing":0.99,"other team":0.01},"confidence":0.01`),
		"choice confidence":     replace(`"other team":0.01},"confidence":0.99`, `"other team":0.01},"confidence":0.9`),
		"score not expectation": replace(`"score":1.12`, `"score":1.2`),
		"score is the mode":     replace(`"score":1.12`, `"score":1`),
		"score confidence":      replace(`"2":0.15},"confidence":0.83`, `"2":0.15},"confidence":0.8`),
		"score confidence low":  replace(`"2":0.15},"confidence":0.83`, `"2":0.15},"confidence":0.15`),

		// Rounding intervals must admit a total of 1.
		"sum above rounding":     replace(`"0":0.03,"1":0.83,"2":0.15`, `"0":0.03,"1":0.83,"2":0.16`),
		"sum below rounding":     replace(`"0":0.03,"1":0.83,"2":0.15`, `"0":0.03,"1":0.83,"2":0.12`),
		"three-decimal sum":      replace(`"billing":0.99,"other team":0.01`, `"billing":0.993,"other team":0.003`),
		"three-decimal sum high": replace(`"billing":0.99,"other team":0.01`, `"billing":0.993,"other team":0.009`),
	}
	for name, body := range withUsage {
		t.Run(name, func(t *testing.T) {
			out, err := respond(t, 200, body).Evaluate(context.Background(), request())
			if !errors.Is(err, evaluate.ErrInvalidResponse) {
				t.Fatalf("err=%v", err)
			}
			if out == nil || out.Answers != nil || out.ProviderMetadata != nil || out.Usage == nil || *out.Usage.InputTokens != 324 || *out.Usage.OutputTokens != 0 || *out.Usage.TotalTokens != 324 || string(out.Raw) != body || out.Model != ModelGeminiDecision1 {
				t.Fatalf("out=%+v", out)
			}
		})
	}
	for name, body := range map[string]string{
		"not JSON":       `<html>`,
		"missing usage":  `{"answers":{}}`,
		"negative usage": replace(`"total_input_tokens":324`, `"total_input_tokens":-1`),
		"usage type":     replace(`"total_input_tokens":324`, `"total_input_tokens":"324"`),
		// Which usage is meant cannot be told, so none is reported.
		"duplicate usage":            replace(`"usage":{`, `"usage":{"total_input_tokens":1},"usage":{`),
		"duplicate usage other case": replace(`"usage":{`, `"Usage":{"total_input_tokens":1},"usage":{`),
		"duplicate usage field":      replace(`"total_input_tokens":324`, `"total_input_tokens":1,"total_input_tokens":324`),
		"duplicate usage field case": replace(`"total_input_tokens":324`, `"Total_Input_Tokens":1,"total_input_tokens":324`),
	} {
		t.Run(name, func(t *testing.T) {
			if out, err := respond(t, 200, body).Evaluate(context.Background(), request()); out != nil || !errors.Is(err, evaluate.ErrInvalidResponse) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
		})
	}
}

func TestPartialUsageIsNotInvented(t *testing.T) {
	body := `{"answers":{"q":{"type":"noul","noul":0.5,"confidence":0.5}},"usage":{"total_input_tokens":9}}`
	out, err := respond(t, 200, body).Evaluate(context.Background(), &evaluate.Request{Model: ModelGeminiDecision1, State: "s", Questions: map[string]evaluate.Question{"q": {Kind: evaluate.Boolean, Instructions: "Q?"}}})
	if err != nil || *out.Usage.InputTokens != 9 || out.Usage.OutputTokens != nil || out.Usage.TotalTokens != nil {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

// Values that agree within the rounding of two- and three-decimal numbers
// are accepted, including distributions of many options.
func TestRoundedResponsesAreAccepted(t *testing.T) {
	const usage = `"usage":{"total_input_tokens":1,"total_output_tokens":0}`
	options := func(n int) map[string]any {
		out := make(map[string]any, n)
		for i := range n {
			out[fmt.Sprintf("o%d", i)] = nil
		}
		return out
	}
	uniform := func(n int, value string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf(`"o%d":%s`, i, value)
		}
		return strings.Join(parts, ",")
	}
	boolean := evaluate.Question{Kind: evaluate.Boolean, Instructions: "Q?"}
	three := evaluate.Question{Kind: evaluate.Choice, Instructions: "Q?", Options: options(3)}
	score := evaluate.Question{Kind: evaluate.Score, Instructions: "Q?", Levels: []any{"a", "b", "c"}}
	for _, tc := range []struct {
		name     string
		question evaluate.Question
		answer   string
		valid    bool
	}{
		{"noul bounds", boolean, `{"type":"noul","noul":0.01,"confidence":0.99}`, true},
		{"noul upper bound", boolean, `{"type":"noul","noul":0.99,"confidence":0.99}`, true},
		{"noul three decimals", boolean, `{"type":"noul","noul":0.034,"confidence":0.97}`, true},
		{"noul near half", boolean, `{"type":"noul","noul":0.5,"confidence":0.5}`, true},
		{"thirds", three, `{"type":"choice","choice":"o1","probabilities":{"o0":0.33,"o1":0.33,"o2":0.33},"confidence":0.33}`, true},
		{"thirds, three decimals", three, `{"type":"choice","choice":"o0","probabilities":{"o0":0.333,"o1":0.333,"o2":0.333},"confidence":0.33}`, true},
		{"near tie", three, `{"type":"choice","choice":"o1","probabilities":{"o0":0.34,"o1":0.33,"o2":0.33},"confidence":0.33}`, true},
		{"clear loser chosen", three, `{"type":"choice","choice":"o1","probabilities":{"o0":0.36,"o1":0.32,"o2":0.32},"confidence":0.32}`, false},
		{"certain", three, `{"type":"choice","choice":"o0","probabilities":{"o0":1,"o1":0,"o2":0},"confidence":1}`, true},
		// 200 options of 0.005 each may each be reported as 0.01 or 0.
		{"200 rounded up", evaluate.Question{Kind: evaluate.Choice, Instructions: "Q?", Options: options(200)}, `{"type":"choice","choice":"o7","probabilities":{` + uniform(200, "0.01") + `},"confidence":0.01}`, true},
		{"200 rounded down", evaluate.Question{Kind: evaluate.Choice, Instructions: "Q?", Options: options(200)}, `{"type":"choice","choice":"o7","probabilities":{` + uniform(200, "0") + `},"confidence":0}`, true},
		// No 255 values of at most 0.0035 total 1, whatever the rounding.
		{"255 too small", evaluate.Question{Kind: evaluate.Choice, Instructions: "Q?", Options: options(255)}, `{"type":"choice","choice":"o7","probabilities":{` + uniform(255, "0.003") + `},"confidence":0.003}`, false},
		// The old allowance of 0.005 per option accepted this total of 1.5.
		{"100 options summing to 1.5", evaluate.Question{Kind: evaluate.Choice, Instructions: "Q?", Options: options(100)}, `{"type":"choice","choice":"o7","probabilities":{` + uniform(100, "0.015") + `},"confidence":0.015}`, false},
		{"score expectation", score, `{"type":"score","score":1.5,"probabilities":{"0":0,"1":0.5,"2":0.5},"confidence":0.5}`, true},
		{"score rounding edge", score, `{"type":"score","score":1.13,"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":0.83}`, true},
		{"score past rounding", score, `{"type":"score","score":1.14,"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":0.83}`, false},
		{"score endpoint", score, `{"type":"score","score":2,"probabilities":{"0":0,"1":0,"2":1},"confidence":1}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"answers":{"q":` + tc.answer + `},` + usage + `}`
			out, err := respond(t, 200, body).Evaluate(context.Background(), &evaluate.Request{Model: ModelGeminiDecision1, State: "s", Questions: map[string]evaluate.Question{"q": tc.question}})
			if tc.valid && (err != nil || len(out.Answers) != 1) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if !tc.valid && (!errors.Is(err, evaluate.ErrInvalidResponse) || out == nil || out.Answers != nil || *out.Usage.InputTokens != 1) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
		})
	}
}

// No redirect is followed, whatever its destination, so the key and the
// request body are sent to the configured endpoint only.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed []string
	record := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		followed = append(followed, r.URL.Path+" "+r.Header.Get("x-goog-api-key")+string(body))
		_, _ = io.WriteString(w, validResponse)
	}
	other := httptest.NewServer(http.HandlerFunc(record))
	defer other.Close()
	var target string
	status := http.StatusTemporaryRedirect
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/decisions" {
			record(w, r)
			return
		}
		w.Header().Set("Retry-After", "7")
		http.Redirect(w, r, target, status)
	}))
	defer origin.Close()
	originURL, _ := url.Parse(origin.URL)

	callerPolicyCalls := 0
	clients := map[string]*http.Client{
		"default client": nil,
		// A caller policy that rewrites the destination or approves everything
		// is never consulted.
		"rewriting caller policy": {CheckRedirect: func(next *http.Request, _ []*http.Request) error {
			callerPolicyCalls++
			next.URL, _ = url.Parse(other.URL + "/rewritten")
			return nil
		}},
	}
	targets := []string{
		other.URL + "/v1beta/decisions?sig=location-secret#frag",
		"http://user:location-secret@" + originURL.Host + "/moved",
		// Same scheme and port under another name for the same listener.
		"http://localhost:" + originURL.Port() + "/moved?sig=location-secret",
		"http://[::1]:" + originURL.Port() + "/moved",
		"https://" + originURL.Host + "/moved",
		"/moved?sig=location-secret",
	}
	for name, client := range clients {
		for _, code := range []int{301, 302, 303, 307, 308} {
			for _, target = range targets {
				status = code
				p, err := New(Config{APIKey: "test-key", BaseURL: origin.URL, HTTPClient: client})
				if err != nil {
					t.Fatal(err)
				}
				out, err := p.Evaluate(context.Background(), request())
				var apiErr *evaluate.APIError
				if out != nil || !errors.As(err, &apiErr) || apiErr.StatusCode != code || apiErr.RetryAfter != "7" || !strings.Contains(err.Error(), "redirect refused") {
					t.Fatalf("%s %d %s: out=%v err=%v", name, code, target, out, err)
				}
				for _, secret := range []string{"test-key", "location-secret", "sig=", "frag", "moved", other.URL} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("%s %d %s: error exposes %q: %v", name, code, target, secret, err)
					}
				}
			}
		}
	}
	if len(followed) != 0 || callerPolicyCalls != 0 {
		t.Fatalf("redirect followed: %q, caller policy calls: %d", followed, callerPolicyCalls)
	}
	// The caller's client is left as it was.
	if clients["rewriting caller policy"].CheckRedirect == nil {
		t.Fatal("caller client modified")
	}
}

// Transport errors name the endpoint without credentials, query or fragment.
func TestTransportErrorHidesURLDetails(t *testing.T) {
	cause := errors.New("dial failed")
	p, err := New(Config{APIKey: "test-key", BaseURL: "https://service.example/proxy", HTTPClient: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: "https://user:pw@elsewhere.example/x?sig=location-secret#frag", Err: cause}
	})}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Evaluate(context.Background(), request())
	var urlErr *url.Error
	if !errors.Is(err, cause) || !errors.As(err, &urlErr) || urlErr.URL != "https://service.example/proxy/v1beta/decisions" {
		t.Fatalf("err=%v", err)
	}
	for _, secret := range []string{"location-secret", "user", "pw@", "frag", "test-key"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error exposes %q: %v", secret, err)
		}
	}
}

func TestDebugLogRedactsAPIKey(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(io.Discard)
	const key = "AIzaSy-secret-key"
	for _, status := range []int{200, 401} {
		echo := strings.Replace(validResponse, `"usage"`, `"echo":"`+key+`","usage"`, 1)
		p, err := New(Config{APIKey: key, BaseURL: "https://service.example", Debug: true, HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(echo))}, nil
		})}})
		if err != nil {
			t.Fatal(err)
		}
		req := request()
		req.State = "state mentions " + key
		_, err = p.Evaluate(context.Background(), req)
		if err != nil && strings.Contains(err.Error(), key) {
			t.Fatal(err)
		}
	}
	text := logs.String()
	if strings.Contains(text, key) || strings.Count(text, "[redacted]") != 4 {
		t.Fatalf("debug log: %s", text)
	}
	for _, label := range []string{"gemini.evaluate.request", "gemini.evaluate.response", "gemini.evaluate.error"} {
		if !strings.Contains(text, label) {
			t.Fatalf("missing %s in %s", label, text)
		}
	}
}

func TestContextCanceledBeforeRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p, _ := New(Config{APIKey: "k", BaseURL: "https://service.example", HTTPClient: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("request sent")
		return nil, nil
	})}})
	if _, err := p.Evaluate(ctx, request()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestGeminiDecision2FullRangeNoulAndSpreadAwareScore(t *testing.T) {
	const usage = `"usage":{"total_input_tokens":10,"total_output_tokens":0,"total_tokens":10}`
	boolean := evaluate.Question{Kind: evaluate.Boolean, Instructions: "Q?"}
	score := evaluate.Question{Kind: evaluate.Score, Instructions: "Q?", Levels: []any{"cosmetic", "workaround", "blocked"}}

	for _, tc := range []struct {
		name     string
		question evaluate.Question
		answer   string
		valid    bool
	}{
		{"noul zero", boolean, `{"type":"noul","noul":0,"confidence":1}`, true},
		{"noul one", boolean, `{"type":"noul","noul":1,"confidence":1}`, true},
		{"noul sub-0.01", boolean, `{"type":"noul","noul":0.004,"confidence":0.996}`, true},
		{"noul above-0.99", boolean, `{"type":"noul","noul":0.997,"confidence":0.997}`, true},
		{"noul bad confidence", boolean, `{"type":"noul","noul":0.004,"confidence":0.5}`, false},
		// Official Gemini Decision 2 score example with spread-aware confidence 0.73 != max prob 0.83.
		{"spread-aware score", score, `{"type":"score","score":1.12,"legend":{"0":"cosmetic","1":"workaround","2":"blocked"},"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":0.73}`, true},
		{"score bad expectation", score, `{"type":"score","score":1.8,"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":0.73}`, false},
		{"score confidence above 1", score, `{"type":"score","score":1.12,"probabilities":{"0":0.03,"1":0.83,"2":0.15},"confidence":1.1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"answers":{"q":` + tc.answer + `},` + usage + `}`
			out, err := respond(t, 200, body).Evaluate(context.Background(), &evaluate.Request{
				Model:     ModelGeminiDecision2,
				State:     "s",
				Questions: map[string]evaluate.Question{"q": tc.question},
			})
			if tc.valid && (err != nil || len(out.Answers) != 1 || out.Model != ModelGeminiDecision2) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if !tc.valid && (!errors.Is(err, evaluate.ErrInvalidResponse) || out == nil || out.Answers != nil) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
		})
	}
}
