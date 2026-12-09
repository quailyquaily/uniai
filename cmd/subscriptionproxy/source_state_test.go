package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	claudeauth "github.com/quailyquaily/uniai/subscription/claude"
	codexauth "github.com/quailyquaily/uniai/subscription/codex"
	xaiauth "github.com/quailyquaily/uniai/subscription/xai"
)

// A rotated refresh token must survive a failed write: presenting the spent
// token again makes a rotating server end the login.
func TestCodexSourceKeepsRotatedTokenWhenSaveFails(t *testing.T) {
	now := time.Now().UTC()
	path := t.TempDir() + "/codex.json"
	if err := writeTokenFile(path, codexauth.Token{AccessToken: "old", RefreshToken: "refresh-1", AccountID: "acct", ExpiresAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := newCodexCredentialSource(path, codexauth.OAuthConfig{})
	var presented []string
	s.refresh = func(_ context.Context, _ codexauth.OAuthConfig, refreshToken string) (codexauth.Token, error) {
		presented = append(presented, refreshToken)
		if len(presented) > 1 {
			return codexauth.Token{}, codexauth.ErrNotLoggedIn
		}
		s.tokenPath = t.TempDir() // renaming onto a directory fails
		return codexauth.Token{AccessToken: "new", RefreshToken: "refresh-2", ExpiresAt: now.Add(time.Hour)}, nil
	}
	if _, err := s.Credential(context.Background()); err == nil {
		t.Fatal("expected the failed write to be reported")
	}
	s.tokenPath = path
	credential, err := s.Credential(context.Background())
	if err != nil || credential.AccessToken != "new" || len(presented) != 1 {
		t.Fatalf("credential=%q err=%v refresh tokens presented=%q", credential.AccessToken, err, presented)
	}
	saved, err := readTokenFile[codexauth.Token](path)
	if err != nil || saved.RefreshToken != "refresh-2" {
		t.Fatalf("token file: %#v err=%v", saved, err)
	}
}

func TestXAISourceKeepsRotatedTokenWhenSaveFails(t *testing.T) {
	now := time.Now().UTC()
	path := t.TempDir() + "/xai.json"
	if err := writeTokenFile(path, xaiauth.Token{AccessToken: "old", RefreshToken: "refresh-1", ExpiresAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := newXAICredentialSource(path, xaiauth.OAuthConfig{})
	calls := 0
	s.refresh = func(context.Context, xaiauth.OAuthConfig, string) (xaiauth.Token, error) {
		calls++
		if calls > 1 {
			return xaiauth.Token{}, xaiauth.ErrNotLoggedIn
		}
		s.tokenPath = t.TempDir()
		return xaiauth.Token{AccessToken: "new", RefreshToken: "refresh-2", ExpiresAt: now.Add(time.Hour)}, nil
	}
	_, _ = s.Credential(context.Background())
	s.tokenPath = path
	credential, err := s.Credential(context.Background())
	if _, statErr := os.Stat(path); err != nil || credential.AccessToken != "new" || calls != 1 || statErr != nil {
		t.Fatalf("credential=%q err=%v refreshes=%d stat=%v", credential.AccessToken, err, calls, statErr)
	}
}

// Callers queued behind a failed refresh share its error instead of each
// sending the same refresh token again.
func TestFailedRefreshIsNotRepeatedPerWaiter(t *testing.T) {
	path := t.TempDir() + "/codex.json"
	if err := writeTokenFile(path, codexauth.Token{AccessToken: "old", RefreshToken: "r", AccountID: "a", ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := newCodexCredentialSource(path, codexauth.OAuthConfig{})
	var calls atomic.Int32
	s.refresh = func(context.Context, codexauth.OAuthConfig, string) (codexauth.Token, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return codexauth.Token{}, errors.New("HTTP 503")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Credential(context.Background()) }()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("failed refresh sent %d times for 16 concurrent callers", calls.Load())
	}
}

// After the server rejects the refresh token, the Claude source stops sending
// it and picks up a new login from the token file.
func TestClaudeSourceLeavesLoggedOutStateOnNewLogin(t *testing.T) {
	now := time.Now().UTC()
	path := t.TempDir() + "/claude.json"
	if err := writeTokenFile(path, claudeauth.Token{AccessToken: "old", RefreshToken: "dead", AccountID: "a", ExpiresAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := newClaudeCredentialSource(path, claudeauth.OAuthConfig{})
	calls := 0
	s.refresh = func(context.Context, claudeauth.OAuthConfig, string) (claudeauth.Token, error) {
		calls++
		return claudeauth.Token{}, claudeauth.ErrNotLoggedIn
	}
	for range 5 {
		if _, err := s.Credential(context.Background()); !errors.Is(err, claudeauth.ErrNotLoggedIn) {
			t.Fatalf("expected ErrNotLoggedIn, got %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("dead refresh token sent %d times", calls)
	}
	if err := writeTokenFile(path, claudeauth.Token{AccessToken: "fresh", RefreshToken: "fresh-r", AccountID: "a", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	credential, err := s.Credential(context.Background())
	if err != nil || credential.AccessToken != "fresh" {
		t.Fatalf("after new login: credential=%q err=%v", credential.AccessToken, err)
	}
}

// A stop signal while a client is stalled mid-request is still a clean stop.
func TestServeStopsCleanlyWithStalledRequest(t *testing.T) {
	path := t.TempDir() + "/claude.json"
	if err := writeTokenFile(path, claudeauth.Token{AccessToken: "a", RefreshToken: "r", AccountID: "acct", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	result := make(chan error, 1)
	go func() {
		result <- runServe(ctx, []string{"--backend", "claude", "--token-file", path, "--model", "claude-x", "--listen", addr}, &stdout, &stderr)
	}()
	var conn net.Conn
	for range 200 {
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("stop reported a failure: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServe did not return")
	}
}
