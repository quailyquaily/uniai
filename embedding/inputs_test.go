package embedding

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateRejectsInputsItCannotSendOneToOne(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()
	client := New(Config{OpenAIAPIKey: "k", OpenAIAPIBase: server.URL})
	_, err := client.Create(context.Background(), func(r *Request) { r.Model = "text-embedding-3-small" },
		WithInputs(Input{Text: "first"}, Input{Text: ""}, Input{Text: "third"}))
	if err == nil || !strings.Contains(err.Error(), "input[1]") || requests != 0 {
		t.Fatalf("expected input[1] to be rejected before any request, got err=%v requests=%d", err, requests)
	}
}

func TestJinaClipInputsUseWireFieldNames(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()
	client := New(Config{JinaAPIKey: "k", JinaAPIBase: server.URL})
	if _, err := client.Create(context.Background(), func(r *Request) { r.Model = "jina-clip-v2" },
		WithInputs(Input{Text: "hello"}, Input{Image: "aGVsbG8="})); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"input":[{"text":"hello"},{"image":"aGVsbG8="}]`) {
		t.Fatalf("unexpected body: %s", body)
	}
	if _, err := client.Create(context.Background(), func(r *Request) { r.Model = "jina-embeddings-v3" },
		WithInputs(Input{Image: "aGVsbG8="})); err == nil {
		t.Fatal("expected an image input to a text request to be rejected")
	}
}
