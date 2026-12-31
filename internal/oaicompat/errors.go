package oaicompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/quailyquaily/uniai/chat"
)

// APIError represents a non-2xx HTTP response returned by an OpenAI-compatible
// endpoint over the native HTTP transport.
type APIError struct {
	StatusCode int
	Header     http.Header
	Code       string
	Param      string
	Type       string
	Message    string
	Body       []byte
}

// Error formats the HTTP error safely using chat.HTTPError's redaction and
// length bounds without exposing raw Body bytes.
func (e *APIError) Error() string {
	if e == nil {
		return "http error"
	}
	return (&chat.HTTPError{
		StatusCode: e.StatusCode,
		Code:       e.Code,
		Message:    e.Message,
	}).Error()
}

func newAPIError(statusCode int, header http.Header, rawBody []byte) *APIError {
	apiErr := &APIError{
		StatusCode: statusCode,
		Header:     header.Clone(),
	}
	if len(rawBody) == 0 {
		return apiErr
	}

	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err == nil {
		trimmedErr := bytes.TrimSpace(envelope.Error)
		if len(trimmedErr) > 0 && trimmedErr[0] == '{' {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(trimmedErr, &fields); err == nil {
				apiErr.Code = decodeErrorFieldString(fields["code"])
				apiErr.Message = decodeErrorFieldString(fields["message"])
				apiErr.Param = decodeErrorFieldString(fields["param"])
				apiErr.Type = decodeErrorFieldString(fields["type"])
				apiErr.Body = boundedBytesCopy(trimmedErr, chat.MaxHTTPErrorBodyBytes)
				return apiErr
			}
		}
	}

	apiErr.Body = boundedBytesCopy(rawBody, chat.MaxHTTPErrorBodyBytes)
	return apiErr
}

func decodeErrorFieldString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err == nil {
		return num.String()
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return fmt.Sprint(b)
	}
	return ""
}

// legacySDKError matches *openai.Error on remaining SDK routes (such as
// providers/openai_resp) without importing the vendor OpenAI SDK package.
type legacySDKError interface {
	error
	RawJSON() string
	DumpResponse(bool) []byte
}

// WrapHTTPError maps a native *APIError or an OpenAI SDK HTTP error in err's
// chain to *chat.HTTPError while keeping err reachable via Unwrap.
//
// Mapping is idempotent: if err already matches *chat.HTTPError, or does not
// match an HTTP API error (for example context cancellation, transport
// failures, or local validation errors), err is returned unchanged.
// Stored Body bytes are copied and capped at chat.MaxHTTPErrorBodyBytes.
func WrapHTTPError(provider string, err error) error {
	if err == nil {
		return nil
	}
	var existing *chat.HTTPError
	if errors.As(err, &existing) {
		return err
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return &chat.HTTPError{
			Provider:   provider,
			StatusCode: apiErr.StatusCode,
			Code:       apiErr.Code,
			Param:      apiErr.Param,
			Type:       apiErr.Type,
			Message:    apiErr.Message,
			Body:       boundedBytesCopy(apiErr.Body, chat.MaxHTTPErrorBodyBytes),
			RetryAfter: extractRetryAfterFromHeader(apiErr.Header),
			Err:        err,
		}
	}

	var sdkErr legacySDKError
	if !errors.As(err, &sdkErr) || sdkErr == nil {
		return err
	}
	fields, ok := extractLegacySDKErrorFields(sdkErr)
	if !ok {
		return err
	}

	statusCode := fields.statusCode
	if statusCode == 0 && fields.response != nil {
		statusCode = fields.response.StatusCode
	}

	return &chat.HTTPError{
		Provider:   provider,
		StatusCode: statusCode,
		Code:       fields.code,
		Param:      fields.param,
		Type:       fields.errType,
		Message:    fields.message,
		Body:       extractLegacySDKErrorBody(sdkErr.RawJSON(), fields.response),
		RetryAfter: extractRetryAfter(fields.response),
		Err:        err,
	}
}

type legacySDKErrorFields struct {
	statusCode int
	code       string
	param      string
	errType    string
	message    string
	response   *http.Response
}

func extractLegacySDKErrorFields(sdkErr legacySDKError) (legacySDKErrorFields, bool) {
	v := reflect.ValueOf(sdkErr)
	if !v.IsValid() {
		return legacySDKErrorFields{}, false
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return legacySDKErrorFields{}, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return legacySDKErrorFields{}, false
	}

	var out legacySDKErrorFields
	if f := v.FieldByName("StatusCode"); f.IsValid() && f.Kind() == reflect.Int {
		out.statusCode = int(f.Int())
	}
	if f := v.FieldByName("Code"); f.IsValid() && f.Kind() == reflect.String {
		out.code = f.String()
	}
	if f := v.FieldByName("Param"); f.IsValid() && f.Kind() == reflect.String {
		out.param = f.String()
	}
	if f := v.FieldByName("Type"); f.IsValid() && f.Kind() == reflect.String {
		out.errType = f.String()
	}
	if f := v.FieldByName("Message"); f.IsValid() && f.Kind() == reflect.String {
		out.message = f.String()
	}
	if f := v.FieldByName("Response"); f.IsValid() && f.CanInterface() {
		if resp, ok := f.Interface().(*http.Response); ok {
			out.response = resp
		}
	}
	return out, true
}

func extractLegacySDKErrorBody(rawJSON string, resp *http.Response) []byte {
	if rawJSON != "" {
		return boundedBytesCopy([]byte(rawJSON), chat.MaxHTTPErrorBodyBytes)
	}
	if resp == nil || resp.Body == nil {
		return nil
	}
	origBody := resp.Body
	peek, _ := io.ReadAll(io.LimitReader(origBody, chat.MaxHTTPErrorBodyBytes))
	if len(peek) == 0 {
		return nil
	}
	resp.Body = &restoredReadCloser{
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
	if resp == nil {
		return ""
	}
	return extractRetryAfterFromHeader(resp.Header)
}

func extractRetryAfterFromHeader(header http.Header) string {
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
		if ms, err := strconv.ParseFloat(retryAfterMs, 64); err == nil {
			return time.Duration(ms * float64(time.Millisecond)).String()
		}
		return retryAfterMs
	}
	return ""
}
