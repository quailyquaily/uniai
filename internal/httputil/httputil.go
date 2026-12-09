package httputil

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	DefaultTimeout      = 120 * time.Second
	MaxResponseBodySize = 100 * 1024 * 1024 // 100 MB
)

// DefaultClient is a shared http.Client with a reasonable timeout.
var DefaultClient = &http.Client{
	Timeout: DefaultTimeout,
}

// ClientForContext returns a client that won't impose a shorter timeout than
// the caller's context deadline. When the caller already set a deadline, rely
// on context cancellation instead of http.Client.Timeout.
func ClientForContext(ctx context.Context) *http.Client {
	if ctx == nil {
		return DefaultClient
	}
	if _, ok := ctx.Deadline(); !ok {
		return DefaultClient
	}
	client := *DefaultClient
	client.Timeout = 0
	return &client
}

// ReadBody reads a response body with a size limit to prevent memory exhaustion.
// Returns an error if the body exceeds MaxResponseBodySize.
func ReadBody(body io.ReadCloser) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, MaxResponseBodySize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxResponseBodySize {
		return nil, fmt.Errorf("response body exceeds %d bytes limit", MaxResponseBodySize)
	}
	return data, nil
}

// DoStream sends a request whose response body is consumed incrementally.
// http.Client.Timeout also covers reading the body, so it would end a healthy
// stream once the total exceeds the timeout. Here the client's timeout bounds
// only the wait for response headers; after that the request context alone
// decides how long the stream may run.
func DoStream(client *http.Client, req *http.Request) (*http.Response, error) {
	if client == nil {
		client = DefaultClient
	}
	if client.Timeout <= 0 {
		return client.Do(req)
	}
	headerTimeout := client.Timeout
	streamClient := *client
	streamClient.Timeout = 0

	ctx, cancel := context.WithCancel(req.Context())
	timer := time.AfterFunc(headerTimeout, cancel)
	resp, err := streamClient.Do(req.WithContext(ctx))
	timedOut := !timer.Stop()
	if err != nil {
		cancel()
		if timedOut && req.Context().Err() == nil {
			return nil, fmt.Errorf("no response headers within %s: %w", headerTimeout, err)
		}
		return nil, err
	}
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}
