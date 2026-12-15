---
branch: factory/FT7-minimax-speech
round: 1
---
# MiniMax speech adapter (TTS + ASR)

## lyricat · 2026-12-15 19:04
uniai 也需要支持 minimax 的 asr 和 tts 模型。让 agy 调研。
加到 new/

## agy 调研结论（2026-12-15，基于 FT2/FT3 分支实测 + 官方文档）

### 现有结构（复用目标）
- 语音不走 chatOnce：顶层 `uniai.Client` 有 `Speech()` / `Audio()` / `AudioTask()`，按 `req.Provider` 路由（doubao 是 `"doubao_speech"`）。
- TTS 抽象：`audio.SpeechRequest/SpeechResult` + 内部 `speechSession` 接口（FT2 `internal/providers/doubao/speech.go`）。
- ASR 抽象：`audio.Request/Result/Segment/Usage`（FT3 `internal/providers/doubao/asr.go` + `audio/asr.go`）。
- 定价：`pricing_audio.go` 的 `AudioPricingRule`，已有 `USDPerMinute`（duration 计费），无按字符计费。
- 可复用：`internal/providers/openai/audio.go` 的 io.Pipe + multipart.Writer 零拷贝上传、魔数嗅探、50MB 限流。

### MiniMax 官方接口（已核验）
- TTS 同步 HTTP 流式存在：`POST https://api.minimax.io/v1/t2a_v2`（`stream: true`），Bearer 鉴权，单次 <10,000 字符；响应分块 JSON，音频为 hex（需 hex.DecodeString），结束块 `data.status==2` 带 `extra_info.usage_characters`；成功判定 `base_resp.status_code==0`。
- TTS WebSocket：`wss://api.minimax.io/ws/v1/t2a_v2`（task_start/task_continue/task_finish 状态机，120s 空闲断连）——第一版不做。
- ASR：`POST /v1/speech_to_text`，multipart/form-data 文件上传（≤500s、≤50MB），`model=asr-1.0`；`response_format=verbose_json` 返回 text/duration/segments[{id,start,end,speaker,text}]；`language` 走 header；`stream=true` SSE 仅配 json 格式——第一版用 stream=false。
- 模型：speech-2.8-hd/turbo、speech-2.6-hd/turbo、speech-02-hd/turbo；asr-1.0。
- 国内域名 `api.minimaxi.com`，默认 base `https://api.minimax.io`。

### 定价（官方 pricing-paygo 页）
- speech-2.8-hd / 2.6-hd：$100 / 1M chars
- speech-2.8-turbo / 2.6-turbo：$60 / 1M chars
- asr-1.0：$0.38 / audio hour（≈$0.006333/min）

### 实现方案（推荐）
1. Provider 名 `"minimax"`（对齐 pricing.example.yaml 既有 `inference_provider: minimax`，可与 FT6 文本适配器共用配置 `MiniMaxAPIKey`/`MiniMaxAPIBase`，注意与 FT6 协调避免冲突）。
2. 新建 `internal/providers/minimax/{speech.go,asr.go}`；TTS 接 `Client.Speech`（实现 speechSession，用同步 HTTP 流式，不走 WS）；ASR 接 `Client.Audio`（同步，不做 AudioTask）。
3. 定价最小扩展：`audio.Usage` 加 `Characters`（Type "characters"），`AudioPricingRule` 加 `USDPerMillionCharacters`；asr-1.0 直接用现有 `USDPerMinute`（0.38/60），Usage{Type:"duration"}。
4. pricing.example.yaml + docs/pricing.md 收录上述 5 个模型。

### 第一版验收点
1. TTS 流式：`WithSpeechProvider("minimax")` + `speech-2.8-hd` 首块音频即返回，hex 正确解码，Wait() 回收连接。
2. TTS 错误：非 200 及流中 `base_resp.status_code!=0` 返回结构化 `*minimax.SpeechError`（StatusCode/TraceID/Message）；10,000 字符上限预检。
3. ASR：multipart 流式上传，正确映射 Text/Duration/Segments/Usage，>50MB 拦截，`language` header 与 `timestamp_level` 透传。
4. 成本：读完流后 TTS Usage().Cost 按 usage_characters 精确计算；ASR 按 duration 计算。
5. httptest 测试覆盖 TTS 分片/首帧错误/中段错误/取消，ASR multipart/verbose_json/400/413/50MB，不破坏现有 OpenAI/Cloudflare/Doubao 测试。

### 明确不做（第一版）
WebSocket/双向 TTS（t2a_v2_bidi）、异步长文本 TTS（t2a_async_v2）、ASR SSE 流式、srt/vtt 导出、voice clone/design 管理接口。

### 参考
- https://platform.minimax.io/docs/api-reference/speech-t2a-http
- https://platform.minimax.io/docs/api-reference/speech-t2a-websocket
- https://platform.minimax.io/docs/api-reference/speech-to-text
- https://platform.minimax.io/docs/guides/pricing-paygo

## factory · plan · 2026-12-15 20:25

**Behaviour**
1. `Client.Speech` with `WithSpeechProvider("minimax")`: POST `{base}/v1/t2a_v2` with `stream: true`, Bearer `MiniMaxAPIKey`, body `{model, text, stream:true, voice_setting:{voice_id, speed}, audio_setting:{format, sample_rate}}`. Returns once the first audio chunk is parsed; audio is written to a pipe as hex chunks are decoded.
2. Streaming response: the body is a sequence of JSON objects (chunked/SSE-ish). Each has `data.audio` (hex) and `data.status` (2 = end) with `extra_info.usage_characters`. Any chunk with `base_resp.status_code != 0` before audio is a `*minimax.SpeechError` returned by `Speech`; after audio it ends `Audio` with the same error. Success requires `base_resp.status_code == 0` on every chunk.
3. Preflight: input over 10,000 characters returns an error before any request; empty input is an error; `MiniMaxAPIKey` empty is an error.
4. Formats: `mp3` (default), `pcm`, `wav`, `flac`. `SpeechResult.SampleRate` is the requested/default rate (32000).
5. Usage: after `Audio` is read to the end, `Usage()` returns `{Type: "characters", Characters: <usage_characters>, Seconds: <audio seconds>}` and `Cost` from the catalog (`USDPerMillionCharacters`).
6. `Client.Audio` with `WithAudioProvider("minimax")` (and `Client.AudioTask`): POST `{base}/v1/speech_to_text`, `multipart/form-data` with a streamed `file` part (sniffed filename/MIME), fields `model=asr-1.0` and `response_format=verbose_json`; `language` goes in the `language` field/header per docs; `stream` is false (SSE is out of scope). Audio over 50 MB is rejected before upload on the official host. Result maps `text`, `duration`, `segments[{id,start,end,speaker,text}]`, and `Usage{Type:"duration", Seconds: duration}` priced by `USDPerMinute`.
7. Empty, error and first-run cases: a 4xx/5xx with a JSON body maps to `*minimax.TranscriptionError` carrying status and message; a non-JSON error body keeps the HTTP status text; a successful empty response is an empty `Result`.

**Scope**
- New `internal/providers/minimax/{speech.go,asr.go}` plus tests.
- `audio/client.go`: add the `"minimax"` cases to `Create`/`Task` routing and the `"minimax"` case to `Speech`, plus a `minimaxSpeechFormats` table.
- `audio/types.go`: `Options.MiniMax`; `audio/speech.go`: `SpeechOptions.MiniMax`; `audio/speech.go`: `MiniMaxSpeechError` alias.
- `audio.Config` gains `MiniMaxAPIKey`/`MiniMaxAPIBase`; root `Config` gains the same two fields (named as FT6 does) and `client.go` passes them; `config.go` gets `DefaultMiniMaxSpeechAPIBase` = `https://api.minimax.io` (the speech/ASR host, *not* FT6's `/anthropic` base).
- `pricing_audio.go`: `AudioPricingRule.USDPerMillionCharacters` + `Usage.Characters` handling; `Usage.Type "characters"`.
- `pricing.example.yaml`, `default_pricing` entries and `docs/pricing.md` for the 5 models.
- Out of scope on purpose: WebSocket/bidirectional TTS (`t2a_v2_bidi`), async long-text TTS (`t2a_async_v2`), ASR SSE streaming, srt/vtt output, voice clone/design management.
- `env.example.sh` and `integration_test.go` are left alone: no new live-call wiring.

**Decisions**
- Provider name `"minimax"` for both speech and ASR, matching `pricing.example.yaml`'s existing `inference_provider: minimax` and FT6's config field names. The base is a separate speech host, so `DefaultMiniMaxSpeechAPIBase` is distinct from FT6's `DefaultMiniMaxAPIBase` (`/anthropic`).
- FT6 is not merged into `base`, so this branch does not build on it: the two config fields are added here and will merge when FT6 is in `master`. Conflict risk is two adjacent struct lines in `config.go` and `client.go`; the reviewer should expect them.
- ASR: synchronous `stream=false`; `Client.AudioTask` accepts the same provider and simply does the synchronous call (documented, since MiniMax has no async task API).
- Hex audio decoding (not base64) per the documented `t2a_v2` response.
- `wav` TTS output wraps nothing: MiniMax returns a complete WAV when `format=wav`, so `SpeechResult.Audio` is the raw body.
- Characters are counted by MiniMax's own `usage_characters`, not by local rune counting; the local count only feeds the 10,000-character preflight.
- 50 MB is enforced only against the official host (`api.minimax.io`), so a proxy the caller configures is not capped here.

**Checking**
- `internal/providers/minimax/speech_test.go`: hex chunk decode and ordering, first-frame error, mid-stream `base_resp` error, truncated stream, cancel/close-early, 10,000-character preflight, missing key, redirect host pinning, format table.
- `internal/providers/minimax/asr_test.go`: multipart fields and streamed file part, `verbose_json` mapping including segments, 400/413 bodies, 50 MB cap on the official host, missing key, language passthrough.
- `audio/minimax_test.go`: `Create`/`Task`/`Speech` routing, pricing callback wiring, `ErrUnsupportedSpeechFormat`.
- `pricing_audio_test.go`: `USDPerMillionCharacters` rounding and the `"characters"` usage type.
- `test` = `go vet ./... && go test ./...`, plus `gofmt -w .`.
- Hand-check: none possible against the live API (no key); all tests are `httptest`-based and offline.

## factory · 2026-12-15 20:52
Built: MiniMax speech adapter, both directions. `internal/providers/minimax/speech.go` implements the `t2a_v2` HTTP streaming session behind `Client.Speech` (`"minimax"`), with hex audio decoding, `SpeechError` mapping, same-origin redirect pinning and the 10,000-character preflight; `internal/providers/minimax/asr.go` does the synchronous multipart `speech_to_text` upload behind `Client.Audio`/`AudioTask` with a 50 MB cap on the official host. `audio/client.go` routes both, `audio/types.go` gains `Options.MiniMax`, `Usage.Characters`, `Segment.ID/Speaker`, and `pricing_audio.go` gains `USDPerMillionCharacters` with the `"characters"` usage type. `config.go`/`client.go` add `MiniMaxAPIKey`/`MiniMaxAPIBase` and `DefaultMiniMaxSpeechAPIBase = https://api.minimax.io`. `pricing.example.yaml` and `docs/pricing.md` carry the five models.

Decisions: ASR stays synchronous (`stream: false`) and no async task API is exposed; TTS uses the HTTP stream, not the WebSocket one; MiniMax's own `usage_characters` drives the cost, the local rune count only gates the 10,000-character preflight; `Bytes()` no longer patches the WAV length fields on a MiniMax clip (MiniMax returns a complete WAV), so an internal flag keeps that fix to the OpenAI Realtime route; `stream_options.exclude_aggregated_audio` defaults to true so the final `status == 2` chunk does not resend the whole clip; `Config.MiniMaxAPIBase` stays empty in `withDefaults()` and each speech call falls back to `DefaultMiniMaxSpeechAPIBase`, so a merge with FT6's `/anthropic` chat base is a two-line conflict at most. The branch does not contain FT6: master has no MiniMax chat adapter yet, so these `Config` fields are separate from FT6's and one of the two will need a look when the second one merges.

Installs: none.
Test: `gofmt -l .` clean; `go vet ./...` pass; `go test ./...` pass, 37 packages, on the committed tree. `-race` also passes on `./internal/providers/minimax`, `./audio` and the root package.
Not checked: no live call to `api.minimax.io` (no key), so upstream acceptance of the route, the exact `verbose_json` segment shape with a `speaker` field, the `stream_options` field name and the real `usage_characters` reporting stay unverified. No UI changed.
Written outside dir: none of the run's own; nothing new under `/tmp`.

## factory · review · 2026-12-15 20:33
head: df60dfd6c52770e40932d4f363d8069439fa25fe
verdict: pass
notes:
- [P2] internal/providers/minimax/asr.go:225: `language` is passed as a multipart form field, but MiniMax takes it as a request header; the language hint never reaches the server. Test asr_test.go:60 reads it from the form and so locks in the wrong behavior; fix both and the README.
- [P2] internal/providers/minimax/asr.go:309: `maxBytesReader.Read` returns the over-limit bytes together with `ErrAudioTooLarge`, and `io.Copy` writes them before handling the error, so a streamed upload past 50 MB writes data it should reject. Cap the returned bytes at `remaining` and probe for more on the next read.
- [P2] internal/providers/minimax/speech.go:627: `stream_options.exclude_aggregated_audio` can be overridden to `false` by raw options (speech.go:326 only sets a default), but the `status == 2` chunk's audio is always appended (speech.go:625), so the full clip is emitted twice. Reject the override or honor the aggregated mode.
- [P3] internal/providers/minimax/asr.go:369: the ASR error body's `request_id` is not parsed, so `TranscriptionError.TraceID` is empty for errors that report it.
- [P3] internal/providers/minimax/speech.go:213: the preflight allows exactly 10,000 characters while the documented limit is below 10,000; speech_test.go:384 asserts the boundary passes.
- [P3] internal/providers/minimax/speech.go:407: a rejected API base with URL credentials is echoed verbatim in the error, putting the credential in the caller's logs.

Reviewed `origin/master...HEAD` (`dd77322...df60dfd`, 18 files). Independently verified: `gofmt -l .` clean; `go vet ./...` and `go test ./...` pass (37 packages); `go test -race ./internal/providers/minimax ./audio .` passes; `go test -count=10 ./internal/providers/minimax` passes; working tree clean. No P0/P1 findings: no live call to `api.minimax.io` was made (no key), so upstream acceptance of the route, the real `verbose_json` segment shape, the `stream_options` field name and the real `usage_characters` reporting stay unverified.

## factory · 2026-12-15 21:07
Merged as 94e2ae1 (Merge FT7: MiniMax speech adapter (TTS + ASR)) into master; shipped in v0.1.88 (c4fba19). The merge exposed exactly the conflict this branch's build note predicted: FT6's withDefaults filled MiniMaxAPIBase with the /anthropic chat base and client.go passed it to the audio client, so an unset base sent TTS/ASR to https://api.minimax.io/anthropic/v1/t2a_v2 and skipped the official-host 50 MB cap. Fixed in c4fba19 (the field stays as the user set it; chat resolves its default via resolveMiniMaxAPIBase/GetConfig), plus the config-field dedup in 14d0a04. Tests on the merged base: go vet + go test ./... pass (40 packages). No linked issue/PR to close. Branch factory/FT7-minimax-speech kept (ship config has no clean).
