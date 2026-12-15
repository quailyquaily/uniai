---
branch: factory/FT8-minimax-base-normalization
round: 3
---
# MiniMax base normalization (global + CN hosts across Chat, TTS, ASR)

## lyric · 2026-12-15 21:38
支持 MiniMax 国内站，统一一个 `MiniMaxAPIBase` 同时跑通 Chat、TTS 和 ASR，让 uniai 先改再发版。

## 莱恩预研与设计（2026-12-15，基于 master `c4fba19` / `v0.1.88` + 官方文档与实测）

### 下游依赖
- **阻塞下游**：`quailyquaily/susanoo` 的 **FT5（MiniMax provider：文本生成 + TTS + ASR）** 依赖本条目合入并发布 **`v0.1.89`** 后再升级 uniai。

### 已核实事实与当前缺口
1. **官方三域名与路径实测（2026-12-15）**：
   - 国际站：`api.minimax.io`；国内站：`api.minimax.cn`（国内官方文档默认）、`api.minimaxi.com`；国内与国际站模型清单一致。
   - **Chat（Anthropic 兼容）**与 **ListModels** 仅在 `<host>/anthropic/v1/messages`、`<host>/anthropic/v1/models`；裸 `<host>/v1/messages` 一律 404。
   - **TTS** 仅在 `<host>/v1/t2a_v2`，**ASR** 仅在 `<host>/v1/speech_to_text`；带 `/anthropic` 前缀一律 404。
2. **ASR 50 MB 上限查证（2026-12-15）**：
   - 国际站文档（`https://platform.minimax.io/docs/api-reference/speech-to-text.md`，server `https://api.minimax.io`）与国内站文档（`https://platform.minimaxi.com/docs/api-reference/speech-to-text.md`，server `https://api.minimax.cn`）均明确：**单次音频文件不超过 50 MB（超出返回 413），时长不超过 500 秒（超出返回 400）**。国内站与国际站**同享 50 MB 上限**。
   - 代码现状：`internal/providers/minimax/asr.go:163` 调用 `isOfficialBase(base)`（定义在 `internal/providers/minimax/speech.go:429`）决定是否本地拦截超 50 MB 上传；但当前 `isOfficialBase` 只认 `api.minimax.io` 且要求 `u.Path` 为空（`speech_test.go:496` 甚至把 `https://api.minimaxi.com` 测为 `false`）。
3. **`master` 现状与缺口（基线 `v0.1.88` = `c4fba19`）**：
   - `c4fba19` 已在 `v0.1.88` 中：保持 `Config.MiniMaxAPIBase` 默认空值，未填时 Chat 走 `https://api.minimax.io/anthropic/v1`、TTS/ASR 走 `https://api.minimax.io`。
   - **缺口 1（Chat 侧）**：`client_config.go:141` 的 `resolveMiniMaxAPIBase` 在用户填裸国内 host（如 `https://api.minimax.cn`）或 `https://api.minimax.cn/v1` 时**不会补 `/anthropic`**，导致请求打到 `/v1/messages`（404）。
   - **缺口 2（Audio 侧）**：`client.go:79` 将用户 `MiniMaxAPIBase` 原样传入 `audio.Config`，`internal/providers/minimax/speech.go:395` 的 `endpointURL` 不剥离 `/anthropic`、`/anthropic/v1` 或 `/v1`，导致用户填 `https://api.minimax.cn/anthropic` 或 `https://api.minimax.io/anthropic/v1` 时 TTS/ASR 打到 `/anthropic/v1/t2a_v2` 或 `/v1/v1/t2a_v2`（404）。
   - **缺口 3（50 MB 上限）**：`isOfficialBase` 未在剥离路径后再判断，且未覆盖 `api.minimax.cn` 与 `api.minimaxi.com`。

### 最小改动归一化方案

原则：**不新增 Config 字段**，调用方只填一个 `Config.MiniMaxAPIBase`（任意常见写法），三条链路 + `ListModels` + 50 MB 上限各自收敛到正确路径；保留自定义反向代理（含自定义路径前缀如 `https://proxy.example/custom`）行为不变。

#### 1. 统一官方域名判定（单一事实源）
- 在 `internal/providers/minimax/speech.go` 中定义并导出 `IsOfficialHost(host string) bool`（小写、去掉末尾点号 `.` 后匹配）：
  - `api.minimax.io`
  - `api.minimaxi.com`
  - `api.minimax.cn`
- `client_config.go`（与 `config.go` 同属 `uniai` 包，已引入 `internal/providers/minimax`）直接复用 `minimax.IsOfficialHost`，避免两处维护域名列表产生漂移。

#### 2. Chat & ListModels 侧：`resolveMiniMaxAPIBase(base string) string`（`client_config.go`）
输入 `base` 先做 `trimmed := strings.TrimRight(strings.TrimSpace(base), "/")`：
1. `trimmed == ""` → `DefaultMiniMaxAPIBase + "/v1"`（即 `https://api.minimax.io/anthropic/v1`）。
2. `url.Parse(trimmed)` 失败，或含 `RawQuery`/`Fragment` → 原样返回 `trimmed`（保留既有防御行为）。
3. 令 `p := strings.TrimRight(u.Path, "/")`：
   - **`p == ""`**（裸 host，含三个官方 host 及裸代理/测试 `httptest.Server`）：补 `/anthropic/v1` → `<origin>/anthropic/v1`。
   - **`p == "/v1"` 且 `minimax.IsOfficialHost(u.Hostname())`**：将 `/v1` 重写为 `/anthropic/v1`（官方三域名 `/v1/messages` 必 404；非官方代理的 `https://proxy.example/v1` 则保持不动，不破坏外部 Anthropic 代理）。
   - **`strings.HasSuffix(p, "/v1")`**（如 `…/anthropic/v1`、`https://proxy.example/custom/v1`）：原样保留 `trimmed`。
   - **其他路径**（如 `…/anthropic`、`https://proxy.example/custom`）：补 `/v1` → `trimmed + "/v1"`。
- `Client.GetConfig()` 逻辑保持不变（空值返回 `DefaultMiniMaxAPIBase`，非空返回用户原值）。

#### 3. TTS & ASR 侧：`normalizeSpeechBase` / `endpointURL`（`internal/providers/minimax/speech.go`）
将解析与归一化收口到 `parseBase(base)`（或新增 `normalizeSpeechBase(base) (*url.URL, error)`，由 `endpointURL` 与 `isOfficialBase` 共用）：
1. `strings.TrimSpace(base)` 为空 → 使用 `DefaultAPIBase`（`https://api.minimax.io`）。
2. 解析 URL 并沿用既有合法性校验（仅允许 `http`/`https`、非空 host、禁止 userinfo / query / fragment）。
3. 去掉 `u.Path` 尾部斜杠，再按最长优先**最多剥离一次**精确路径后缀（带前导 `/` 匹配，避免误伤 `/myanthropic`）：
   - `strings.HasSuffix(p, "/anthropic/v1")` → 剥离 `/anthropic/v1`
   - `else if strings.HasSuffix(p, "/anthropic")` → 剥离 `/anthropic`
   - `else if strings.HasSuffix(p, "/v1")` → 剥离 `/v1`
4. 写回 `u.Path = p`（并清空 `u.RawPath`）；`endpointURL` 再拼 `speechPath`（`/v1/t2a_v2`）或 `asrPath`（`/v1/speech_to_text`）。
- 因归一化发生在 `internal/providers/minimax` 内部，无论通过 `uniai.Client`、`audio.Client` 还是直接调用 `minimax.Speak`/`Transcribe` 均可生效。

#### 4. 50 MB 上限判定：`isOfficialBase(base string) bool`（`internal/providers/minimax/speech.go`）
- 先经同一 `normalizeSpeechBase(base)` 解析并剥离 `/anthropic/v1`、`/anthropic`、`/v1` 后缀；
- 再判断：
  - `strings.EqualFold(u.Scheme, "https")`
  - `IsOfficialHost(u.Hostname())`（命中 `api.minimax.io` / `api.minimaxi.com` / `api.minimax.cn`）
  - 端口为空或 `443`
  - `u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""`
  - 剥离后 `strings.Trim(u.Path, "/") == ""`
- 结果：三个官方 host 无论配裸域、`/anthropic`、`/anthropic/v1` 还是 `/v1`（带或不带尾斜杠、`:443`、大小写、尾部点号），均启用本地 50 MB 上限；非官方 host、`http://`、非 443 端口、以及带额外路径前缀（如 `https://api.minimax.io/proxy`、`https://api.minimax.io/anthropic/v1/extra`）均不误触发。

#### 5. 归一化结果速查表
| 用户输入 `MiniMaxAPIBase` | Chat (`POST .../messages`) & ListModels (`GET .../models`) | TTS (`POST .../v1/t2a_v2`) & ASR (`POST .../v1/speech_to_text`) | 50 MB Cap |
| :--- | :--- | :--- | :---: |
| `""` / 空白 | `https://api.minimax.io/anthropic/v1/...` | `https://api.minimax.io/v1/...` | 是 |
| `https://<official>` / `https://<official>/` | `https://<official>/anthropic/v1/...` | `https://<official>/v1/...` | 是 |
| `https://<official>/anthropic` (`/` 同) | `https://<official>/anthropic/v1/...` | `https://<official>/v1/...` | 是 |
| `https://<official>/anthropic/v1` (`/` 同) | `https://<official>/anthropic/v1/...` | `https://<official>/v1/...` | 是 |
| `https://<official>/v1` (`/` 同) | `https://<official>/anthropic/v1/...` | `https://<official>/v1/...` | 是 |
| `https://proxy.example` (`/` 同) | `https://proxy.example/anthropic/v1/...` | `https://proxy.example/v1/...` | 否 |
| `https://proxy.example/anthropic` (`/` 同) | `https://proxy.example/anthropic/v1/...` | `https://proxy.example/v1/...` | 否 |
| `https://proxy.example/anthropic/v1` | `https://proxy.example/anthropic/v1/...` | `https://proxy.example/v1/...` | 否 |
| `https://proxy.example/custom` | `https://proxy.example/custom/v1/...` | `https://proxy.example/custom/v1/...` | 否 |
| `https://proxy.example/custom/v1` | `https://proxy.example/custom/v1/...` | `https://proxy.example/custom/v1/...` | 否 |
| `https://api.minimax.io/proxy` | `https://api.minimax.io/proxy/v1/...` | `https://api.minimax.io/proxy/v1/...` | 否 |

*(上表 `<official>` 指 `api.minimax.io`、`api.minimaxi.com`、`api.minimax.cn` 三者之一。)*

### 测试计划（全离线表驱动，严禁真实外网调用）
1. **`client_minimax_test.go`**：
   - 扩展 `TestConfigMiniMaxDefaultsAndResolution`：表驱动覆盖 3 个官方 host（`api.minimax.io`、`api.minimaxi.com`、`api.minimax.cn`）× 4 种写法（裸域、`/anthropic`、`/anthropic/v1`、`/v1`，含尾斜杠）+ 空值 + 自定义代理（裸域、`/anthropic`、`/custom`、`/custom/v1`、`/v1`）。
   - 扩展 `TestClientChatRoutesMiniMaxToAnthropicCompatible`：增加裸 `server.URL`（`baseSuffix: ""`）用例，验证打到 `/anthropic/v1/messages`。
2. **`client_minimax_speech_test.go`**：
   - 新增/扩展端到端表驱动测试：同一 `httptest.Server` 同时挂载 `/anthropic/v1/messages`、`/anthropic/v1/models`、`/v1/t2a_v2`、`/v1/speech_to_text`，遍历 `server.URL`、`server.URL + "/"`、`server.URL + "/anthropic"`、`server.URL + "/anthropic/"`、`server.URL + "/anthropic/v1"`、`server.URL + "/anthropic/v1/"`、`server.URL + "/v1"`，验证单 `Client` 下 Chat + ListModels + TTS + ASR 全部路由命中。
3. **`internal/providers/minimax/speech_test.go`**：
   - 新增 `TestEndpointURLNormalization`：覆盖 3 个官方 host × 4 种写法 + 尾斜杠 + 空值 + 自定义前缀（`/prefix/anthropic`、`/myanthropic`、`/custom`）+ 非法 URL（scheme/userinfo/query/fragment）对 `speechPath` 和 `asrPath` 的解析结果。
   - 更新 `TestIsOfficialBase`：`api.minimax.io`、`api.minimaxi.com`、`api.minimax.cn` 的裸域 / `:443` / 尾点 / 大小写 / `/anthropic` / `/anthropic/v1` / `/v1` 均为 `true`；`http://`、`:8443`、`/proxy`、`/anthropic/v1/extra`、`proxy.example.com` 均为 `false`。
4. **`internal/providers/minimax/asr_test.go`**：
   - 扩展 `TestTranscribe50MBCapOfficialHostOnly`：验证 `api.minimax.io`、`api.minimaxi.com`、`api.minimax.cn` 在裸域与带 `/anthropic`、`/anthropic/v1` 写法下均在上传前返回 `ErrAudioTooLarge`，自定义 `httptest.Server`（含带 `/anthropic` 后缀）不被本地拦截。
5. **文档同步**：更新 `README.md`、`config.go`、`audio/client.go`、`internal/providers/minimax/speech.go` 注释，明确说明三个官方 host（`api.minimax.io`、`api.minimax.cn`、`api.minimaxi.com`）均支持，且单一 `MiniMaxAPIBase` 可同时用于 Chat、ListModels、TTS 与 ASR。

### 版本与升级计划
- **目标发布版本：`v0.1.89`**（`c4fba19` 已包含在 `v0.1.88` 中，本版本在其上合入 FT8 归一化改动与测试/文档更新）。
- **兼容性与升级注意事项**：
  - 向后兼容现有调用方（不填 `MiniMaxAPIBase` 行为不变；填 `https://api.minimax.io/anthropic` 或自定义 `https://proxy.example/custom` 行为不变）。
  - 行为修正提醒：此前将 `MiniMaxAPIBase` 设为 `https://api.minimaxi.com` 的调用方，升级后 ASR 将与国际站一致启用本地 50 MB 预检（避免传完超限文件才收到上游 413）；Chat 将自动补 `/anthropic/v1` 而不再 404。
  - 若有外部调用方此前把 `MiniMaxAPIBase` 设成裸自定义域名并期望 Chat 命中 `<proxy>/v1/messages`（而非 `<proxy>/anthropic/v1/messages`），需显式配置为 `<proxy>/v1`。
  - 发布 `v0.1.89` 后即可解除 `susanoo` FT5 的前置阻塞。

### 验收标准
1. 单个 `uniai.Client` 配置任意官方 host（`api.minimax.io`、`api.minimaxi.com`、`api.minimax.cn`）的任意常见写法（空、裸域、`/anthropic`、`/anthropic/v1`、`/v1`，有无尾斜杠），Chat、ListModels、TTS、ASR 四条路径均归一化到正确 endpoint。
2. 三个官方 host 在上述全部写法下均触发 ASR 50 MB 本地限制；自定义代理与非根路径不误触发。
3. 既有 `https://proxy.example/custom`、`/custom/v1`、`https://proxy.example/anthropic` 测试全部保持通过。
4. `README.md` 与配置注释同步更新，与实现一致。
5. `gofmt -l .` 无输出，`go vet ./... && go test ./...` 全量通过。

## factory · plan · 2026-12-15 21:44
Behaviour:
1. One `Config.MiniMaxAPIBase` drives MiniMax Chat, ListModels, TTS and ASR. Empty stays as today: Chat/ListModels use `https://api.minimax.io/anthropic/v1`, TTS/ASR use `https://api.minimax.io/v1/...`.
2. All three official hosts (`api.minimax.io`, `api.minimaxi.com`, `api.minimax.cn`) accepted, in the common spellings: bare, `/anthropic`, `/anthropic/v1`, `/v1`, with or without a trailing slash, any case, optional `:443`, trailing dot.
3. Chat & ListModels resolve to `<origin>/anthropic/v1`; TTS & ASR resolve to `<origin>/v1/t2a_v2` and `<origin>/v1/speech_to_text`. No duplicated `/v1/v1` or `/anthropic/v1/t2a_v2`.
4. Custom proxies keep working unchanged: a bare proxy host gets `/anthropic/v1` for Chat; `https://proxy.example/custom` gets `/custom/v1`; `https://proxy.example/v1` is left alone (external Anthropic proxies); a proxy path is never rewritten.
5. The local 50 MB ASR cap applies on all three official hosts, whatever spelling, and only there: never for `http://`, a non-443 port, a custom host, or an official host with an extra path (`/proxy`, `/anthropic/v1/extra`).
6. Bad input stays bad: invalid URL, non-http(s) scheme, userinfo, query or fragment is rejected/follows the existing path unchanged.

Scope:
- `client_config.go`: `resolveMiniMaxAPIBase` — bare host gets `/anthropic/v1`; official-host `/v1` is rewritten to `/anthropic/v1`; other paths get `/v1`; a path already ending in `/v1` is kept.
- `internal/providers/minimax/speech.go`: exported `IsOfficialHost`, a shared `normalizeSpeechBase` used by `endpointURL` and `isOfficialBase`, which strips one `/anthropic/v1`, `/anthropic` or `/v1` suffix; `isOfficialBase` keeps its https / port / no-userinfo / no-query conditions and judges the stripped path.
- `config.go`, `audio/client.go`, `README.md` comments: name all three hosts and the single-base behaviour.
- Out of scope on purpose: no new Config field; no change to `Client.GetConfig()`; not the WebSocket/async TTS surfaces.

Decisions:
- `IsOfficialHost` is exported from `internal/providers/minimax` so `client_config.go` reuses one host list (no drift between the two packages).
- A bare non-official host gets `/anthropic/v1` in Chat, matching today's "a base without a trailing /v1 gets /v1 appended" plus the Anthropic prefix MiniMax needs; callers who want `<proxy>/v1/messages` set `<proxy>/v1` explicitly.
- ASR/TTS strip exactly one known suffix, longest first and matched with a leading `/`, so `/myanthropic` is untouched.
- Confirmed against master `c4fba19`: ASR 50 MB cap is decided at `asr.go:163` by `isOfficialBase`, and `speech_test.go:496` currently asserts `https://api.minimaxi.com` is not official — that test changes here.

Checking:
- `client_minimax_test.go`: extend `TestConfigMiniMaxDefaultsAndResolution` with the host x spelling table; extend `TestClientChatRoutesMiniMaxToAnthropicCompatible` with a bare `server.URL` case.
- `client_minimax_speech_test.go`: one `httptest.Server` serving `/anthropic/v1/messages`, `/anthropic/v1/models`, `/v1/t2a_v2`, `/v1/speech_to_text`, driven by one Client across the spellings.
- `internal/providers/minimax/speech_test.go`: new `TestEndpointURLNormalization`; rewrite `TestIsOfficialBase` for the three hosts and the negatives.
- `internal/providers/minimax/asr_test.go`: extend `TestTranscribe50MBCapOfficialHostOnly` to the three hosts x spellings, custom bases not capped.
- `go vet ./... && go test ./...` green, `gofmt -l .` empty. All table-driven and offline per the `rules`.

## factory · 2026-12-15 21:51
Built FT8 on `factory/FT8-minimax-base-normalization` from `origin/master` (`c4fba19`), head `d59f6f3`.

What changed:
- `internal/providers/minimax/speech.go`: exported `IsOfficialHost` for the three official hosts (`api.minimax.io`, `api.minimaxi.com`, `api.minimax.cn`); new `normalizeSpeechBase` strips one `/anthropic/v1`, `/anthropic` or `/v1` suffix; `endpointURL` and `isOfficialBase` both use it, so TTS/ASR land on `/v1/t2a_v2` and `/v1/speech_to_text` for any common spelling, and the 50 MB ASR cap now covers all three hosts.
- `client_config.go`: `resolveMiniMaxAPIBase` appends `/anthropic/v1` for a bare base, rewrites `/v1` on an official host to `/anthropic/v1`, keeps a custom `/v1` base unchanged, and appends `/v1` otherwise. `Client.GetConfig()` unchanged.
- `config.go`, `audio/client.go`, `README.md`: comments and MiniMax rows now name all three hosts and the single-`MiniMaxAPIBase` behaviour (checked 2026-12-15).

Decisions:
- `IsOfficialHost` exported so `client_config.go` and the `minimax` package share one host list.
- A bare custom proxy still gets `/anthropic/v1` for Chat; callers who want `<proxy>/v1/messages` set `<proxy>/v1` explicitly (unchanged for `https://proxy.example/custom`, `/custom/v1`, `/anthropic`).
- `resolveMiniMaxAPIBase` also treats a trailing `?` (`ForceQuery`) as a defensive pass-through.

Installs: none.

Tests: `go vet ./... && go test ./...` green; `gofmt -l .` empty. Extended `TestConfigMiniMaxDefaultsAndResolution`, `TestClientChatRoutesMiniMaxToAnthropicCompatible`, new `TestClientMiniMaxUnifiedBaseAcrossServices`, new `TestEndpointURLNormalization`, rewritten `TestIsOfficialBase`, extended `TestTranscribe50MBCapOfficialHostOnly`. All offline and table-driven.

Not checked: no live calls to the three MiniMax hosts (offline tests only).

Nothing was written outside the worktree and its `$TMPDIR`; nothing under `/tmp` is named after the item.

## factory · review · 2026-12-15 21:55
head: d59f6f3ea658ba02463f31f0f5f54a9eaacc7e60
verdict: fix
fix:
- [P1] internal/providers/minimax/speech.go:418: the official-path suffix match is case-sensitive while the plan promises "any case": `normalizeSpeechBase("https://api.minimax.cn/ANTHROPIC/V1")` keeps `/ANTHROPIC/V1`, so TTS/ASR hit `/ANTHROPIC/V1/v1/t2a_v2` (404) and `isOfficialBase` returns false, dropping the local 50 MB cap. Match the suffix case-insensitively on `u.Path` (compare `strings.ToLower(p)`, keep the stripped lowercase path), and rebuild the endpoint from the normalized path.
- [P1] client_config.go:157: same case bug on the Chat/ListModels side: `resolveMiniMaxAPIBase("https://api.minimax.cn/ANTHROPIC/V1")` returns `https://api.minimax.cn/ANTHROPIC/V1/v1` (404). Compare the path case-insensitively and emit `<origin>/anthropic/v1`.
notes:
- [P1] internal/providers/minimax/speech.go:418: `normalizeSpeechBase` strips a path suffix from every host, not only the official three, so a custom proxy path is rewritten: `https://proxy.example/custom/anthropic` now sends TTS to `/custom/v1/t2a_v2` instead of `/custom/anthropic/v1/t2a_v2`. Plan word 4 says "a proxy path is never rewritten"; restrict the strip to `IsOfficialHost(u.Hostname())` and fix the tests that pinned the rewritten form.
- [P2] client_config.go:141: a bare custom proxy host now gets `/anthropic/v1` (`https://proxy.example` → `https://proxy.example/anthropic/v1`), a behaviour change for callers pointing at an Anthropic-compatible proxy. The owner's table in the item says this, so it may be intended; if not, append `/anthropic/v1` only for official hosts. Decide and make the plan and README say one thing.
- [P3] the review-branch tests pin compatibility changes as expected (`internal/providers/minimax/speech_test.go`, `client_minimax_test.go`): once the two P1s are fixed, add mixed-case path cases for all three hosts across Chat, ListModels, TTS, ASR and the 50 MB cap, and a custom `/custom/anthropic` case.
- Verified by hand: `go vet ./... && go test ./...` green and `gofmt -l .` empty at `d59f6f3`; no `never` path changed; `Client.GetConfig()` unchanged; diff limited to README.md, audio/client.go, client_config.go, config.go and `internal/providers/minimax/` plus tests.

## factory · 2026-12-15 22:20
Fixed FT8 (round 2) on `factory/FT8-minimax-base-normalization`, head `bee39fc`.

Fix round for the review's `fix:` list:
- [P1] `internal/providers/minimax/speech.go`: `normalizeSpeechBase` now restricts the `/anthropic/v1`, `/anthropic`, `/v1` suffix strip to `IsOfficialHost(u.Hostname())` and matches case-insensitively (`strings.ToLower(p)`, stripped lowercase path kept), so `https://api.minimax.cn/ANTHROPIC/V1` reaches `/v1/t2a_v2` and `/v1/speech_to_text` and `isOfficialBase` still applies the local 50 MB cap. Custom proxy paths (e.g. `https://proxy.example/custom/anthropic`) are no longer rewritten.
- [P1] `client_config.go`: `resolveMiniMaxAPIBase` matches `/v1`, `/anthropic` and `/anthropic/v1` case-insensitively on official hosts and emits `<origin>/anthropic/v1`, so `https://api.minimax.cn/ANTHROPIC/V1` no longer becomes `.../ANTHROPIC/V1/v1`.
- [P2] kept, per the owner's table: a bare custom host (`https://proxy.example`) still gets `/anthropic/v1` for Chat/ListModels; README and comments say so consistently.
- [P3] tests: added mixed-case path cases for all three official hosts across Chat, ListModels, TTS, ASR and the 50 MB cap, plus `/custom/anthropic`; updated the custom-proxy cases that pinned the old rewrite.

Decisions:
- Bare custom host -> Chat `/anthropic/v1` is unchanged, matching the owner's table in the item body.
- The `minimax` suffix strip is official-host-only; a custom proxy path is never rewritten.

Installs: none.

Tests: `go vet ./... && go test -count=1 ./...` green (no FAIL); `gofmt -l .` empty.

Not checked: no live calls to the three MiniMax hosts (offline tests only).

Nothing was written outside the worktree and its `$TMPDIR`; nothing under `/tmp` is named after the item.

## factory · review · 2026-12-15 22:22
head: bee39fcff60398f178587e38c8e176a31aa5b9a8
verdict: fix
fix:
- [P1] internal/providers/minimax/speech.go:429: `normalizeSpeechBase` sets `u.RawPath = ""` unconditionally, so a custom proxy base with percent-escapes is rewritten: `https://proxy.example/tenant%2Fabc` becomes `https://proxy.example/tenant/abc`, and TTS/ASR hit a different endpoint. Plan word 4 says a proxy path is never rewritten. Keep the original `RawPath` (or `u.String()`) unless a suffix was actually stripped, and add a custom escaped-path regression test.
notes:
- [P2] internal/providers/minimax/speech.go:418: the suffix strip lowercases the whole path on official hosts, not only the compared suffix: `https://api.minimax.io/Proxy/ANTHROPIC/V1` becomes `/proxy` (and `isOfficialBase` then caps it, though the plan lists an extra path under `/proxy` as not capped). Compare the suffix case-insensitively but keep the caller's original prefix case.
- [P2] internal/providers/minimax/asr.go / speech.go: the same official-host-only strip now means `https://api.minimaxi.com` spelled with a path such as `/anthropic/v1/extra` is left as `/anthropic/v1/extra` and correctly not capped — verified by hand, no change needed.
- [P3] client_config.go: the `?` (ForceQuery) base is passed through unchanged, which the Anthropic client can turn into a bad URL; this matches master's behaviour and the plan's "query … follows the existing path unchanged", so it is pre-existing and out of scope for this item.
- Verified by hand at `bee39fc`: `go vet ./... && go test ./...` green, `gofmt -l .` empty, `git diff origin/master...HEAD` limited to README.md, audio/client.go, client_config.go, config.go and `internal/providers/minimax/` plus tests; no `never` path changed; `Client.GetConfig()` unchanged; mixed-case, trailing-slash/dot, `:443` and the three-host ASR cap behaviour all pass in the new tests.

## factory · 2026-12-15 22:26
Fixed FT8 (round 3) on `factory/FT8-minimax-base-normalization`, head `81cfbf0`.

Fix round for the review's `fix:` list:
- [P1] `internal/providers/minimax/speech.go`: `normalizeSpeechBase` no longer clears `u.RawPath`. It keeps the caller's path encoding: a custom proxy base with percent-escapes (`https://proxy.example/tenant%2Fabc`) and a trailing encoded slash are preserved, and an official-host suffix is stripped from both the decoded and the escaped path so `/Proxy%2FSub/ANTHROPIC/V1` keeps its prefix. `isOfficialBase` now judges `u.EscapedPath()`, so `https://api.minimax.io/%2F` is not treated as a bare official path.
- [P2] `internal/providers/minimax/speech.go`: the suffix strip matches the official ASCII suffixes case-insensitively without lowercasing the whole path, so `https://api.minimax.io/Proxy/ANTHROPIC/V1` keeps `/Proxy` and is correctly not capped.

Decisions:
- Suffix matching uses byte-level ASCII case-folding (not `strings.ToLower`) so a non-ASCII rune cannot shift slice indices, and the caller's prefix case is preserved.
- When `u.RawPath` is set, trailing-slash trimming and suffix matching work on the escaped path too, so `%2F` is never misread as a path separator.

Installs: none.

Tests: `gofmt -l .` empty; `go vet ./... && go test -count=1 ./...` green. Added `TestNormalizeSpeechBasePreservesEscapesAndPrefixCase`, extended `TestIsOfficialBase` and `TestEndpointURLNormalization` with escaped-path, mixed-case-prefix and `%2F` cases.

Not checked: no live calls to the three MiniMax hosts (offline tests only).

Nothing was written outside the worktree and its `$TMPDIR`; nothing under `/tmp` is named after the item.

## factory · review · 2026-12-15 22:30
head: 81cfbf0df45cf4c062ea078ca0cad6f3442a4159
verdict: pass
notes:
- [P3] client_config.go:154: `resolveMiniMaxAPIBase` decides the `/v1` suffix on the decoded `u.Path`, so a custom proxy base whose last segment percent-encodes a slash and ends in `v1` is treated as already ending in `/v1`: `https://proxy.example/tenant%2Fv1` now stays `.../tenant%2Fv1` (Chat hits `/tenant%2Fv1/messages`) where master appended `/v1`. This is an intentional-looking consequence of honoring the item's rule that a custom proxy path is never rewritten, it is undocumented input, and the escaped forms the item does name (`/anthropic%2Fv1`) resolve more correctly than before; no test pins it. If it should follow master, compare on `u.EscapedPath()` and add a case.
- [P3] resolveMiniMaxAPIBase still passes a trailing `?` (`ForceQuery`) through unchanged (client_config.go:157), which the Anthropic client then builds into a bad URL; master had the same gap, so it is pre-existing and out of scope here.
- Verified by hand at `81cfbf0`: `gofmt -l .` empty; `go vet ./... && go test -count=1 ./...` green. Round-3 fixes hold: `normalizeSpeechBase` keeps `u.RawPath` and the caller's prefix case (`/Proxy%2FSub/ANTHROPIC/V1` -> `/Proxy%2FSub`), and `isOfficialBase` judges `u.EscapedPath()`, so `https://api.minimax.io/%2F` is not capped and `https://api.minimax.io/Proxy/ANTHROPIC/V1` keeps `/Proxy` and is not capped. `git diff origin/master...HEAD` limited to README.md, audio/client.go, client_config.go, config.go and `internal/providers/minimax/` plus tests; no `never` path changed; `Client.GetConfig()` unchanged.

## factory · 2026-12-16 00:44
Merged into master and shipped.

- Merge commit: `c263d18f22f5b7f6cb6b8ccb14eaf4efaa92f5a5` (Merge FT8: MiniMax base normalization).
- Tag: `v0.1.89`, pushed atomically with master (`c4fba19..c263d18`).
- Tests on the merged base: `go vet ./... && go test ./...` green, 0 failures; the `internal/providers/minimax` package passes.
- GitHub: no linked issue or PR (no `source`, no Closes/Fixes/Resolves), so nothing to close.
- Branch `factory/FT8-minimax-base-normalization` kept (ship has no `clean` action); its head `81cfbf0` is now in master.
- Downstream: `quailyquaily/susanoo` FT5 is unblocked — it can upgrade uniai to `v0.1.89`.
