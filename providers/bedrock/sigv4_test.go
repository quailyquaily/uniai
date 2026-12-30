package bedrock

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/chat"
)

func TestSigV4DeterministicFixtures(t *testing.T) {
	fixedTime := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	body := []byte(`{"hello":"world"}`)
	payloadHash := sha256Hex(body)
	if payloadHash != "93a23971a914e5eacbf0a8d25154cda309c3c1c72fbb9914d47c60f3cb681588" {
		t.Fatalf("unexpected payload hash: %s", payloadHash)
	}

	creds := awsCredentials{
		accessKey:    "AKIAIOSFODNN7EXAMPLE",
		secretKey:    "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		sessionToken: "SESSIONTOKEN123",
	}

	t.Run("plain model matches official SigV4 vector", func(t *testing.T) {
		u, err := buildBedrockURL("us-east-1", "anthropic.claude-sonnet-4-6", "invoke")
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, u.String(), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.URL = u
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")

		signRequest(req, payloadHash, creds, "us-east-1", fixedTime)

		if got := req.Header.Get("X-Amz-Date"); got != "20261230T120000Z" {
			t.Fatalf("X-Amz-Date = %q", got)
		}
		if got := req.Header.Get("X-Amz-Security-Token"); got != "SESSIONTOKEN123" {
			t.Fatalf("X-Amz-Security-Token = %q", got)
		}
		const wantAuth = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20261230/us-east-1/bedrock/aws4_request, SignedHeaders=accept;content-length;content-type;host;x-amz-date;x-amz-security-token, Signature=c1a12b19ec8128b04e8f6718746969632ca8d90fa071915bbf768a346dda3c31"
		if got := req.Header.Get("Authorization"); got != wantAuth {
			t.Fatalf("Authorization =\n  %s\nwant:\n  %s", got, wantAuth)
		}
	})

	t.Run("ARN escaping and canonical double-encoding match official SigV4 vector", func(t *testing.T) {
		arn := "arn:aws:bedrock:us-east-1:123456789012:inference-profile/us.anthropic.claude-sonnet-4-6-v1:0"
		u, err := buildBedrockURL("us-east-1", arn, "invoke")
		if err != nil {
			t.Fatal(err)
		}
		wantDecoded := "/model/" + arn + "/invoke"
		wantEscaped := "/model/arn%3Aaws%3Abedrock%3Aus-east-1%3A123456789012%3Ainference-profile%2Fus.anthropic.claude-sonnet-4-6-v1%3A0/invoke"
		if u.Path != wantDecoded {
			t.Fatalf("URL.Path = %q, want %q", u.Path, wantDecoded)
		}
		if u.RawPath != wantEscaped || u.EscapedPath() != wantEscaped || u.RequestURI() != wantEscaped {
			t.Fatalf("escaped URL mismatch: RawPath=%q EscapedPath=%q RequestURI=%q want=%q",
				u.RawPath, u.EscapedPath(), u.RequestURI(), wantEscaped)
		}

		req, err := http.NewRequest(http.MethodPost, u.String(), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.URL = u
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")

		signRequest(req, payloadHash, creds, "us-east-1", fixedTime)

		const wantAuth = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20261230/us-east-1/bedrock/aws4_request, SignedHeaders=accept;content-length;content-type;host;x-amz-date;x-amz-security-token, Signature=a41deeb2f47a4f8ca946e46110e2a936294a83a6680181f279dad016a3b678c2"
		if got := req.Header.Get("Authorization"); got != wantAuth {
			t.Fatalf("Authorization =\n  %s\nwant:\n  %s", got, wantAuth)
		}
	})

	t.Run("session token omitted and body or custom header changes signature", func(t *testing.T) {
		u, _ := buildBedrockURL("eu-west-1", "anthropic.claude-sonnet-4-6", "invoke")
		noTokCreds := awsCredentials{
			accessKey: "AKIAIOSFODNN7EXAMPLE",
			secretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		}

		makeSigned := func(payload []byte, extraHeader string, tok string) *http.Request {
			c := noTokCreds
			c.sessionToken = tok
			req, _ := http.NewRequest(http.MethodPost, u.String(), bytes.NewReader(payload))
			req.URL = u
			req.Header.Set("Content-Type", "application/json")
			if extraHeader != "" {
				req.Header.Set("X-Custom-Trace", extraHeader)
			}
			signRequest(req, sha256Hex(payload), c, "eu-west-1", fixedTime)
			return req
		}

		r1 := makeSigned([]byte(`{"a":1}`), "", "")
		if r1.Header.Get("X-Amz-Security-Token") != "" {
			t.Fatalf("unexpected X-Amz-Security-Token when session token is empty")
		}
		if strings.Contains(r1.Header.Get("Authorization"), "x-amz-security-token") {
			t.Fatalf("SignedHeaders included x-amz-security-token when empty: %s", r1.Header.Get("Authorization"))
		}

		r2 := makeSigned([]byte(`{"a":2}`), "", "")
		if r1.Header.Get("Authorization") == r2.Header.Get("Authorization") {
			t.Fatalf("changing request body did not change signature")
		}

		r3 := makeSigned([]byte(`{"a":1}`), "trace-1", "")
		if !strings.Contains(r3.Header.Get("Authorization"), "x-custom-trace") ||
			r1.Header.Get("Authorization") == r3.Header.Get("Authorization") {
			t.Fatalf("custom header not signed: %s", r3.Header.Get("Authorization"))
		}

		r4 := makeSigned([]byte(`{"a":1}`), "", "tok-abc")
		if !strings.Contains(r4.Header.Get("Authorization"), "x-amz-security-token") ||
			r1.Header.Get("Authorization") == r4.Header.Get("Authorization") {
			t.Fatalf("session token not signed: %s", r4.Header.Get("Authorization"))
		}
	})
}

func TestRetryUsesFreshTimestampAndRewoundBody(t *testing.T) {
	var call atomic.Int32
	var dates []string
	var auths []string
	var bodies []string

	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	maxRetries := 1
	p := New(Config{
		AwsKey:          "AKIAIOSFODNN7EXAMPLE",
		AwsSecret:       "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		AwsSessionToken: "SESSION1",
		AwsRegion:       "us-west-2",
		ModelArn:        "arn:aws:bedrock:us-west-2:123456789012:inference-profile/us.anthropic.claude-sonnet-4-6-v1:0",
		MaxRetries:      &maxRetries,
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := call.Add(1)
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatalf("read body: %v", err)
				}
				_ = r.Body.Close()
				dates = append(dates, r.Header.Get("X-Amz-Date"))
				auths = append(auths, r.Header.Get("Authorization"))
				bodies = append(bodies, string(b))

				if n == 1 {
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header: http.Header{
							"Content-Type":     {"application/json"},
							"X-Amzn-ErrorType": {"ServiceUnavailableException"},
							"Retry-After":      {"0"},
						},
						Body:    io.NopCloser(strings.NewReader(`{"message":"try again"}`)),
						Request: r,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)),
					Request:    r,
				}, nil
			}),
		},
	})
	var tick atomic.Int32
	p.now = func() time.Time {
		n := tick.Add(1)
		return t0.Add(time.Duration(n-1) * 5 * time.Second)
	}

	res, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	})
	if err != nil {
		t.Fatalf("Chat after retry: %v", err)
	}
	if res.Text != "recovered" {
		t.Fatalf("text = %q, want recovered", res.Text)
	}
	if len(dates) != 2 || dates[0] != "20261230T120000Z" || dates[1] != "20261230T120005Z" {
		t.Fatalf("unexpected retry timestamps: %v", dates)
	}
	if auths[0] == auths[1] {
		t.Fatalf("expected distinct signatures across retries when timestamp advances")
	}
	if bodies[0] == "" || bodies[0] != bodies[1] {
		t.Fatalf("body not rewound identically across attempts: %q vs %q", bodies[0], bodies[1])
	}
}
