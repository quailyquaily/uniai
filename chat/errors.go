package chat

import (
	"fmt"
	"strings"
)

// MaxHTTPErrorBodyBytes caps the response body bytes stored on HTTPError.Body.
// Longer response bodies are truncated to a 64 KiB copy.
const MaxHTTPErrorBodyBytes = 64 * 1024

// HTTPError reports an HTTP or protocol error from a chat provider without
// requiring callers to import vendor SDK error types.
//
// Body holds a bounded (up to MaxHTTPErrorBodyBytes) copy of the upstream
// response detail for parameter recovery when available, and nil otherwise.
// Error never includes Body or credentials. During the SDK transition, Err
// preserves the underlying SDK error for errors.As and errors.Is callers.
type HTTPError struct {
	Provider   string
	StatusCode int
	Code       string
	Param      string
	Type       string
	Message    string
	Body       []byte // bounded response detail for parameter recovery; nil when unavailable
	RetryAfter string
	Err        error // original SDK error, via Unwrap
}

// Error formats the provider, HTTP status, code, and message without exposing
// Body or credentials. It is safe on a nil receiver or zero value.
func (e *HTTPError) Error() string {
	if e == nil {
		return "http error"
	}
	provider := strings.TrimSpace(e.Provider)
	code := strings.TrimSpace(e.Code)
	msg := strings.TrimSpace(e.Message)

	var detail string
	switch {
	case code != "" && msg != "":
		detail = code + ": " + msg
	case code != "":
		detail = code
	case msg != "":
		detail = msg
	}

	if e.StatusCode > 0 {
		head := fmt.Sprintf("HTTP %d", e.StatusCode)
		if provider != "" {
			head = fmt.Sprintf("%s: %s", provider, head)
		}
		if detail != "" {
			return head + " " + detail
		}
		return head
	}

	if provider != "" && detail != "" {
		return provider + ": " + detail
	}
	if provider != "" {
		return provider + ": http error"
	}
	if detail != "" {
		return detail
	}
	return "http error"
}

// Unwrap returns the underlying cause, preserving errors.As and errors.Is chains.
func (e *HTTPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
