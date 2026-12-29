# Per-client HTTPClient, MaxRetries, and HTTP/1.1 WebSocket handshake for OpenAI Realtime speech
---
branch: factory/FT10-http-client-max-retries-and-realtime-ws-h1
round: 1
---

## factory · 2026-12-29 18:50

Requested by the owner as step 1 of a two-repository cleanup (`quailyquaily/uniai` first, followed by `quailyquaily/mistermorph`):

1. Add first-class per-client `HTTPClient` and `MaxRetries` options to `uniai.Config` so downstream callers (such as `mistermorph`) can attach a client-scoped `http.RoundTripper` and single-attempt (`MaxRetries = 0`) policy without monkey-patching process-global `http.DefaultTransport` or `awsretry.DefaultRetryables`.
2. Keep normal HTTPS API traffic on HTTP/2 while hardening OpenAI Realtime WebSocket dialing (`wss://.../v1/realtime`) to perform its RFC 6455 `Upgrade: websocket` handshake over an HTTP/1.1-only transport clone so HTTP/2 ALPN negotiation can never break `Client.Speech` with `http2: invalid Upgrade request header: ["websocket"]`.

### Verified baseline on `origin/master` (`e7837a8` / `v0.1.93`)

1. **Fragmented `HTTPClient` support**:
   - `Config` (`config.go:18-123`) exposes only three narrow overrides: `ModelsHTTPClient` (`:26`), `EvaluateHTTPClient` (`:34`), and `SubscriptionHTTPClient` (`:54`). There is no general `Config.HTTPClient *http.Client` for `Chat`, `CountTokens`, `Audio`, `AudioTask`, `Speech`, `Image`, `EditImage`, `Embedding`, `Rerank`, or `Classify`.
   - `providers/openai_resp.Config` (`providers/openai_resp/openai_resp.go:35`) already accepts `HTTPClient *http.Client`, and `codex` / `xaioauth` pass `SubscriptionHTTPClient` to it, while direct `openai_resp` / `sakana` calls in `client.go:322-357` and `count_tokens.go:71` leave `HTTPClient` unset.
   - `providers/anthropic.Config` (`providers/anthropic/anthropic.go:32`) already declares `HTTPClient *http.Client`, and `providers/anthropic/subscription.go:40-42` honors it for `claude_oauth`, but direct API-key `Chat` (`providers/anthropic/anthropic.go:228`) and `CountTokens` (`providers/anthropic/count_tokens.go:50` -> `internal/tokencount/http.go:32`) bypass `p.cfg.HTTPClient` and call `httputil.ClientForContext(ctx)`.
   - `providers/openai` (`providers/openai/openai.go:25-114`, including `newArkClient`), `providers/azure` (`providers/azure/azure.go:18-57`), `providers/bedrock` (`providers/bedrock/bedrock.go:23-85`), `providers/gemini` (`providers/gemini/gemini.go:26-43,202`), `providers/cloudflare` (`providers/cloudflare/cloudflare.go:17-67` -> `internal/providers/cloudflare/request.go:62`), `audio` (`audio/client.go:25-60`, `internal/providers/openai/{request.go,realtime_speech.go}`, `internal/providers/doubao/{asr.go,speech.go}`, `internal/providers/minimax/{asr.go,speech.go}`), `image`, `embedding`, `rerank`, and `classify` have no `HTTPClient` plumbing from `uniai.Config`.
   - Streaming TTS helpers `internal/providers/doubao/speech.go:104` and `internal/providers/minimax/speech.go:73` use package-level `var speechClient = newSpeechClient(http.DefaultTransport)` initialized at package init time.
2. **No SDK retry control on `uniai.Config`**:
   - `openai-go` clients in `providers/openai`, `providers/openai_resp`, `providers/azure`, `providers/codex`, and `providers/xaioauth` default to internal SDK retries (whereas `providers/openai_resp/count_tokens.go:57` already passes `option.WithMaxRetries(0)`).
   - `aws-sdk-go-v2` in `providers/bedrock/bedrock.go:76-82` constructs `bedrockruntime.NewFromConfig(awsCfg)` with default standard retries (3 attempts).
   - Callers running their own outer retry, `Retry-After` backoff, failover, and 400 parameter-healing loop had no clean way to disable inner SDK retries per client.
3. **Fragile WebSocket handshake in OpenAI Realtime TTS**:
   - `internal/providers/openai/realtime_speech.go:203-222` (`dialRealtime`) passes `httputil.ClientForContext(ctx)` directly to `coder/websocket.Dial`.
   - `coder/websocket` issues an RFC 6455 HTTP/1.1 `GET` request with `Connection: Upgrade` and `Upgrade: websocket` (not RFC 8441 Extended CONNECT) and requires `101 Switching Protocols` with a writable `resp.Body`.
   - Whenever the underlying `*http.Transport` negotiates `h2` via TLS ALPN (for example, via explicit `TLSClientConfig.NextProtos` containing `"h2"`, HTTP/2 `Protocols`, or a custom TLS configuration), Go's HTTP/2 transport rejects the handshake before sending bytes on the wire with `http2: invalid Upgrade request header: ["websocket"]`.

### What to build

1. **General `Config.HTTPClient *http.Client` with backward-compatible precedence**:
   - Add `HTTPClient *http.Client` to `uniai.Config` (`config.go`).
   - Precedence rules:
     - `ListModels`: `ModelsHTTPClient` if non-nil, else `HTTPClient` if non-nil, else `httputil.ClientForContext(ctx)`.
     - Native `Evaluate` (`typesafe`, `openai_decisions`, `gemini_decisions`): `EvaluateHTTPClient` if non-nil, else `HTTPClient` if non-nil, else `httputil.ClientForContext(ctx)`.
     - Subscription chat (`openai_codex` with `CodexSubscription`, `xai_oauth`, `claude_oauth`): `SubscriptionHTTPClient` if non-nil, else `HTTPClient` if non-nil, else provider/SDK default.
     - All other `Chat`, `CountTokens`, `Embedding`, `Image`, `EditImage`, `Audio`, `AudioTask`, `Speech`, `Rerank`, and `Classify` calls: use `HTTPClient` when non-nil, and keep current defaults (`httputil.ClientForContext(ctx)` / `speechClient` / SDK default client) when `HTTPClient == nil`.
   - Add `HTTPClient *http.Client` to sub-package configs that lack it (`providers/openai.Config`, `providers/azure.Config`, `providers/bedrock.Config`, `providers/gemini.Config`, `providers/cloudflare.Config`, `audio.Config`, `image.Config`, `embedding.Config`, `rerank.Config`, `classify.Config`) and wire `c.cfg.HTTPClient` from `uniai.New`, `Client.chatOnce`, and `Client.CountTokens`:
     - `providers/openai`: append `option.WithHTTPClient(cfg.HTTPClient)` when non-nil; on `Ark: true`, still avoid reading `OPENAI_*` environment defaults while honoring `cfg.HTTPClient` over `sdkDefaultHTTPClient()`.
     - `providers/openai_resp`: pass `c.cfg.HTTPClient` in `client.go` (`openai_resp`, `openai_codex` API-key fallback, `sakana`) and `count_tokens.go`.
     - `providers/azure`: append `option.WithHTTPClient(cfg.HTTPClient)` when non-nil.
     - `providers/bedrock`: set `awsCfg.HTTPClient = cfg.HTTPClient` when non-nil.
     - `providers/anthropic`: honor `p.cfg.HTTPClient` on direct API-key `Chat` (`anthropic` and `minimax`) and `CountTokens` as well as `claude_oauth`.
     - `providers/gemini`, `providers/cloudflare`, `internal/tokencount`, and `internal/providers/{openai,gemini,cloudflare,jina,doubao,minimax}`: use the configured `HTTPClient` when non-nil (for example via a small `httputil` helper), falling back to `httputil.ClientForContext(ctx)` (or default `speechClient` in Doubao/MiniMax streaming TTS) when nil.
   - Never mutate a caller-supplied `*http.Client` in place: any helper that wraps `CheckRedirect` (such as `internal/tokencount/http.go` or `sameOriginClient` in `internal/providers/{doubao,minimax}`) must copy the `http.Client` struct before modifying `CheckRedirect`.
   - Keep normal HTTPS requests on HTTP/2 whenever the underlying transport supports HTTP/2.

2. **First-class `Config.MaxRetries *int` across SDK-backed providers**:
   - Add `MaxRetries *int` to `uniai.Config` and to SDK-backed provider configs (`providers/openai.Config`, `providers/openai_resp.Config`, `providers/azure.Config`, `providers/codex.Config`, `providers/xaioauth.Config`, `providers/bedrock.Config`), wired from `Client.chatOnce`.
   - Semantics:
     - `nil` (default): preserve each provider/SDK's existing retry behavior unchanged.
     - Non-nil `*MaxRetries <= 0` (e.g. `0`): single HTTP attempt per call — pass `option.WithMaxRetries(0)` on `openai-go`-backed providers (`openai`, `ark`, `openai_resp`, `sakana`, `azure`, `codex`, `xaioauth`) and configure `awsCfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }` (1 attempt, 0 retries) on `bedrock`.
     - Non-nil `*MaxRetries > 0` (`n`): allow up to `n` retries (`option.WithMaxRetries(n)` on `openai-go`-backed providers; `awsCfg.RetryMaxAttempts = n + 1` on `bedrock`).
     - Keep `providers/openai_resp/count_tokens.go`'s explicit `option.WithMaxRetries(0)` for `CountTokens`, and keep OAuth 401 credential refresh (`RefreshRejected` once on `401 Unauthorized` in `codex`, `xaioauth`, and `claude_oauth`) intact because token refresh is authentication recovery rather than transport retry.

3. **HTTP/1.1-only WebSocket handshake client in `internal/providers/openai/realtime_speech.go`**:
   - Thread `httpClient *http.Client` into `internal/providers/openai.Speak` / `dialRealtime` from `audio.Client.Speech`.
   - Build a dedicated WebSocket handshake `*http.Client` for `coder/websocket.Dial` without mutating the caller's `*http.Client` or `*http.Transport`:
     - Start from the configured `httpClient` when non-nil, else `httputil.ClientForContext(ctx)`, copying the `http.Client` struct.
     - Inspect the effective transport (`tr := client.Transport`; if `tr == nil`, `tr = http.DefaultTransport`).
     - When `tr` is `*http.Transport`:
       - `cloned := tr.Clone()`
       - Disable HTTP/2 on `cloned` so TLS ALPN and transport selection only use HTTP/1.1 for the WebSocket upgrade:
         - `cloned.ForceAttemptHTTP2 = false`
         - `cloned.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)`
         - `var protocols http.Protocols; protocols.SetHTTP1(true); cloned.Protocols = &protocols`
         - If `cloned.TLSClientConfig != nil` and `len(cloned.TLSClientConfig.NextProtos) > 0`, filter `"h2"` (case-insensitive) out of `cloned.TLSClientConfig.NextProtos`, setting `[]string{"http/1.1"}` if no entries remain.
       - Preserve `Proxy`, `DialContext`, `Dial`, `DialTLSContext`, `DialTLS`, `RootCAs`, `Certificates`, and timeouts on `cloned`.
     - When `tr` is a custom non-`*http.Transport` `http.RoundTripper`, keep `client.Transport = tr` as-is so caller `RoundTripper` wrappers and offline mocks continue to intercept requests.

4. **Offline deterministic tests and documentation**:
   - In `internal/providers/openai/realtime_speech_test.go` (and/or `audio/speech_test.go`):
     - Start an offline `httptest.NewUnstartedServer` with `srv.EnableHTTP2 = true` and `srv.StartTLS()`.
     - Configure an `*http.Client` backed by an `*http.Transport` trusting `srv.TLS` with `ForceAttemptHTTP2 = true` and `TLSClientConfig.NextProtos = []string{"h2", "http/1.1"}`.
     - Verify that normal HTTPS requests on that `*http.Client` negotiate HTTP/2 (`r.ProtoMajor == 2`), while `Speak` / `Client.Speech` with that same `Config.HTTPClient` upgrades cleanly over HTTP/1.1 (`101 Switching Protocols`), streams audio, and neither mutates the caller's `*http.Transport` nor fails with `http2: invalid Upgrade request header: ["websocket"]`.
   - Add offline unit tests covering:
     - `Config.HTTPClient` routing across `Chat` (`openai`, `ark`, `openai_resp`, `anthropic`, `minimax`, `gemini`, `azure`, `bedrock`, `cloudflare`), `CountTokens` (`anthropic`, `gemini`, `openai_resp`, `bedrock`), `ListModels` / `Evaluate` / subscription fallback precedence (`ModelsHTTPClient`, `EvaluateHTTPClient`, `SubscriptionHTTPClient` override `HTTPClient` when set and fall back to `HTTPClient` when nil), and feature clients (`Embedding`, `Image`, `EditImage`, `Audio`, `AudioTask`, `Speech`, `Rerank`, `Classify`).
     - `Config.MaxRetries` with `0` (single attempt on `429` / `500` across `openai`, `openai_resp`, `azure`, `codex`, `xaioauth`, and `bedrock`), positive retry counts, `nil` preserving defaults, and OAuth `401` `RefreshRejected` still refreshing once when `MaxRetries` is `0`.
   - Document `Config.HTTPClient` and `Config.MaxRetries` in `config.go` comments and `README.md`.

## factory · plan · 2026-12-29 19:19
Behaviour: `Config.HTTPClient` (nil = current defaults) is honoured by Chat, CountTokens, ListModels, Evaluate, subscription chat and the feature clients (Embedding, Image, EditImage, Audio, AudioTask, Speech, Rerank, Classify), with `ModelsHTTPClient`/`EvaluateHTTPClient`/`SubscriptionHTTPClient` still overriding it when set. `Config.MaxRetries *int` (nil = SDK defaults preserved, <=0 = single attempt, >0 = n retries) is wired to openai-go providers (`option.WithMaxRetries`) and Bedrock (`NopRetryer` for <=0, `RetryMaxAttempts=n+1` otherwise); `openai_resp` CountTokens stays pinned to 0 and OAuth 401 `RefreshRejected` still runs once. Normal HTTPS stays on HTTP/2; only OpenAI Realtime `Speech` dials over an HTTP/1.1-only cloned transport (custom RoundTrippers kept as-is), never mutating the caller's client/transport. Empty/nil, error and first-run cases keep prior behaviour.
Design: `uniai.Config` owns both fields (MaxRetries cloned in `withDefaults`); a small `httputil.ResolveClient(ctx, client)` helper centralises nil-fallback, and CheckRedirect-wrapping helpers copy the `http.Client` struct before modifying it. Sub-configs for openai/openai_resp/azure/codex/xaioauth/bedrock/anthropic/gemini/cloudflare and feature/internal packages carry the fields so `New`/`chatOnce`/`CountTokens` wire them once, per route. The Realtime clone sets `ForceAttemptHTTP2=false`, empty `TLSNextProto`, HTTP/1-only `Protocols`, and strips `h2` from `TLSClientConfig.NextProtos`.
Scope: that wiring, offline deterministic tests, and README/config docs. Out: mistermorph repo, pricing/models, workflow/factory.toml paths, changing nil defaults.
Decisions: negative MaxRetries clamped to 0 (never passed negative to SDKs); doubao/minimax streaming TTS falls back to their package `speechClient` when HTTPClient is nil; internal `*WithClient` helpers keep existing callers source-compatible with nil = old path.
Checking: offline `httptest` HTTP/2 TLS test (normal request ProtoMajor 2, Realtime upgrade 101 over HTTP/1.1, caller transport unmutated); counting-Transport tests for HTTPClient routing/precedence across routes and for MaxRetries 0/n/nil including OAuth 401 refresh; `gofmt -w .`, then `go vet ./... && go test ./...` with throwaway HOME.

## factory · 2026-12-29 19:19
Built on `factory/FT10-http-client-max-retries-and-realtime-ws-h1` (commits `93f7b59`, `b66e0df`): per-client `HTTPClient`/`MaxRetries` on `uniai.Config` and sub-configs with the precedence above, `httputil.ResolveClient`, HTTP/1.1-only Realtime handshake clone in `internal/providers/openai/realtime_speech.go`, and README/docs updates (`docs/evaluate.md`, `docs/token-counting.md`).
Decisions: negative MaxRetries clamped to 0; doubao/minimax streaming TTS falls back to package `speechClient` when nil; cloned handshake connections closed after dial so non-101 responses do not leak idle connections.
Installs: none beyond repo-pinned go.mod dependencies.
Tests: `go vet ./... && go test ./...` passes (40 packages, 846 passed / 2 skipped live-env, 0 failed), re-run by the manager in the worktree with throwaway HOME. Not checked: live upstream calls (paid APIs, live Realtime/Bedrock/OAuth backends) — ALPN/upgrade verified offline against `httptest` HTTP/2 TLS server.

## factory · review · 2026-12-29 19:22
head: b66e0df712351f0985487e6b4c048fc31d3bf31a
verdict: pass
notes:
- [P2] internal/providers/openai/realtime_speech.go:253: the first `Clone()` on a not-yet-used HTTP/2-enabled `*http.Transport` makes Go initialize the original transport's `TLSNextProto` and may rewrite its `TLSClientConfig.NextProtos`; the existing HTTP/2 test issues a normal HTTPS request before `Speech`, so it does not cover that case. The handshake code filters `h2` into an independent slice and does not break the caller's HTTP/2 capability, but the documented "never mutates the caller's transport" promise is stricter than the actual `Clone()` behaviour.

## factory · 2026-12-29 19:53
Merged into `master` as `560d1a986035a08e49b0eaabc6e92557f48982be` (merge commit for `b66e0df`), tagged `v0.1.94`, and pushed atomically to origin (`master` and `v0.1.94`).
Tests: `go vet ./... && go test ./...` passes on merged base (all packages ok, 0 failed).
GitHub: no linked issue or PR in this item (no `source` header, no owner Closes/Fixes/Resolves link), so nothing closed.
Branch: ship actions are merge/tag/push (no clean), so `factory/FT10-http-client-max-retries-and-realtime-ws-h1` was not deleted here.
