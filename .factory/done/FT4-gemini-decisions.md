---
branch: factory/FT4-gemini-decisions
round: 3
---
# Gemini Decisions for Evaluate

## lyricat · 2026-12-10 10:17
Add native `Evaluate` support for Google's Gemini Decisions API and its model `gemini-decision-1`.

What I want: `client.Evaluate` with provider `gemini` and model `gemini-decision-1` calls the Decisions endpoint directly and returns boolean, choice and score answers with probabilities, the way provider `openai` does through `providers/openai_decisions`. Use the existing `GeminiAPIKey` / `GeminiAPIBase` config; no new config fields unless the docs force one.

What is known, from search results only (2026-12-10); none of it has been checked against Google's own docs, so confirm every point first and record the sources and check date:

- Launched 2026-11-11. Model ID `gemini-decision-1`. Route `POST /v1beta/decisions` on the Developer API (`generativelanguage.googleapis.com`).
- Closed-set answers in one pass over a shared input: yes/no, multiple-choice and rubric questions, with confidence scores; reportedly up to 1,000 questions per request.
- Input can be text, images, audio, video and PDFs.
- Price reported by resellers: about $0.10 per 1M input tokens, no output charge. Take the price only from Google's pricing page.
- Vertex AI was reported as "coming soon". Vertex is out of scope here.
- Official docs are said to be at `aistudio.google.com/docs/decisions-api`; also look under `ai.google.dev/gemini-api/docs` and `ai.google.dev/api`.

Routing:

- Today provider `gemini` has no native Evaluate path; it works only through Chat emulation with a chat model (`evaluate.go`). That must keep working unchanged.
- Go native only when the model is a Decisions model (`gemini-decision-1`, and whatever aliases or dated IDs the docs list). Do not infer from the name beyond what the docs list. Any other Gemini model keeps today's behaviour: emulation when it is on, `ErrUnsupported` when it is off.
- `EmulationForce` with a Decisions model: `gemini-decision-1` is not a chat model, so return a clear error instead of sending it to `generateContent`, unless the docs say it also serves chat.
- `cmd/evalbench` handles `gemini` in three places (`cmd/evalbench/config.go`); make the native route usable there and update its README.

Mapping, following `providers/openai_decisions` where the two APIs agree and Google's docs where they differ:

- New package `providers/gemini_decisions` (or the name that fits the repo), with a config struct and constructor, base URL validation, the API key sent the way Google documents it (header, not a query parameter if both are allowed), and the key redacted from debug logs.
- `evaluate.Boolean`, `Choice` and `Score` to the API's question types; `TrueDescription` / `FalseDescription`, option descriptions and level descriptions carried the way the API allows. Questions are sent in sorted order so requests are stable. The caller's request is never mutated.
- Answers back to `evaluate.Answer`: `ProbabilityTrue`, `Selected`, `ScoreValue` on the zero-based level scale, and `Probabilities` when given. Confidence goes into `ProviderMetadata["gemini"]`. Unknown, duplicate or missing answers, a refusal or a safety block, and probabilities that do not sum to 1 are `ErrInvalidResponse`, with usage still returned. HTTP failures are `evaluate.APIError` with provider `gemini`.
- Usage from the API's usage fields into `evaluate.Usage`; cost through `EstimateEvaluateCost` with a new `evaluate` rule in `pricing.example.yaml`.
- Multimodal state: `Request.State` is `any` and the OpenAI path sends it as text. Decide from the docs whether image, audio, video or PDF input can be passed through the current types. If that needs new public types, keep this item to text state, document multimodal input as not supported, and say so in the report rather than widening the API here.
- Enforce documented limits (question count, option count, name rules) locally only on the official host.

Follow the AGENTS.md compatibility checks. Tests: offline `httptest` or transport tests for the request path, headers and body for all three kinds, a successful result, an HTTP error, a refusal, invalid probabilities, and the routing rules above (`gemini` + Decisions model goes native; `gemini` + chat model is unchanged; force emulation with a Decisions model errors). Add a pricing test for the new rule. No live API calls.

Docs: `docs/evaluate.md` (native paths now three), `README.md`, `docs/pricing.md` and the `pricing.example.yaml` header, with source links and the check date. Report confirmed behaviour, gaps and anything the docs leave open separately.

## factory · plan · 2026-12-10 10:58
- **Behaviour:** Route the documented Gemini Decision 1 model to native Evaluate with existing Gemini configuration; other Gemini models retain Chat fallback and remain unsupported with emulation off. Reject forced Chat for Decision 1. Serialize questions deterministically, validate official-host limits, map Boolean/Choice/Score, and preserve usage when a response is invalid or blocked.
- **Scope:** Gemini Developer API with text state, evalbench, pricing and documentation. No Vertex AI, new public types, or live provider calls.
- **Decisions:** Use Google's documented exact model ID and API contract. Preserve existing question descriptions where the wire types permit, expose confidence as provider metadata, and price at the documented paid tier.
- **Checking:** Offline wire, response validation, routing, evalbench and pricing tests. Run `go vet ./... && go test ./...`.

## factory · 2026-12-10 10:58
Built in `611a9f7` using Claude Code, resuming the stopped build. Native `gemini-decision-1` support uses `POST /v1beta/decisions` with `x-goog-api-key`. Added Boolean, Choice and zero-based Score mapping, probabilities, confidence metadata, usage and cost estimation, official-host validation, and an evalbench preset. Other Gemini models retain Chat emulation; forcing Chat for Decision 1 returns an error.

Google's API guide, reference, model and pricing snapshots checked on 2026-12-10 are linked in the docs. The paid rate is $0.10 per million input tokens, with no output charge. Free-tier pricing, multimodal state and Vertex AI are not supported by this integration. The official docs disagree on the safety-block response shape; both documented forms are handled. Probability normalization allows for rounding in Google's examples.

`go vet ./... && go test ./...` passed offline. No live API calls, so upstream acceptance and which block format is returned were not checked. No non-pinned installs.

## factory · review · 2026-12-10 11:04
head: 611a9f79b3e3865ece7c1f695fe9be26d9f979ca
verdict: fix
fix:
- [P1] providers/gemini_decisions/gemini_decisions.go:88: Trimming path suffixes from the full base URL can change the configured host and send the API key and request body to an unintended destination. Normalize only the parsed URL path and verify that the final scheme and authority match the configured origin.
notes:
- [P2] providers/gemini_decisions/gemini_decisions.go:161: An HTTP 400 safety block discards any usage in the body. Preserve parseable usage and raw response while retaining both error classifications.
- [P2] providers/gemini_decisions/gemini_decisions.go:422: Duplicate top-level answers objects are silently overwritten before duplicate question ID checks. Reject duplicate answers objects and preserve usage on error.
- [P2] providers/gemini_decisions/gemini_decisions.go:465: A returned choice can contradict its own probability distribution. Validate that the selected choice has the highest probability, accounting for rounding. Also enforce the documented Boolean probability range at line 456.
- [P2] providers/gemini_decisions/gemini_decisions.go:494: The count-based tolerance can accept distributions with a total of 2 at high option counts. Verify that the per-value rounding bounds admit a total of 1.
- [P3] providers/gemini_decisions/gemini_decisions.go:152: A non-2xx response with an unreadable body loses the HTTP status and Retry-After. Preserve those fields in an evaluate.APIError even when the body cannot be read.

Codex ran `go vet ./... && go test ./...` offline; both passed. `git diff --check` passed, and protected paths were unchanged. No extra tools were installed. Live Gemini behavior was not verified.

## factory · 2026-12-10 11:31
Fixed the P1 finding in `8d5beed`: normalize only the URL path and check that the final request URL preserves the configured origin. Added offline regression coverage. Lower-priority review notes were not changed.

`go vet ./...` and `go test ./...` passed offline. No live Gemini calls or additional tool installs.

## factory · review · 2026-12-10 12:00
head: 8d5beed1881318f848ef2fba2df38b19e4199c97
verdict: fix
fix:
- [P1] providers/gemini_decisions/gemini_decisions.go:196: The redirect guard can accept a different destination and forward the Gemini API key and request body. Reject redirects by default, or compare the canonical transport origin (scheme, host, port, and IPv6 zone) and recheck the destination after any custom redirect callback.
notes:
- [P2] providers/gemini_decisions/gemini_decisions.go:76: Reject base URLs without a hostname and canonicalize before applying the official endpoint HTTPS requirement.
- [P2] providers/gemini_decisions/gemini_decisions.go:157: Redirect errors can expose sensitive URL parameters in reports. Remove URL credentials, queries, and fragments from public errors.
- [P2] providers/gemini_decisions/gemini_decisions.go:171: A 400 safety block discards usage. Preserve parseable usage and raw response alongside both error classifications.
- [P2] providers/gemini_decisions/gemini_decisions.go:432: Reject duplicate top-level answers objects and preserve usage on error.
- [P2] providers/gemini_decisions/gemini_decisions.go:466: Validate documented Boolean bounds and ensure choice, score, and confidence agree with the returned probabilities within rounding limits.
- [P2] providers/gemini_decisions/gemini_decisions.go:504: Check that the bounded per-value rounding intervals admit a total of 1; a tolerance that grows with option count accepts invalid distributions.
- [P3] providers/gemini_decisions/gemini_decisions.go:161: Preserve the HTTP status and Retry-After on non-2xx responses even if the body cannot be read.

The previous P1 in initial URL construction is fixed. Codex ran `go vet ./... && go test ./...` offline and `git diff --check`; all passed. Protected paths were unchanged. No tools were installed or live Gemini calls made.

## factory · 2026-12-10 12:27
Fix round 3 in `921919c`: refuse all redirects (no API key/body forwarded, 3xx returned as APIError with status/Retry-After), reject hostname-less base URLs and canonicalize the official-host check, strip credentials/query/fragment from public transport errors, preserve usage/raw on blocked 400 and duplicate-key errors, validate Boolean bounds and choice/score/confidence agreement within rounding, check per-value rounding intervals admit a total of 1, and preserve status/Retry-After on unreadable non-2xx bodies. Added offline regression tests. `golang.org/x/net` moved from indirect to direct (same v0.57.0, go.sum unchanged). No other installs.

`go vet ./... && go test ./...` passed offline (also `go test -race -count=3` in the provider package per coder report). No live Gemini calls, so upstream acceptance, real confidence meaning, and blocked-400 usage shape were not checked.

## factory · review · 2026-12-10 12:34
head: 921919c31ecd5f1073c654a56940c1de239f2978
verdict: pass
notes:
- [P2] providers/gemini_decisions/gemini_decisions.go:197: An unparseable Location header reaches the public error (leaking query params) and loses the original status/Retry-After; intercept 3xx before redirect parsing and build evaluate.APIError from the raw response. Example: 307 with Retry-After: 7 and Location: /report/%?ticket=sample -> ticket=sample in the reported error, no 307/Retry-After for the caller.
- [P2] evaluate.go:44: Routing uses exact Decisions model match while Gemini Chat normalizes model names, so models/gemini-decision-1 with forced emulation is sent to generateContent instead of rejected. Reject Decisions models after Chat normalization too. Example: --provider gemini --model models/gemini-decision-1 --mode force -> request to /v1beta/models/gemini-decision-1:generateContent → should be ErrUnsupported before any request.
- [P2] providers/gemini_decisions/gemini_decisions.go:158: Direct use of the public Provider.Evaluate bypasses the native-model restriction on custom base URLs (only documented limits should be host-gated). Example: TestEvaluateOmitsEmptyNoulCriteriaAndKeepsStringState sends Model: "other-model" with a custom base and succeeds via the native Decisions request.
- [P2] providers/gemini_decisions/gemini_decisions.go:495: A malformed prompt_feedback field fails the shared Unmarshal and discards valid usage. Decode usage independently and preserve Raw/Usage on feedback validation failure. Example: HTTP 200 with block_reason: 42 plus 12 input / 0 output tokens -> ErrInvalidResponse with nil Result, usage lost.
- [P2] providers/gemini_decisions/gemini_decisions.go:614: Probabilities with 4+ decimal places are all widened to 3-decimal rounding intervals. Preserve JSON number precision when computing intervals. Example: 250 options at 0.0044 (sum 1.10) -> accepted as ok; even at 4-decimal rounding the true sum is at least 1.0875.
- [P2] providers/gemini_decisions/gemini_decisions.go:665: Sum, top-choice, and confidence checks are independent, so an impossible winner is accepted. Validate one real probability set satisfies all conditions jointly. Example: A=0.33, B=0.34, C=0.34, selected A, confidence 0.33 -> accepted, though B/C are each at least 0.335 so A winning implies sum at least 1.005.
- [P2] providers/gemini_decisions/gemini_decisions.go:760: Duplicate-key scan ignores Token() errors (float64 overflow on 1e309) and walk errors, treating an incompletely scanned response as checked. Use UseNumber() and propagate walk errors. Example: valid JSON extension field 1e309 stops the scan; a later duplicate confidence key passes the duplicate check while struct decoding keeps the last value.
- [P3] providers/gemini_decisions/gemini_decisions.go:454: Score responses do not validate the required legend covering the requested level indices. Example: 2-level score 0.7 with probabilities {0:0.3, 1:0.7}, confidence 0.7, legend omitted -> accepted; official ScoreAnswer requires legend.
- [P3] docs/evaluate.md:148: Docs say Google gives no confidence formula, contradicting the cited API reference (NoulAnswer: max(noul, 1-noul); Choice/Score: winning probability). Cite the official definition and describe local rounding tolerance separately.

Codex review: go vet ./... && go test ./... passed offline under TMPDIR (throwaway HOME), git diff --check passed, protected paths (.github/workflows/, .factory/factory.toml) and go.sum unchanged, golang.org/x/net v0.57.0 direct with a real idna call site. Worktree clean, no installs. No live Gemini calls, so upstream numeric precision and blocked-400 vs 200+prompt_feedback shape remain unverified.

## factory · 2026-12-10 12:56
Merged into `master` at `9c0cd6b` (merge of `921919c`). Tagged `v0.1.85` and pushed `master` and the tag. `go vet ./... && go test ./...` passed on the merged base. No linked issue or PR to close. Branch `factory/FT4-gemini-decisions` not deleted (`clean` not in `ship` actions).
