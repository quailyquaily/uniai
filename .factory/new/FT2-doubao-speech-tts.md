# Doubao Speech text-to-speech

## lyricat · 2026-12-07 23:07
Add Doubao text-to-speech to `client.Speech`. It comes from Volcengine's Doubao Speech service (豆包语音), not from Ark: its own hosts, its own API key, not OpenAI-compatible. Keep it separate from the Ark chat provider item.

What I want:

- A speech provider `doubao_speech`, picked with `WithSpeechProvider("doubao_speech")`. OpenAI stays the default.
- New config fields: `DoubaoSpeechAPIKey` and `DoubaoSpeechAPIBase` in `Config`, passed through to `audio.Config`. Document them in the README configuration section and `env.example.sh`.
- Use the TTS 3.0 HTTP streaming API by default, because it gives mp3 and ogg_opus, which the OpenAI Realtime route cannot:
  - `POST https://voice.cn-beijing.volces.com/api/v3/text-to-speech/{voice_id}/streaming`, headers `X-Api-Key`, `Content-Type: application/json`, optional `X-Request-Id`.
  - Body: `text` (max 10,000 characters), `model_id` (default `doubao-seed-tts-3.0`), `language_code`, `output_format` {`format`: mp3 (default), pcm, ogg_opus; `sample_rate`; `bit_rate`}, `voice_settings` {`speed` 0.5-2.0, `volume` 0.5-2.0, `pitch` -12..12, `instructions`, …}, and more.
  - Response: `text/plain` JSON lines: `ready`, `audio` (base64, concatenate in order), `alignment` (with `enable_subtitle`), `final`; errors in the HTTP error body (`type`, `code`, `message`, `param`, `request_id`). Lines may span HTTP chunks.
  - Source: https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-http-streaming
- Decide whether to also support TTS 2.0 (`POST https://openspeech.bytedance.com/api/v3/tts/unidirectional`, headers `X-Api-Key`, `X-Api-Resource-Id: seed-tts-2.0` or `seed-icl-2.0`, `X-Api-Request-Id`; adds wav and more sample rates; reports `usage.text_words`). Source: https://docs.volcengine.com/docs/doubao-voice/unidirectional-streaming-text-to-speech-http. Only if it fits cleanly: e.g. by model ID or a raw option. Otherwise leave it out and say so in the README.

Mapping onto the existing speech API (`audio/speech.go`):

- `SpeechRequest.Voice` is the voice ID (path segment), `Input` is `text`, `Speed` maps to `voice_settings.speed`, `Instructions` to `voice_settings.instructions`, `Format` to `output_format.format`. Add the SpeechFormat constants these need (mp3, ogg_opus) without changing the meaning of the existing ones; keep returning `ErrUnsupportedSpeechFormat` for formats a provider cannot produce.
- `SpeechOptions` gets a `Doubao` raw map merged into the body. Raw options must not override what the public fields set; conflicts are errors; never mutate the caller's map. Validate the documented ranges locally on the official host only, as the OpenAI route does.
- `Speech` returns at the first audio chunk, so HTTP and `error` events before audio are returned synchronously; the rest streams through `SpeechResult.Audio` without buffering, ending with the error that ended the stream if it failed. `Transcript()` stays empty unless the provider gives one.
- Usage: report what the response reports; `InputCharacters` is always set. Do not add prices unless an official price page gives them for this exact model; if not, document that Doubao speech is unpriced.

Check the current docs before implementing (AGENTS.md compatibility checks, with source links and check date): voice list (https://docs.volcengine.com/docs/6561/1257544), billing (https://docs.volcengine.com/docs/6561/1359370), and whether the TTS 3.0 WebSocket variant matters. BytePlus equivalents: add only if an official BytePlus page documents them.

Tests: offline, with an `httptest` server that streams JSON lines split across chunks: format and voice mapping, raw option conflicts, an error before audio, an error mid-stream, and that `client.Audio` and OpenAI `Speech` are unchanged. Add an env-gated integration test (`TEST_DOUBAO_SPEECH_API_KEY`, `TEST_DOUBAO_SPEECH_VOICE`).
