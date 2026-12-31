package uniai_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai"
)

// TestClientChatExposesHTTPErrorWithoutVendorSDK verifies that an external
// caller importing only github.com/quailyquaily/uniai can inspect status,
// code, param, message, retry-after, and bounded recovery body across OpenAI
// Chat and Responses routes.
func TestClientChatExposesHTTPErrorWithoutVendorSDK(t *testing.T) {
	for _, provider := range []string{"openai", "openai_resp", "azure"} {
		t.Run(provider, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "6")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"unsupported_parameter","param":"temperature","type":"invalid_request_error","message":"Unsupported parameter: 'temperature'"}}`)
			}))
			t.Cleanup(srv.Close)

			zero := 0
			client := uniai.New(uniai.Config{
				Provider:            provider,
				OpenAIAPIKey:        "sk-root-secret",
				OpenAIAPIBase:       srv.URL + "/v1",
				OpenAIModel:         "gpt-5.4",
				AzureOpenAIAPIKey:   "az-root-secret",
				AzureOpenAIEndpoint: srv.URL,
				AzureOpenAIModel:    "gpt-5.4",
				HTTPClient:          srv.Client(),
				MaxRetries:          &zero,
			})

			_, err := client.Chat(context.Background(), uniai.WithMessages(uniai.User("hello")))
			var httpErr *uniai.HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("expected *uniai.HTTPError, got %T (%v)", err, err)
			}
			if httpErr.Provider != provider ||
				httpErr.StatusCode != http.StatusBadRequest ||
				httpErr.Code != "unsupported_parameter" ||
				httpErr.Param != "temperature" ||
				httpErr.Type != "invalid_request_error" ||
				httpErr.RetryAfter != "6" ||
				!strings.Contains(string(httpErr.Body), `"param":"temperature"`) {
				t.Fatalf("unexpected *uniai.HTTPError: %+v", httpErr)
			}
		})
	}
}
