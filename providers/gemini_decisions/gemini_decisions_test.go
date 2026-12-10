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
	} {
		p, err := New(Config{APIKey: "k", BaseURL: base})
		if err != nil || p.endpoint.String() != want {
			t.Fatalf("%q: endpoint=%v err=%v", base, p, err)
		}
		if p.official != strings.Contains(want, officialHost) {
			t.Fatalf("%q: official=%v", base, p.official)
		}
	}
	if !IsDecisionsModel("gemini-decision-1") {
		t.Fatal("documented model rejected")
	}
	for _, model := range []string{"", "models/gemini-decision-1", "gemini-decision-1-latest", "gemini-decision-2", "Gemini-Decision-1", " gemini-decision-1", "gemini-4-flash"} {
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

func TestRedirectsStayOnOrigin(t *testing.T) {
	var leaked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		leaked = append(leaked, r.Header.Get("x-goog-api-key")+string(body))
		_, _ = io.WriteString(w, validResponse)
	}))
	defer other.Close()
	var target string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			if r.Header.Get("x-goog-api-key") != "test-key" {
				t.Errorf("same-origin redirect lost the key")
			}
			_, _ = io.WriteString(w, validResponse)
			return
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	p, err := New(Config{APIKey: "test-key", BaseURL: origin.URL})
	if err != nil {
		t.Fatal(err)
	}
	target = other.URL + "/v1beta/decisions"
	out, err := p.Evaluate(context.Background(), request())
	if out != nil || err == nil || !strings.Contains(err.Error(), "must stay on the configured origin") || strings.Contains(err.Error(), "test-key") {
		t.Fatalf("out=%v err=%v", out, err)
	}
	if len(leaked) != 0 {
		t.Fatalf("cross-origin redirect was followed: %q", leaked)
	}
	target = "/moved"
	if out, err := p.Evaluate(context.Background(), request()); err != nil || len(out.Answers) != 3 {
		t.Fatalf("same-origin redirect: out=%v err=%v", out, err)
	}
	// A caller's own redirect policy still applies to allowed redirects.
	p, _ = New(Config{APIKey: "test-key", BaseURL: origin.URL, HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("caller policy")
	}}})
	if _, err := p.Evaluate(context.Background(), request()); err == nil || !strings.Contains(err.Error(), "caller policy") {
		t.Fatal(err)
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
