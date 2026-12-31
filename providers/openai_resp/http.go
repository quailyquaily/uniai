package openairesp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/apibase"
	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	providerName                 = "openai_resp"
	defaultMaxAttempts           = 3 // nil MaxRetries -> 2 retries (3 attempts), matching SDK default
	defaultBaseRetryDelay        = 500 * time.Millisecond
	maxBackoffDelay              = 8 * time.Second
	defaultResponseHeaderTimeout = 10 * time.Minute
)

var errCrossOriginRedirect = errors.New("openai responses redirect must stay on the configured origin")

type noRetryRedirectError struct {
	err error
}

func (e *noRetryRedirectError) Error() string { return e.err.Error() }
func (e *noRetryRedirectError) Unwrap() error { return e.err }

func resolveBaseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = apibase.OpenAIDefault
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid openai base url: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("invalid openai base url")
	}
	if u.Path != "" && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	if u.RawPath != "" && !strings.HasSuffix(u.RawPath, "/") {
		u.RawPath += "/"
	}
	return u, nil
}

func (p *Provider) endpointURL(endpoint string) (*url.URL, error) {
	if p.baseURL == nil {
		return nil, fmt.Errorf("openai base url is not configured")
	}
	return p.baseURL.Parse(strings.TrimLeft(endpoint, "/"))
}

func (p *Provider) maxAttempts() int {
	if p.maxRetries == nil {
		return defaultMaxAttempts
	}
	if *p.maxRetries <= 0 {
		return 1
	}
	return *p.maxRetries + 1
}

var (
	sharedDefaultMu     sync.Mutex
	sharedDefaultBase   *http.Transport
	sharedDefaultClient *http.Client
)

func (p *Provider) effectiveResponseHeaderTimeout() time.Duration {
	if p.responseHeaderTimeout > 0 {
		return p.responseHeaderTimeout
	}
	return defaultResponseHeaderTimeout
}

// newDefaultHTTPClient mirrors the base OpenAI Go SDK default HTTP client:
// Timeout is 0 (leaving body and stream reads unbounded unless governed by
// ctx), and when base is a plain *http.Transport it is cloned with a
// response-header timeout so stalled connections fail instead of waiting
// indefinitely for headers. Wrapped RoundTrippers are preserved as-is.
func newDefaultHTTPClient(base http.RoundTripper, headerTimeout time.Duration) *http.Client {
	if t, ok := base.(*http.Transport); ok && t != nil {
		cloned := t.Clone()
		cloned.ResponseHeaderTimeout = headerTimeout
		return &http.Client{Transport: cloned}
	}
	return &http.Client{Transport: base}
}

func sharedDefaultHTTPClient(t *http.Transport) *http.Client {
	sharedDefaultMu.Lock()
	defer sharedDefaultMu.Unlock()
	if sharedDefaultClient != nil && sharedDefaultBase == t {
		return sharedDefaultClient
	}
	client := newDefaultHTTPClient(t, defaultResponseHeaderTimeout)
	sharedDefaultBase = t
	sharedDefaultClient = client
	return client
}

func (p *Provider) defaultHTTPClient() *http.Client {
	current := http.DefaultTransport
	headerTimeout := p.effectiveResponseHeaderTimeout()
	t, ok := current.(*http.Transport)
	if !ok || t == nil {
		return newDefaultHTTPClient(current, headerTimeout)
	}
	if headerTimeout == defaultResponseHeaderTimeout {
		return sharedDefaultHTTPClient(t)
	}
	p.defaultClientMu.Lock()
	defer p.defaultClientMu.Unlock()
	if p.defaultClient != nil && p.defaultBase == t && p.defaultHeaderTimeout == headerTimeout {
		return p.defaultClient
	}
	client := newDefaultHTTPClient(t, headerTimeout)
	p.defaultBase = t
	p.defaultHeaderTimeout = headerTimeout
	p.defaultClient = client
	return client
}

func (p *Provider) baseHTTPClient() *http.Client {
	if p.httpClient != nil {
		return p.httpClient
	}
	return p.defaultHTTPClient()
}

func (p *Provider) httpClientForRequest(origin *url.URL) *http.Client {
	base := p.baseHTTPClient()
	client := *base
	policy := base.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL == nil || origin == nil ||
			!strings.EqualFold(next.URL.Scheme, origin.Scheme) ||
			!strings.EqualFold(next.URL.Host, origin.Host) ||
			next.URL.User != nil {
			return &noRetryRedirectError{err: errCrossOriginRedirect}
		}
		if policy != nil {
			if err := policy(next, via); err != nil {
				if errors.Is(err, http.ErrUseLastResponse) {
					return http.ErrUseLastResponse
				}
				return &noRetryRedirectError{err: err}
			}
			return nil
		}
		if len(via) >= 10 {
			return &noRetryRedirectError{err: errors.New("stopped after 10 redirects")}
		}
		return nil
	}
	return &client
}

// doPost marshals payload once and sends a POST request to endpoint with
// replayable body bytes. On 2xx it returns the open *http.Response so the
// caller can inspect Content-Type and read JSON or SSE. On non-2xx it reads and
// closes the body and returns *chat.HTTPError.
func (p *Provider) doPost(
	ctx context.Context,
	endpoint string,
	payload any,
	perReqHeaders map[string]string,
	streaming bool,
	attempts int,
) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetURL, err := p.endpointURL(endpoint)
	if err != nil {
		return nil, err
	}
	body, err := marshalJSONNoEscape(payload)
	if err != nil {
		return nil, err
	}
	if attempts <= 0 {
		attempts = 1
	}

	client := p.httpClientForRequest(targetURL)
	if p.onRequestClient != nil {
		p.onRequestClient(client)
	}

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
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}

		req.Header.Set("Content-Type", "application/json")
		if streaming {
			req.Header.Set("Accept", "text/event-stream")
		} else {
			req.Header.Set("Accept", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
		httputil.ApplyHeaders(req.Header, p.headers)
		httputil.ApplyHeaders(req.Header, perReqHeaders)

		resp, err := client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(err, ctxErr) {
					return nil, err
				}
				return nil, ctxErr
			}
			var redirErr *noRetryRedirectError
			if errors.As(err, &redirErr) {
				return nil, err
			}
			if attempt < attempts {
				if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, nil)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}

		errBody, readErr := readAndCloseBoundedBody(ctx, resp.Body, chat.MaxHTTPErrorBodyBytes)
		if ctxErr := ctx.Err(); ctxErr != nil {
			if readErr != nil && errors.Is(readErr, ctxErr) {
				return nil, readErr
			}
			return nil, ctxErr
		}

		httpErr := parseResponsesHTTPError(resp.StatusCode, resp.Header, errBody)
		if shouldRetryResponse(resp.StatusCode, resp.Header) && attempt < attempts {
			if sleepErr := sleepWithContext(ctx, p.retryDelay(attempt, resp.Header)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		return nil, httpErr
	}

	return nil, fmt.Errorf("openai responses request exhausted %d attempts", attempts)
}

func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

func shouldRetryResponse(status int, header http.Header) bool {
	if len(header) > 0 {
		switch strings.ToLower(strings.TrimSpace(header.Get("x-should-retry"))) {
		case "true":
			return true
		case "false":
			return false
		}
	}
	return status == http.StatusRequestTimeout ||
		status == http.StatusConflict ||
		status == http.StatusTooManyRequests ||
		status >= http.StatusInternalServerError
}

func (p *Provider) retryDelay(attempt int, header http.Header) time.Duration {
	if d, ok := parseRetryAfterDuration(header); ok {
		if d < 0 {
			return 0
		}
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
	delay := base << shift
	if delay > maxBackoffDelay {
		delay = maxBackoffDelay
	}
	if quarter := int64(delay / 4); quarter > 0 {
		delay -= time.Duration(rand.Int64N(quarter))
	}
	return delay
}

func parseRetryAfterDuration(header http.Header) (time.Duration, bool) {
	if len(header) == 0 {
		return 0, false
	}
	if rawMs := strings.TrimSpace(header.Get("Retry-After-Ms")); rawMs != "" {
		if ms, err := strconv.ParseFloat(rawMs, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
			return max(0, time.Duration(ms*float64(time.Millisecond))), true
		}
	}
	if rawSec := strings.TrimSpace(header.Get("Retry-After")); rawSec != "" {
		if sec, err := strconv.ParseFloat(rawSec, 64); err == nil && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
			return max(0, time.Duration(sec*float64(time.Second))), true
		}
		if t, err := http.ParseTime(rawSec); err == nil {
			return max(0, time.Until(t)), true
		}
	}
	return 0, false
}

func extractRetryAfterHeader(header http.Header) string {
	if len(header) == 0 {
		return ""
	}
	if retryAfter := strings.TrimSpace(header.Get("Retry-After")); retryAfter != "" {
		return retryAfter
	}
	if retryAfterMs := strings.TrimSpace(header.Get("Retry-After-Ms")); retryAfterMs != "" {
		if _, err := time.ParseDuration(retryAfterMs + "ms"); err == nil {
			return retryAfterMs + "ms"
		}
		if ms, err := strconv.ParseFloat(retryAfterMs, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
			return time.Duration(ms * float64(time.Millisecond)).String()
		}
		return retryAfterMs
	}
	return ""
}

func parseResponsesHTTPError(statusCode int, header http.Header, body []byte) *chat.HTTPError {
	httpErr := &chat.HTTPError{
		Provider:   providerName,
		StatusCode: statusCode,
		RetryAfter: extractRetryAfterHeader(header),
	}
	if len(body) > 0 {
		limit := min(len(body), chat.MaxHTTPErrorBodyBytes)
		httpErr.Body = make([]byte, limit)
		copy(httpErr.Body, body[:limit])
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return httpErr
	}

	type errorFields struct {
		Code    flexString `json:"code"`
		Param   flexString `json:"param"`
		Type    flexString `json:"type"`
		Message string     `json:"message"`
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return httpErr
	}

	if rawErr, ok := root["error"]; ok {
		rawErrTrimmed := bytes.TrimSpace(rawErr)
		if len(rawErrTrimmed) > 0 {
			switch rawErrTrimmed[0] {
			case '{':
				var env errorFields
				if json.Unmarshal(rawErrTrimmed, &env) == nil {
					httpErr.Code = string(env.Code)
					httpErr.Param = string(env.Param)
					httpErr.Type = string(env.Type)
					httpErr.Message = env.Message
				}
			case '"':
				var msg string
				if json.Unmarshal(rawErrTrimmed, &msg) == nil {
					httpErr.Message = msg
				}
			}
		}
	}

	if httpErr.Code == "" && httpErr.Param == "" && httpErr.Type == "" && httpErr.Message == "" {
		var flat errorFields
		if json.Unmarshal(trimmed, &flat) == nil {
			httpErr.Code = string(flat.Code)
			httpErr.Param = string(flat.Param)
			httpErr.Type = string(flat.Type)
			httpErr.Message = flat.Message
		}
	}
	return httpErr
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

func isEventStreamContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}
