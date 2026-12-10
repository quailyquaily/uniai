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
