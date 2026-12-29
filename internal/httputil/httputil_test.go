package httputil

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestClientForContextUsesDefaultClientWithoutDeadline(t *testing.T) {
	if got := ClientForContext(nil); got != DefaultClient {
		t.Fatalf("expected default client for nil context")
	}

	if got := ClientForContext(context.Background()); got != DefaultClient {
		t.Fatalf("expected default client without deadline")
	}
}

func TestClientForContextDisablesClientTimeoutWhenContextHasDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	got := ClientForContext(ctx)
	if got == DefaultClient {
		t.Fatalf("expected cloned client when context has deadline")
	}
	if got.Timeout != 0 {
		t.Fatalf("expected cloned client timeout to be disabled, got %s", got.Timeout)
	}
}

func TestResolveClientPrefersConfiguredClientWithoutMutatingTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	custom := &http.Client{Timeout: 5 * time.Second}
	got := ResolveClient(ctx, custom)
	if got != custom {
		t.Fatalf("expected custom client pointer, got %p want %p", got, custom)
	}
	if custom.Timeout != 5*time.Second {
		t.Fatalf("custom client timeout mutated to %s", custom.Timeout)
	}

	fallback := ResolveClient(ctx, nil)
	if fallback == nil || fallback.Timeout != 0 {
		t.Fatalf("expected deadline-aware fallback client, got %+v", fallback)
	}
	if ResolveClient(context.Background(), nil) != DefaultClient {
		t.Fatalf("expected DefaultClient when custom client is nil and context has no deadline")
	}
}
