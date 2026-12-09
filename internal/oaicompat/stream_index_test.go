package oaicompat

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// A tool-call index comes from the server and sizes the accumulator, so an
// absurd value must fail the stream instead of allocating for it.
func TestChatStreamRejectsOutOfRangeToolCallIndex(t *testing.T) {
	body := `data: {"id":"c","model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":50000000,"id":"call_a","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}` + "\n\ndata: [DONE]\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
	result, err := ChatStreamFromResponse(resp, false, nil)
	if err == nil || !strings.Contains(err.Error(), "tool call index") {
		t.Fatalf("expected an index error, got result=%v err=%v", result, err)
	}
}
