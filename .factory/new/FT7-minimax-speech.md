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
