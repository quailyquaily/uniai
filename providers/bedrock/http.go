package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	defaultBedrockRegion      = "us-east-1"
	defaultBedrockMaxAttempts = 3
	defaultBaseRetryDelay     = 50 * time.Millisecond
	maxRetryDelay             = 10 * time.Second
	maxErrorBodyBytes         = 64 * 1024
	maxErrorMessageBytes      = 4096
)

var errCrossOriginRedirect = errors.New("bedrock redirect must stay on the configured origin")

type bedrockAPIError struct {
	statusCode int
	code       string
	message    string
}

func (e *bedrockAPIError) Error() string {
	if e == nil {
		return "bedrock api error"
	}
	if e.statusCode > 0 {
		switch {
		case e.code != "" && e.message != "":
			return fmt.Sprintf("bedrock api error (status %d, %s): %s", e.statusCode, e.code, e.message)
		case e.code != "":
			return fmt.Sprintf("bedrock api error (status %d, %s)", e.statusCode, e.code)
		case e.message != "":
			return fmt.Sprintf("bedrock api error (status %d): %s", e.statusCode, e.message)
		default:
			return fmt.Sprintf("bedrock api error (status %d)", e.statusCode)
		}
	}
	switch {
	case e.code != "" && e.message != "":
		return fmt.Sprintf("bedrock stream exception (%s): %s", e.code, e.message)
	case e.code != "":
		return fmt.Sprintf("bedrock stream exception (%s)", e.code)
	case e.message != "":
		return fmt.Sprintf("bedrock stream exception: %s", e.message)
	default:
		return "bedrock stream exception"
	}
}

func (p *Provider) nowUTC() time.Time {
	if p.now != nil {
		return p.now().UTC()
	}
	return time.Now().UTC()
}

func (p *Provider) maxAttempts() int {
	if p.maxRetries == nil {
		return defaultBedrockMaxAttempts
	}
	if *p.maxRetries <= 0 {
		return 1
	}
	return *p.maxRetries + 1
}

func (p *Provider) resolveHTTPClient(ctx context.Context, origin *url.URL) *http.Client {
	baseClient := httputil.ResolveClient(ctx, p.httpClient)
	client := *baseClient
	policy := baseClient.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL == nil || origin == nil ||
			!strings.EqualFold(next.URL.Scheme, origin.Scheme) ||
			!strings.EqualFold(next.URL.Host, origin.Host) ||
			next.URL.User != nil {
			return errCrossOriginRedirect
		}
		if policy != nil {
			return policy(next, via)
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return nil
	}
	return &client
}

func (p *Provider) doSignedPost(ctx context.Context, operation string, body []byte, opHeaders map[string]string) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetURL, err := buildBedrockURL(p.region, p.modelArn, operation)
	if err != nil {
		return nil, err
	}

	payloadHash := sha256Hex(body)
	client := p.resolveHTTPClient(ctx, targetURL)
	attempts := p.maxAttempts()

	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		uCopy := *targetURL
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uCopy.String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.URL = &uCopy

		for k, v := range opHeaders {
			req.Header.Set(k, v)
		}
		httputil.ApplyHeaders(req.Header, p.headers)

		now := p.nowUTC()
		signRequest(req, payloadHash, p.creds, p.region, now)

		resp, err := client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(err, ctxErr) {
					return nil, err
				}
				return nil, ctxErr
			}
			if errors.Is(err, errCrossOriginRedirect) {
				return nil, err
			}
			if attempt < attempts {
				if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, nil, now)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}

		errBody := readAndCloseBoundedBody(resp.Body, maxErrorBodyBytes)
		apiErr := parseBedrockHTTPError(resp.StatusCode, resp.Header, errBody)

		if isRetryableStatus(resp.StatusCode) && attempt < attempts {
			if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, resp.Header, now)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		return nil, apiErr
	}

	return nil, fmt.Errorf("bedrock request exhausted %d attempts", attempts)
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= 500 && status <= 599)
}

func (p *Provider) retryDelay(attempt int, header http.Header, now time.Time) time.Duration {
	if d, ok := parseRetryAfterHeaders(header, now); ok {
		return d
	}
	base := p.baseRetryDelay
	if base <= 0 {
		base = defaultBaseRetryDelay
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	} else if shift > 8 {
		shift = 8
	}
	d := base << shift
	if d > maxRetryDelay {
		d = maxRetryDelay
	}
	return d
}

func parseRetryAfterHeaders(header http.Header, now time.Time) (time.Duration, bool) {
	if len(header) == 0 {
		return 0, false
	}
	if rawMs := strings.TrimSpace(header.Get("Retry-After-Ms")); rawMs != "" {
		if ms, err := strconv.ParseFloat(rawMs, 64); err == nil && !math.IsNaN(ms) && ms >= 0 {
			return clampRetryDelay(time.Duration(ms * float64(time.Millisecond))), true
		}
	}
	if rawSec := strings.TrimSpace(header.Get("Retry-After")); rawSec != "" {
		if sec, err := strconv.ParseFloat(rawSec, 64); err == nil && !math.IsNaN(sec) && sec >= 0 {
			return clampRetryDelay(time.Duration(sec * float64(time.Second))), true
		}
		if t, err := http.ParseTime(rawSec); err == nil {
			return clampRetryDelay(t.Sub(now)), true
		}
	}
	return 0, false
}

func clampRetryDelay(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if d > maxRetryDelay {
		return maxRetryDelay
	}
	return d
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func readAndCloseBoundedBody(body io.ReadCloser, limit int64) []byte {
	if body == nil {
		return nil
	}
	defer body.Close()
	data, _ := io.ReadAll(io.LimitReader(body, limit))
	_, _ = io.Copy(io.Discard, io.LimitReader(body, limit))
	return data
}

func parseBedrockHTTPError(statusCode int, header http.Header, body []byte) *bedrockAPIError {
	code := sanitizeAWSErrorCode(header.Get("X-Amzn-ErrorType"))
	jsonCode, message := extractErrorCodeAndMessage(body)
	if code == "" && jsonCode != "" {
		code = jsonCode
	}
	return &bedrockAPIError{
		statusCode: statusCode,
		code:       code,
		message:    message,
	}
}

func sanitizeAWSErrorCode(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '#'); i >= 0 {
		s = s[i+1:]
	}
	return boundErrorText(s)
}

func extractErrorCodeAndMessage(body []byte) (code, message string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", ""
	}

	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &parsed); err == nil && len(parsed) > 0 {
		for _, codeKey := range []string{"__type", "code", "Code"} {
			if raw, ok := parsed[codeKey]; ok {
				var s string
				if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
					code = sanitizeAWSErrorCode(s)
					break
				}
			}
		}
		for _, msgKey := range []string{"message", "Message"} {
			if raw, ok := parsed[msgKey]; ok {
				var s string
				if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
					return code, boundErrorText(s)
				}
			}
		}
		if rawErr, ok := parsed["error"]; ok {
			var errStr string
			if json.Unmarshal(rawErr, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				return code, boundErrorText(errStr)
			}
			var errObj struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			if json.Unmarshal(rawErr, &errObj) == nil {
				if code == "" && errObj.Code != "" {
					code = sanitizeAWSErrorCode(errObj.Code)
				}
				if strings.TrimSpace(errObj.Message) != "" {
					return code, boundErrorText(errObj.Message)
				}
			}
		}
	}

	return code, boundErrorText(string(trimmed))
}

func boundErrorText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxErrorMessageBytes {
		return s
	}
	s = s[:maxErrorMessageBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "..."
}
