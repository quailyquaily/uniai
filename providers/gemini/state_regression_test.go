package gemini

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

// Property names are user-chosen; a parameter called "items" or "properties"
// must not be read as a schema keyword of the enclosing object.
func TestToGeminiSchemaKeepsPropertyNamesOutOfKeywordHandling(t *testing.T) {
	schema := `{"type":"object","properties":{"items":{"type":"array","items":{"type":"string"}},"additionalProperties":{"type":"boolean"},"properties":{"type":"string"}},"required":["items","additionalProperties"],"additionalProperties":false}`
	tools, err := toGeminiTools([]chat.Tool{{Type: "function", Function: chat.ToolFunction{Name: "add", ParametersJSONSchema: []byte(schema)}}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(tools[0].FunctionDeclarations[0].Parameters)
	want := `{"properties":{"additionalProperties":{"type":"BOOLEAN"},"items":{"items":{"type":"STRING"},"type":"ARRAY"},"properties":{"type":"STRING"}},"required":["items","additionalProperties"],"type":"OBJECT"}`
	if string(got) != want {
		t.Fatalf("schema =\n%s\nwant\n%s", got, want)
	}
}

func TestChatDoesNotPutAPIKeyInErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := server.URL
	server.Close()
	p, err := New(Config{APIKey: "SECRET-KEY-123", BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Chat(context.Background(), &chat.Request{Model: "gemini-2.5-flash", Messages: []chat.Message{chat.User("hi")}})
	if err == nil || strings.Contains(err.Error(), "SECRET-KEY-123") {
		t.Fatalf("expected a transport error without the API key, got %v", err)
	}
}

func TestChatStreamTextEqualsConcatenatedDeltas(t *testing.T) {
	stream := `data: {"candidates":[{"content":{"parts":[{"text":"Line one."}]}}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[{"text":"hmm","thought":true}]}}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[{"text":"\n\n"}]}}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[{"text":"x","thought":true}]}}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[{"text":"Line two."}]},"finishReason":"STOP"}]}` + "\n\n"
	var deltas strings.Builder
	result, err := (&Provider{}).chatStream(strings.NewReader(stream), "m", false, func(ev chat.StreamEvent) error {
		deltas.WriteString(ev.Delta)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if deltas.String() != result.Text || result.Text != "Line one.\n\nLine two." {
		t.Fatalf("deltas %q, result text %q", deltas.String(), result.Text)
	}
}
