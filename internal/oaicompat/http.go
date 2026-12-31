package oaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	// DefaultMaxRetries matches the vendor OpenAI SDK default of 2 retries
	// (3 total attempts) when Config.MaxRetries is nil.
	DefaultMaxRetries = 2

	defaultInitialRetryDelay = 500 * time.Millisecond
	defaultMaxRetryDelay     = 8 * time.Second
	maxParseErrorBodyBytes   = 2 * 1024 * 1024
	retryDrainBytes          = 4 * 1024
)

// Middleware intercepts individual HTTP attempts in Client.Do.
type Middleware func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error)

// Client sends OpenAI-compatible Chat Completions HTTP requests with
// SDK-compatible header precedence, default transport timeout, and retries.
type Client struct {
	EndpointURL *url.URL
	BaseURL     string
	Headers     http.Header
	HTTPClient  *http.Client
	MaxRetries  int
}

// DefaultHTTPClient returns an *http.Client matching the previous SDK default:
// http.DefaultTransport cloned with a 10-minute ResponseHeaderTimeout when it
// is a *http.Transport, and no overall Client.Timeout so long streams are
// governed by the caller's context.
func DefaultHTTPClient() *http.Client {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		cloned := t.Clone()
		cloned.ResponseHeaderTimeout = 10 * time.Minute
		return &http.Client{Transport: cloned}
	}
	return &http.Client{Transport: http.DefaultTransport}
}

// ResolveRetries returns DefaultMaxRetries when maxRetries is nil, or
// max(*maxRetries, 0) otherwise.
func ResolveRetries(maxRetries *int) int {
	if maxRetries == nil {
		return DefaultMaxRetries
	}
	return max(*maxRetries, 0)
}

// ResolveChatCompletionsURL resolves "chat/completions" against baseURL using
// RFC 3986 reference resolution with a trailing slash ensured on non-empty base
// paths, matching option.WithBaseURL semantics.
func ResolveChatCompletionsURL(baseURL string) (*url.URL, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse base url: %w", err)
	}
	if u.Path != "" && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	target, err := u.Parse("chat/completions")
	if err != nil {
		return nil, fmt.Errorf("resolve chat/completions url: %w", err)
	}
	return target, nil
}

func (c *Client) targetURL() (*url.URL, error) {
	if c == nil {
		return nil, fmt.Errorf("oaicompat client is nil")
	}
	if c.EndpointURL != nil {
		u := *c.EndpointURL
		return &u, nil
	}
	return ResolveChatCompletionsURL(c.BaseURL)
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return DefaultHTTPClient()
}

// PostJSON marshals payload as JSON and sends a POST request to the client's
// Chat Completions URL, retrying retryable transport errors and HTTP statuses
// before returning a 2xx *http.Response or a non-2xx *APIError.
func (c *Client) PostJSON(ctx context.Context, payload any, middlewares ...Middleware) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	target, err := c.targetURL()
	if err != nil {
		return nil, err
	}

	httpClient := c.httpClient()
	handler := httpClient.Do
	for i := len(middlewares) - 1; i >= 0; i-- {
		mw := middlewares[i]
		if mw == nil {
			continue
		}
		next := handler
		handler = func(req *http.Request) (*http.Response, error) {
			return mw(req, next)
		}
	}

	maxRetries := 0
	if c != nil && c.MaxRetries > 0 {
		maxRetries = c.MaxRetries
	}

	for retryCount := 0; retryCount <= maxRetries; retryCount++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		uCopy := *target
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
		req.Header.Set("Accept", "application/json")
		if c != nil {
			for k, vals := range c.Headers {
				req.Header[k] = slices.Clone(vals)
			}
		}

		resp, err := handler(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(err, ctxErr) {
					return nil, err
				}
				return nil, ctxErr
			}
			if retryCount < maxRetries {
				if sleepErr := sleepWithContext(ctx, computeRetryDelay(nil, retryCount)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}

		if retryCount < maxRetries && shouldRetryResponse(resp) {
			delay := computeRetryDelay(resp, retryCount)
			drainAndCloseOnRetry(ctx, resp.Body)
			if sleepErr := sleepWithContext(ctx, delay); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}

		apiErr, readErr := readAPIError(ctx, resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErr
	}

	return nil, fmt.Errorf("chat request exhausted %d attempts", maxRetries+1)
}

// ChatCompletion sends a non-streaming Chat Completions request and maps the
// response into *chat.Result, falling back to SSE accumulation if the upstream
// endpoint responds with Content-Type: text/event-stream.
func (c *Client) ChatCompletion(ctx context.Context, params ChatParams) (*chat.Result, string, error) {
	rawResp, err := c.PostJSON(ctx, params)
	if err != nil {
		return nil, "", err
	}
	if rawResp == nil || rawResp.Body == nil {
		return nil, "", fmt.Errorf("openai chat response is empty")
	}

	if IsEventStreamContentType(rawResp.Header.Get("Content-Type")) {
		result, err := chatStreamFromResponse(ctx, rawResp, false, nil)
		return result, "", err
	}

	data, err := readBodyWithContext(ctx, rawResp.Body)
	if err != nil {
		return nil, "", err
	}
	var resp ChatCompletion
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, string(data), err
	}
	result := ChatCompletionToResult(&resp)
	result.Raw = json.RawMessage(bytes.Clone(data))
	return result, string(data), nil
}

func shouldRetryResponse(resp *http.Response) bool {
	if resp == nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("x-should-retry"))) {
	case "true":
		return true
	case "false":
		return false
	}
	return resp.StatusCode == http.StatusRequestTimeout ||
		resp.StatusCode == http.StatusConflict ||
		resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode >= http.StatusInternalServerError
}

func computeRetryDelay(resp *http.Response, retryCount int) time.Duration {
	if d, ok := parseRetryAfterDelay(resp); ok {
		if d < 0 {
			return 0
		}
		return d
	}
	delay := time.Duration(float64(defaultInitialRetryDelay) * math.Pow(2, float64(retryCount)))
	if delay > defaultMaxRetryDelay {
		delay = defaultMaxRetryDelay
	}
	if quarter := int64(delay / 4); quarter > 0 {
		delay -= time.Duration(rand.Int64N(quarter))
	}
	return delay
}

func parseRetryAfterDelay(resp *http.Response) (time.Duration, bool) {
	if resp == nil || len(resp.Header) == 0 {
		return 0, false
	}
	if v := strings.TrimSpace(resp.Header.Get("Retry-After-Ms")); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
			return time.Duration(ms * float64(time.Millisecond)), true
		}
	}
	if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
		if sec, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
			return time.Duration(sec * float64(time.Second)), true
		}
		if t, err := http.ParseTime(v); err == nil {
			return time.Until(t), true
		}
	}
	return 0, false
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

func drainAndCloseOnRetry(ctx context.Context, body io.ReadCloser) {
	if body == nil {
		return
	}
	closeOnce := sync.OnceFunc(func() {
		_ = body.Close()
	})
	defer closeOnce()
	if ctx != nil {
		stop := context.AfterFunc(ctx, closeOnce)
		defer stop()
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, retryDrainBytes))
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
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
				return nil, ctxErr
			}
		}
		return nil, err
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	}
	return data, nil
}

func readAPIError(ctx context.Context, resp *http.Response) (*APIError, error) {
	var raw []byte
	if resp.Body != nil {
		closeOnce := sync.OnceFunc(func() {
			_ = resp.Body.Close()
		})
		defer closeOnce()
		if ctx != nil {
			stop := context.AfterFunc(ctx, closeOnce)
			defer stop()
		}
		var err error
		raw, err = io.ReadAll(io.LimitReader(resp.Body, maxParseErrorBodyBytes))
		if err != nil {
			if ctx != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					if errors.Is(err, ctxErr) {
						return nil, err
					}
					return nil, ctxErr
				}
			}
			return nil, err
		}
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
		}
	}
	return newAPIError(resp.StatusCode, resp.Header, raw), nil
}
