package bedrock

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func TestCountTokensUsesInferencePayload(t *testing.T) {
	var chatBody []byte
	var countWireBody []byte
	var paths []string

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6-v1:0",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.RequestURI())
			b, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if strings.HasSuffix(r.URL.Path, "/invoke") {
				chatBody = b
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"content":[],"usage":{},"stop_reason":"end_turn"}`)),
					Request:    r,
				}, nil
			}
			countWireBody = b
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"inputTokens":42}`)),
				Request:    r,
			}, nil
		})},
	})

	req := &chat.Request{
		Messages: []chat.Message{
			chat.System("system"),
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart("prefix"), chat.CacheTTL5m()), chat.TextPart("tail")),
		},
	}
	if _, err := p.Chat(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got, err := p.CountTokens(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputTokens != 42 || got.Model != p.modelArn {
		t.Fatalf("unexpected count: %+v", got)
	}
	if len(paths) != 2 ||
		paths[0] != "/model/anthropic.claude-sonnet-4-6-v1%3A0/invoke" ||
		paths[1] != "/model/anthropic.claude-sonnet-4-6-v1%3A0/count-tokens" {
		t.Fatalf("unexpected request paths: %v", paths)
	}

	var countEnvelope countTokensRequest
	if err := json.Unmarshal(countWireBody, &countEnvelope); err != nil {
		t.Fatalf("unmarshal count request: %v", err)
	}
	decodedCountBody, err := base64.StdEncoding.DecodeString(countEnvelope.Input.InvokeModel.Body)
	if err != nil {
		t.Fatalf("decode base64 count body: %v", err)
	}
	if !bytes.Equal(decodedCountBody, chatBody) {
		t.Fatalf("count payload differs from inference payload:\ncount=%s\nchat=%s", decodedCountBody, chatBody)
	}
}

func TestCountTokensPartialAndFailures(t *testing.T) {
	zero := 0
	for _, tc := range []struct {
		name        string
		status      int
		errType     string
		respBody    string
		wantOK      bool
		unsupported bool
	}{
		{"valid empty", http.StatusOK, "", `{"inputTokens":0}`, true, false},
		{"missing count", http.StatusOK, "", `{}`, false, false},
		{"null count", http.StatusOK, "", `{"inputTokens":null}`, false, false},
		{"negative", http.StatusOK, "", `{"inputTokens":-1}`, false, false},
		{"fractional", http.StatusOK, "", `{"inputTokens":1.5}`, false, false},
		{"not supported", http.StatusBadRequest, "ValidationException", `{"message":"This model does not support counting tokens."}`, false, true},
		{"not supported coral header", http.StatusBadRequest, "ValidationException:http://internal.amazon.com/coral/", `{"Message":"Token count is unsupported for this model"}`, false, true},
		{"invalid input", http.StatusBadRequest, "ValidationException", `{"message":"messages: invalid content"}`, false, false},
		{"access denied", http.StatusForbidden, "AccessDeniedException", `{"message":"denied"}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capturedReq *http.Request
			var capturedBody []byte
			p := New(Config{
				AwsKey:     "AKIAEXAMPLE",
				AwsSecret:  "secret",
				ModelArn:   "anthropic.claude-sonnet-4-6-v1:0",
				MaxRetries: &zero,
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					capturedReq = r
					capturedBody, _ = io.ReadAll(r.Body)
					_ = r.Body.Close()
					h := http.Header{"Content-Type": {"application/json"}}
					if tc.errType != "" {
						h.Set("X-Amzn-ErrorType", tc.errType)
					}
					return &http.Response{
						StatusCode: tc.status,
						Header:     h,
						Body:       io.NopCloser(strings.NewReader(tc.respBody)),
						Request:    r,
					}, nil
				})},
			})

			got, err := p.CountTokens(context.Background(), &chat.Request{})
			if tc.wantOK {
				if err != nil || got == nil || got.InputTokens != 0 {
					t.Fatalf("got=%+v err=%v", got, err)
				}
			} else {
				if err == nil || got != nil {
					t.Fatalf("expected failure, got=%+v err=%v", got, err)
				}
				if errors.Is(err, chat.ErrTokenCountUnsupported) != tc.unsupported {
					t.Fatalf("ErrTokenCountUnsupported mismatch: want %v, err=%v", tc.unsupported, err)
				}
				if tc.status >= 400 {
					var apiErr *bedrockAPIError
					if !errors.As(err, &apiErr) || apiErr.statusCode != tc.status {
						t.Fatalf("lost underlying bedrockAPIError: %v", err)
					}
				}
			}

			if capturedReq == nil || !strings.HasSuffix(capturedReq.URL.Path, "/count-tokens") {
				t.Fatalf("unexpected endpoint: %v", capturedReq)
			}
			var countEnvelope countTokensRequest
			if err := json.Unmarshal(capturedBody, &countEnvelope); err != nil {
				t.Fatal(err)
			}
			rawInner, err := base64.StdEncoding.DecodeString(countEnvelope.Input.InvokeModel.Body)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(rawInner, &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload["messages"].([]any)) != 0 {
				t.Fatal("partial request was padded")
			}
		})
	}
}
