package httputil

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A stream that keeps delivering data must outlive the client timeout, which
// applies only until the response headers arrive.
func TestDoStreamBoundsHeadersNotBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stall" {
			<-r.Context().Done()
			return
		}
		for i := 0; i < 8; i++ {
			fmt.Fprintf(w, "tok%d ", i)
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer server.Close()
	client := &http.Client{Timeout: 150 * time.Millisecond}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/stream", nil)
	resp, err := DoStream(client, req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.HasSuffix(string(body), "tok7 ") {
		t.Fatalf("stream cut short: body=%q err=%v", body, err)
	}

	req, _ = http.NewRequest(http.MethodGet, server.URL+"/stall", nil)
	if _, err := DoStream(client, req); err == nil || !strings.Contains(err.Error(), "no response headers") {
		t.Fatalf("expected a header timeout, got %v", err)
	}
}
