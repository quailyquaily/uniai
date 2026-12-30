package oaicompat

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	openai "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
)

// WrapHTTPError maps an OpenAI SDK HTTP error (*openai.Error) in err's chain
// to *chat.HTTPError while keeping err reachable via Unwrap so existing
// errors.As(*openai.Error) and errors.Is callers continue to work.
//
// Mapping is idempotent: if err already matches *chat.HTTPError, or does not
// match *openai.Error (for example context cancellation, transport failures,
// or local validation errors), err is returned unchanged.
//
// Body prefers sdkErr.RawJSON() so mapping does not depend on re-reading a
// possibly drained Response.Body. Because openai-go populates RawJSON() from
// the unwrapped top-level "error" JSON field and leaves RawJSON() empty on
// non-JSON or non-envelope error bodies, WrapHTTPError falls back to a bounded
// non-draining peek of sdkErr.Response.Body only when RawJSON() is empty.
// Stored Body bytes are copied and capped at chat.MaxHTTPErrorBodyBytes.
func WrapHTTPError(provider string, err error) error {
	if err == nil {
		return nil
	}
	var existing *chat.HTTPError
	if errors.As(err, &existing) {
		return err
	}
	var sdkErr *openai.Error
	if !errors.As(err, &sdkErr) || sdkErr == nil {
		return err
	}

	statusCode := sdkErr.StatusCode
	if statusCode == 0 && sdkErr.Response != nil {
		statusCode = sdkErr.Response.StatusCode
	}

	return &chat.HTTPError{
		Provider:   provider,
		StatusCode: statusCode,
		Code:       sdkErr.Code,
		Param:      sdkErr.Param,
		Type:       sdkErr.Type,
		Message:    sdkErr.Message,
		Body:       extractSDKErrorBody(sdkErr),
		RetryAfter: extractRetryAfter(sdkErr.Response),
		Err:        err,
	}
}

func extractSDKErrorBody(sdkErr *openai.Error) []byte {
	if sdkErr == nil {
		return nil
	}
	if raw := sdkErr.RawJSON(); raw != "" {
		return boundedBytesCopy([]byte(raw), chat.MaxHTTPErrorBodyBytes)
	}
	if sdkErr.Response == nil || sdkErr.Response.Body == nil {
		return nil
	}
	origBody := sdkErr.Response.Body
	peek, _ := io.ReadAll(io.LimitReader(origBody, chat.MaxHTTPErrorBodyBytes))
	if len(peek) == 0 {
		return nil
	}
	sdkErr.Response.Body = &restoredReadCloser{
		Reader: io.MultiReader(bytes.NewReader(peek), origBody),
		Closer: origBody,
	}
	return boundedBytesCopy(peek, chat.MaxHTTPErrorBodyBytes)
}

type restoredReadCloser struct {
	io.Reader
	io.Closer
}

func boundedBytesCopy(src []byte, limit int) []byte {
	if len(src) == 0 || limit <= 0 {
		return nil
	}
	if len(src) > limit {
		src = src[:limit]
	}
	out := make([]byte, len(src))
	copy(out, src)
	return out
}

func extractRetryAfter(resp *http.Response) string {
	if resp == nil || resp.Header == nil {
		return ""
	}
	if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" {
		return retryAfter
	}
	if retryAfterMs := strings.TrimSpace(resp.Header.Get("Retry-After-Ms")); retryAfterMs != "" {
		if _, err := time.ParseDuration(retryAfterMs + "ms"); err == nil {
			return retryAfterMs + "ms"
		}
		if ms, err := strconv.ParseFloat(retryAfterMs, 64); err == nil {
			return time.Duration(ms * float64(time.Millisecond)).String()
		}
		return retryAfterMs
	}
	return ""
}
