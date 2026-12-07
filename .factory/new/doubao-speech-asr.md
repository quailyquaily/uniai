# Doubao Speech transcription

## lyricat · 2026-12-07 23:07
Add Doubao speech-to-text. It comes from Volcengine's Doubao Speech service (豆包语音): its own hosts and API key (`X-Api-Key`), not OpenAI-compatible. Use the same `DoubaoSpeechAPIKey` / `DoubaoSpeechAPIBase` config fields as the Doubao TTS item; if that item has not landed when this one is built, add them here the same way.

What I want: `client.Audio(ctx, uniai.WithAudioProvider("doubao_speech"), …)` returns the transcript, with `WithAudioFile` and `WithAudioReader` input, like the OpenAI path.

First, find which Doubao ASR API can do that, and record the choice with sources and the check date:

1. The "turbo" (极速版) file recognition API (https://docs.volcengine.com/docs/6561/2608628): check whether it is synchronous and accepts uploaded audio (base64 or binary) rather than only a URL. If so, use it for `client.Audio`.
2. The standard file recognition API is asynchronous: `POST https://openspeech.bytedance.com/api/v3/auc/bigmodel/submit` with `X-Api-Key`, `X-Api-Resource-Id: volc.seedasr.auc` (2.0) or `volc.bigasr.auc` (1.0), `X-Api-Request-Id` (UUID, reused to query), `X-Api-Sequence: -1`; body `audio` {`url` (required), `format`, `codec`, `rate`, `bits`, `channel`} and `request` {`model_name: "bigmodel"`, `enable_itn`, `enable_punc`, `enable_speaker_info`, `show_utterances`, `language`, …}; status in the `X-Api-Status-Code` / `X-Api-Message` response headers; up to 512 MB and 5 hours; completion can take up to 3 hours. Then query the result (https://docs.volcengine.com/docs/doubao-voice/result-query-http-1, not yet read). Source: https://docs.volcengine.com/docs/doubao-voice/task-submission-http-1. It needs an audio URL, so it does not fit `client.Audio`'s byte and reader input. If the turbo API does not fit, add a separate call for it (for example `client.AudioTask` / submit + query by request ID, or a blocking helper that polls until the context ends) rather than forcing it into `client.Audio`, and accept an audio URL as input.
3. Streaming recognition over WebSocket (https://docs.volcengine.com/docs/doubao-voice/bidirectional-streaming-automatic-speech-recognition-websocket; resource IDs `volc.seedasr.sauc.duration` / `volc.seedasr.sauc.concurrent`) is out of scope for this item; mention it in the README as not supported.

Mapping:

- `Result.Text` from the recognized text; `Duration`, `Language` and `Segments` (from utterances, with `show_utterances`) where the API gives them. `Raw` keeps the response.
- `Options` gets a `Doubao` raw map for request fields (`enable_itn`, `enable_punc`, `language`, `corpus`, …). Fields uniai sets itself cannot be overridden; the caller's map is never mutated.
- Usage: report what the API reports (audio duration). Price it only from an official price page for the exact resource (billing: https://docs.volcengine.com/docs/6561/1359370), as an `audio` pricing rule with `usd_per_minute` if the price is in USD; do not convert CNY. Otherwise document it as unpriced.
- Check input formats and size limits against the docs and enforce them locally only on the official host, as the OpenAI 25 MB check does.

Follow the AGENTS.md compatibility checks. Tests: offline `httptest` mapping tests for the chosen API(s): request headers and body, a successful result, a failed status code, and (for the async API) pending then done. Add an env-gated integration test (`TEST_DOUBAO_SPEECH_API_KEY`, `TEST_DOUBAO_SPEECH_AUDIO_FILEPATH`). OpenAI and Cloudflare transcription must be unchanged.
