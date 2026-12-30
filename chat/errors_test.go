package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHTTPErrorFormatAndZeroValueSafety(t *testing.T) {
	var nilErr *HTTPError
	if got := nilErr.Error(); got != "http error" {
		t.Fatalf("nil Error() = %q, want %q", got, "http error")
	}
	if nilErr.Unwrap() != nil {
		t.Fatalf("nil Unwrap() = %v, want nil", nilErr.Unwrap())
	}

	var zero HTTPError
	if got := zero.Error(); got != "http error" {
		t.Fatalf("zero Error() = %q, want %q", got, "http error")
	}
	if zero.Unwrap() != nil {
		t.Fatalf("zero Unwrap() = %v, want nil", zero.Unwrap())
	}

	tests := []struct {
		name string
		err  HTTPError
		want string
	}{
		{
			name: "full fields",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 400,
				Code:       "unsupported_parameter",
				Param:      "temperature",
				Type:       "invalid_request_error",
				Message:    "Unsupported parameter: 'temperature'",
				Body:       []byte(`{"error":{"secret":"Bearer sk-secret-123"}}`),
			},
			want: "openai: HTTP 400 unsupported_parameter: Unsupported parameter: 'temperature'",
		},
		{
			name: "message without code",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 429,
				Message:    "Rate limit reached",
				RetryAfter: "2",
			},
			want: "openai: HTTP 429 Rate limit reached",
		},
		{
			name: "code without message",
			err: HTTPError{
				Provider:   "openai_resp",
				StatusCode: 400,
				Code:       "invalid_value",
			},
			want: "openai_resp: HTTP 400 invalid_value",
		},
		{
			name: "non-json status only",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 502,
				Body:       []byte("<html>502 Bad Gateway Authorization: Bearer sk-live-secret</html>"),
			},
			want: "openai: HTTP 502",
		},
		{
			name: "status without provider",
			err: HTTPError{
				StatusCode: 500,
				Message:    "Internal failure",
			},
			want: "HTTP 500 Internal failure",
		},
		{
			name: "mid-stream status zero with code and message",
			err: HTTPError{
				Provider: "openai_resp",
				Code:     "server_error",
				Message:  "Overloaded",
			},
			want: "openai_resp: server_error: Overloaded",
		},
		{
			name: "mid-stream status zero provider only",
			err: HTTPError{
				Provider: "openai_resp",
			},
			want: "openai_resp: http error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.err.Error()
			if got != tc.want {
				t.Fatalf("Error() = %q, want %q", got, tc.want)
			}
			for _, secret := range []string{"sk-secret-123", "sk-live-secret", "Authorization", "<html>"} {
				if strings.Contains(got, secret) {
					t.Fatalf("Error() leaked body/credential %q: %q", secret, got)
				}
			}
		})
	}
}

func TestHTTPErrorUnwrapChain(t *testing.T) {
	cause := fmt.Errorf("request failed: %w", context.DeadlineExceeded)
	httpErr := &HTTPError{
		Provider:   "openai",
		StatusCode: 504,
		Message:    "gateway timeout",
		Err:        cause,
	}
	wrapped := fmt.Errorf("chat call: %w", httpErr)

	var target *HTTPError
	if !errors.As(wrapped, &target) {
		t.Fatalf("errors.As(*HTTPError) failed on %v", wrapped)
	}
	if target.Provider != "openai" || target.StatusCode != 504 {
		t.Fatalf("unexpected HTTPError: %+v", target)
	}
	if !errors.Is(wrapped, cause) || !errors.Is(wrapped, context.DeadlineExceeded) {
		t.Fatalf("errors.Is failed through Unwrap chain: %v", wrapped)
	}
}

func TestHTTPErrorRedactsCredentialsInMessageAndCodeWithoutMutatingFields(t *testing.T) {
	tests := []struct {
		name      string
		err       HTTPError
		forbidden []string
		wantExact string
	}{
		{
			name: "authorization bearer in message",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 401,
				Code:       "invalid_api_key",
				Message:    "Gateway rejected header aUtHoRiZaTiOn: bEaReR sk-live-secret-98765",
			},
			forbidden: []string{"sk-live-secret-98765", "bEaReR", "aUtHoRiZaTiOn"},
			wantExact: "openai: HTTP 401 invalid_api_key: Gateway rejected header [redacted]",
		},
		{
			name: "standalone sk key and bearer in message",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 401,
				Message:    "Incorrect API key provided: sk-proj-AbCdEf123456_xyz. Also rejected Bearer oauth-tok-555",
			},
			forbidden: []string{"sk-proj-AbCdEf123456_xyz", "oauth-tok-555", "Bearer"},
		},
		{
			name: "assignments in message",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 403,
				Message:    `upstream failed: api_key=raw_key_111, apikey: "raw_key_222", token=tok_333, password=pass_444, "secret": "sec_555", custom_api_key=pref_666`,
			},
			forbidden: []string{"raw_key_111", "raw_key_222", "tok_333", "pass_444", "sec_555", "pref_666"},
		},
		{
			name: "url userinfo basic auth jwt and unterminated quote in message",
			err: HTTPError{
				Provider:   "openai_resp",
				StatusCode: 502,
				Message:    `dial https://svc:url_pass_777@proxy.internal/v1 with Proxy-Authorization: Basic dXNlcjpwYXNz jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.sig_888 {"password": "unterminated_pass_999`,
			},
			forbidden: []string{"url_pass_777", "dXNlcjpwYXNz", "eyJhbGciOiJIUzI1NiJ9", "sig_888", "unterminated_pass_999"},
		},
		{
			name: "secrets echoed in code",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 401,
				Code:       "rejected_Bearer sk-code-secret-321 api_key=code_assign_654",
				Message:    "Authentication failed",
			},
			forbidden: []string{"sk-code-secret-321", "code_assign_654", "Bearer"},
		},
		{
			name: "secret split across code and message",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 401,
				Code:       "api_key",
				Message:    "split_raw_secret_value",
			},
			forbidden: []string{"split_raw_secret_value"},
			wantExact: "openai: HTTP 401 [redacted]",
		},
		{
			name: "ordinary parameter and token-limit messages stay intact",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 400,
				Code:       "invalid_api_key",
				Message:    "Unsupported parameter: 'max_completion_tokens' exceeds 128000 tokens; task-submission mask-based Basic authentication is required",
			},
			wantExact: "openai: HTTP 400 invalid_api_key: Unsupported parameter: 'max_completion_tokens' exceeds 128000 tokens; task-submission mask-based Basic authentication is required",
		},
		{
			name: "invalid_authorization code without echoed credential stays intact",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 401,
				Code:       "invalid_authorization",
				Message:    "Header missing",
			},
			wantExact: "openai: HTTP 401 invalid_authorization: Header missing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origCode := tc.err.Code
			origMsg := tc.err.Message

			got := tc.err.Error()
			if tc.wantExact != "" && got != tc.wantExact {
				t.Fatalf("Error() = %q, want %q", got, tc.wantExact)
			}
			for _, secret := range tc.forbidden {
				if strings.Contains(got, secret) {
					t.Fatalf("Error() leaked %q in %q", secret, got)
				}
			}
			if tc.err.Code != origCode || tc.err.Message != origMsg {
				t.Fatalf("Error() mutated HTTPError fields: got Code=%q Message=%q", tc.err.Code, tc.err.Message)
			}
		})
	}
}

func TestHTTPErrorBoundsOversizedMessageAndCodeOnRuneBoundaries(t *testing.T) {
	t.Run("oversized multibyte message", func(t *testing.T) {
		longMsg := "参数错误：" + strings.Repeat("超长错误信息🙂", 400) + "-TAIL_MARKER"
		err := &HTTPError{
			Provider:   "openai",
			StatusCode: 400,
			Code:       "invalid_request",
			Param:      "temperature",
			Message:    longMsg,
		}
		got := err.Error()
		if !utf8.ValidString(got) {
			t.Fatalf("Error() produced invalid UTF-8: %q", got)
		}
		if strings.Contains(got, "TAIL_MARKER") {
			t.Fatalf("Error() did not truncate oversized Message: len=%d", len(got))
		}
		if !strings.HasPrefix(got, "openai: HTTP 400 invalid_request: 参数错误：") || !strings.HasSuffix(got, "...") {
			t.Fatalf("unexpected truncated Error() format: %q", got)
		}
		const wantHead = "openai: HTTP 400 "
		detail := strings.TrimPrefix(got, wantHead)
		if runes := utf8.RuneCountInString(detail); runes != maxHTTPErrorDetailRunes {
			t.Fatalf("detail rune count = %d, want %d", runes, maxHTTPErrorDetailRunes)
		}
		if err.Message != longMsg || err.Param != "temperature" || err.Code != "invalid_request" {
			t.Fatalf("structured fields changed after Error()")
		}
	})

	t.Run("oversized code does not hide message or exceed cap", func(t *testing.T) {
		longCode := "code_" + strings.Repeat("界", 300) + "_CODE_TAIL"
		err := &HTTPError{
			Provider:   "openai_resp",
			StatusCode: 400,
			Code:       longCode,
			Message:    "Unsupported parameter: 'top_k'",
		}
		got := err.Error()
		if !utf8.ValidString(got) {
			t.Fatalf("Error() produced invalid UTF-8: %q", got)
		}
		if strings.Contains(got, "CODE_TAIL") {
			t.Fatalf("Error() did not truncate oversized Code: %q", got)
		}
		if !strings.Contains(got, "Unsupported parameter: 'top_k'") {
			t.Fatalf("oversized Code hid Message in Error(): %q", got)
		}
		if runes := utf8.RuneCountInString(got); runes > maxHTTPErrorProviderRunes+maxHTTPErrorDetailRunes+16 {
			t.Fatalf("Error() rune count = %d exceeds bound", runes)
		}
		if err.Code != longCode {
			t.Fatalf("Code field mutated after Error()")
		}
	})

	t.Run("secret near truncation boundary is redacted before truncation", func(t *testing.T) {
		prefix := strings.Repeat("x", maxHTTPErrorDetailRunes-12)
		origMsg := prefix + " Bearer sk-boundary-secret-token-123456"
		err := &HTTPError{
			Provider:   "openai",
			StatusCode: 500,
			Message:    origMsg,
		}
		got := err.Error()
		for _, forbidden := range []string{"sk-boundary", "Bearer", "secret-token"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("Error() leaked boundary credential fragment %q: %q", forbidden, got)
			}
		}
		if err.Message != origMsg {
			t.Fatalf("Message field mutated")
		}
	})
}
