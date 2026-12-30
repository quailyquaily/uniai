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
	"sync"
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

var (
	errCrossOriginRedirect    = errors.New("bedrock redirect must stay on the configured origin")
	errEmptyStaticCredentials = errors.New("bedrock: static credentials are empty")
)

type redirectError struct {
	err error
}

func (e *redirectError) Error() string {
	return e.err.Error()
}

func (e *redirectError) Unwrap() error {
	return e.err
}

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

// resolveHTTPClient returns a shallow clone of p.httpClient when configured, or
// a default client with Timeout=0 (matching the AWS SDK default where context
// deadlines govern total duration so long streams are not cut off at 120s).
// Same-origin redirects are re-signed for their final URL, method, headers, and
// payload hash; cross-origin or unverifiable redirects are rejected.
func (p *Provider) resolveHTTPClient(origin *url.URL, payloadHash string) *http.Client {
	var client http.Client
	var policy func(*http.Request, []*http.Request) error
	if p.httpClient != nil {
		client = *p.httpClient
		policy = p.httpClient.CheckRedirect
	}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL == nil || origin == nil ||
			!strings.EqualFold(next.URL.Scheme, origin.Scheme) ||
			!strings.EqualFold(next.URL.Host, origin.Host) ||
			next.URL.User != nil {
			return &redirectError{err: errCrossOriginRedirect}
		}
		if policy != nil {
			if err := policy(next, via); err != nil {
				if errors.Is(err, http.ErrUseLastResponse) {
					return http.ErrUseLastResponse
				}
				return &redirectError{err: err}
			}
		} else if len(via) >= 10 {
			return &redirectError{err: fmt.Errorf("stopped after 10 redirects")}
		}

		hopHash := payloadHash
		if next.Body == nil {
			if next.ContentLength > 0 {
				return &redirectError{err: fmt.Errorf("bedrock redirect dropped request body")}
			}
			hopHash = sha256Hex(nil)
		} else if len(via) > 0 && next.ContentLength != via[0].ContentLength {
			return &redirectError{err: fmt.Errorf("bedrock redirect altered request body length")}
		}
		signRequest(next, hopHash, p.creds, p.region, p.nowUTC())
		return nil
	}
	return &client
}

func (p *Provider) doSignedPost(ctx context.Context, operation string, body []byte, opHeaders map[string]string) (*http.Response, error) {
	var out *http.Response
	err := p.doSignedPostWithCallback(ctx, operation, body, opHeaders, func(resp *http.Response) (bool, error) {
		out = resp
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *Provider) doSignedPostWithCallback(
	ctx context.Context,
	operation string,
	body []byte,
	opHeaders map[string]string,
	handle2xx func(*http.Response) (retryable bool, err error),
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	targetURL, err := buildBedrockURL(p.region, p.modelArn, operation)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.creds.accessKey) == "" || strings.TrimSpace(p.creds.secretKey) == "" {
		return errEmptyStaticCredentials
	}

	payloadHash := sha256Hex(body)
	client := p.resolveHTTPClient(targetURL, payloadHash)
	attempts := p.maxAttempts()

	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		uCopy := *targetURL
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uCopy.String(), bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.URL = &uCopy

		httputil.ApplyHeaders(req.Header, p.headers)
		for k, v := range opHeaders {
			if v == "" {
				req.Header.Del(k)
			} else {
				req.Header.Set(k, v)
			}
		}

		now := p.nowUTC()
		signRequest(req, payloadHash, p.creds, p.region, now)

		resp, err := client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(err, ctxErr) {
					return err
				}
				return ctxErr
			}
			var redirErr *redirectError
			if errors.As(err, &redirErr) {
				return err
			}
			if attempt < attempts {
				if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, nil, now)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return err
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			retryable, handleErr := handle2xx(resp)
			if handleErr == nil {
				return nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(handleErr, ctxErr) {
					return handleErr
				}
				return ctxErr
			}
			if retryable && attempt < attempts {
				if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, nil, now)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return handleErr
		}

		errBody, readErr := readAndCloseBoundedBody(ctx, resp.Body, maxErrorBodyBytes)
		if ctxErr := ctx.Err(); ctxErr != nil {
			if readErr != nil && errors.Is(readErr, ctxErr) {
				return readErr
			}
			return ctxErr
		}
		apiErr := parseBedrockHTTPError(resp.StatusCode, resp.Header, errBody)

		if isRetryableStatus(resp.StatusCode) && attempt < attempts {
			if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, resp.Header, now)); sleepErr != nil {
				return sleepErr
			}
			continue
		}
		return apiErr
	}

	return fmt.Errorf("bedrock request exhausted %d attempts", attempts)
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

func readAndCloseBoundedBody(ctx context.Context, body io.ReadCloser, limit int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	closeOnce := sync.OnceFunc(func() {
		_ = body.Close()
	})
	defer closeOnce()
	if ctx != nil {
		stop := context.AfterFunc(ctx, closeOnce)
		defer stop()
	}
	data, err := io.ReadAll(io.LimitReader(body, limit))
	if err != nil {
		return data, err
	}
	_, err = io.Copy(io.Discard, io.LimitReader(body, limit))
	return data, err
}

func readBodyWithContext(ctx context.Context, body io.ReadCloser) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	closeOnce := sync.OnceFunc(func() {
		_ = body.Close()
	})
	defer closeOnce()
	if ctx != nil {
		stop := context.AfterFunc(ctx, closeOnce)
		defer stop()
	}
	data, err := httputil.ReadBody(body)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			return nil, ctxErr
		}
		return nil, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return data, nil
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
