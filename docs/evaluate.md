# Evaluate：结构化判断

`Client.Evaluate` 接收共享状态和具名问题，返回真假判断、选项或等级评分。原生路径有三条：TypeSafe AI 的 Jev、OpenAI Decisions 和 Gemini Decisions；Chat 模拟路径复用现有 Chat provider，包括使用兼容接口的自部署 Qwen。

批量检查延迟和判断结果可使用 [evalbench](../cmd/evalbench/README.md)：从环境变量读取连接配置，内置 18 个场景、360 条带预期答案的案例，支持 JSON 报告。

## 原生 Jev

```go
package main

import (
    "context"
    "log"
    "os"
    "time"

    "github.com/quailyquaily/uniai"
    "github.com/quailyquaily/uniai/evaluate"
)

func main() {
    client := uniai.New(uniai.Config{
        TypeSafeAPIKey: os.Getenv("TYPESAFE_API_KEY"),
        EvaluateModel: "jev-1.13.0",
    })
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    result, err := client.Evaluate(ctx, evaluate.Request{
        State: map[string]any{
            "message": "我重复付了两次款，请退回多付的一笔。",
        },
        Questions: map[string]evaluate.Question{
            "refund": {
                Kind: evaluate.Boolean,
                Instructions: "用户是否请求退款？",
            },
            "team": {
                Kind: evaluate.Choice,
                Instructions: "哪个团队应处理这个请求？",
                Options: map[string]any{
                    "billing": "支付、账单和退款",
                    "support": "产品使用和技术支持",
                },
            },
            "urgency": {
                Kind: evaluate.Score,
                Instructions: "按影响范围判断紧急程度。",
                Levels: []any{"一般咨询", "单个用户受影响", "服务大面积不可用"},
            },
        },
    })
    if err != nil {
        log.Fatal(err)
    }
    log.Println("model:", result.Model, "emulated:", result.Emulated)
    if p := result.Answers["refund"].ProbabilityTrue; p != nil {
        log.Println("refund probability:", *p)
    }
    log.Println("team:", result.Answers["team"].Selected)
    log.Println("urgency:", *result.Answers["urgency"].ScoreValue)
}
```

TypeSafe 使用 `POST /v1/systemone` 和 Bearer API key。`TypeSafeAPIBase` 默认是 `https://api.typesafe.ai/v1`；客户端在 base 后追加 `/systemone`。原生请求优先使用 `EvaluateHTTPClient`，未设置时回退到 `Config.HTTPClient`，再回退到默认 HTTP client。[上游接口](https://docs.typesafe.ai/api)

## 原生 OpenAI Decisions

同一份请求可通过 OpenAI 的 `POST /v1/decisions` 执行：

```go
client := uniai.New(uniai.Config{
    OpenAIAPIKey: os.Getenv("OPENAI_API_KEY"),
    EvaluateProvider: "openai",
    EvaluateModel: "gpt-6-luna",
})
result, err := client.Evaluate(ctx, evaluate.Request{
    State: "我重复付了两次款，请退回多付的一笔。",
    Questions: map[string]evaluate.Question{
        "refund": {Kind: evaluate.Boolean, Instructions: "用户是否请求退款？"},
    },
})
```

复用 `OpenAIAPIKey`、`OpenAIAPIBase`、`EvaluateHTTPClient` 和 `Debug`。Base 默认是 `https://api.openai.com/v1`，适配器追加 `/decisions`。不继承 Chat 的模型、生成参数或 `ChatHeaders`。

截至 2026-10-13，官方接口处于 public beta，仅支持 `gpt-6-luna`。适配器不硬编码模型白名单；模型可用性由上游校验。[官方指南](https://developers.openai.com/api/docs/guides/decisions)

转换规则如下：

- `State` 字符串直接作为 `input`；对象和数组编码为 JSON 文本。本适配器暂不支持图片输入，包含图片 URL 的状态仍是文本，不会自动转换成图片消息。
- `Instructions` 和描述字段中的字符串保持原文，对象和数组编码为 JSON 文本。
- `Boolean` 转为 `predicate`；非 null 的 `TrueDescription`、`FalseDescription` 分别以 `True criteria:`、`False criteria:` 追加到指令。
- `Choice` 的选项 ID 转为字符串 `value`，描述转为 `description`，null 描述省略。问题和选项按 ID 排序，问题 ID 写入 `name`。
- `Score` 保留 Levels 顺序，等级 label 使用从 0 开始的索引字符串，description 使用等级描述。结果按 `name` 关联，评分和概率保留上游数值。

`choice`、`score` 的 confidence 保存在 `ProviderMetadata["openai"].answers[问题ID].confidence` 中。所有类型都可能返回 `refusal`；任一问题拒答会返回 `ErrInvalidResponse`，`Answers` 为 nil，`Raw` 和可解析的用量仍保留。不返回部分成功答案，也不自动改用 Chat。[接口参考](https://developers.openai.com/api/reference/resources/decisions/methods/create)

## 原生 Gemini Decisions

Provider 为 `gemini` 且模型是 `gemini-decision-2` 或 `gemini-decision-1` 时，同一份请求通过 Gemini Developer API 的 `POST /v1beta/decisions` 执行：

```go
client := uniai.New(uniai.Config{
    GeminiAPIKey: os.Getenv("GEMINI_API_KEY"),
    EvaluateProvider: "gemini",
    EvaluateModel: "gemini-decision-2",
})
result, err := client.Evaluate(ctx, evaluate.Request{
    State: "我重复付了两次款，请退回多付的一笔。",
    Questions: map[string]evaluate.Question{
        "refund": {Kind: evaluate.Boolean, Instructions: "用户是否请求退款？"},
    },
})
```

复用 `GeminiAPIKey`、`GeminiAPIBase`、`EvaluateHTTPClient` 和 `Debug`，没有新增配置字段。Base 默认是 `https://generativelanguage.googleapis.com`；与 Gemini Chat 共用的 base 可以带 `/v1beta`、`/v1`、`/v1beta/openai` 等后缀，适配器去掉后缀再追加 `/v1beta/decisions`。API key 只通过 `x-goog-api-key` 请求头发送，不放入 URL；调试日志中的 key 会被替换。适配器不跟随任何重定向，也不调用 `EvaluateHTTPClient` 自带的 `CheckRedirect`，避免 key 和状态被转发到其他地址；收到重定向时返回带原始 3xx 状态码的 `*evaluate.APIError`，错误文本不含 `Location`。传输错误中的 URL 只保留端点的 scheme、主机和路径。Base 必须带主机名；主机名按传输层实际解析的形式（IDNA 转换、小写、去掉末尾的点）判断是否为官方主机，官方主机只接受 `https`。

以下内容于 2026-12-21 对照 Google 官方文档核对：[Decisions API 指南](https://aistudio.google.com/docs/decisions-api)、[接口参考](https://aistudio.google.com/api-reference/decisions)、[Gemini Decision 2 模型页](https://aistudio.google.com/docs/models/gemini-decision-2)、[Gemini Decision 1 模型页](https://aistudio.google.com/docs/models/gemini-decision-1)、[价格页](https://aistudio.google.com/docs/pricing#gemini-decision-2)。

已确认：

- 模型 ID 为 `gemini-decision-2`（2026-12-15 发布）和 `gemini-decision-1`，模型页的版本列表没有别名或带日期的 ID。路由按这两个 ID 精确匹配，不接受 `models/` 前缀，也不从名称推断其他模型。
- 接口处于 Beta，仅在 Gemini Developer API 的 v1beta 提供。模型页标明不支持文本生成、函数调用、结构化输出、thinking、缓存、Batch、Flex 和 Priority，因此该模型没有 Chat 路径。
- 请求只有 `model`、`input`、`questions` 三个字段，没有采样、reasoning、输出上限或工具参数；适配器不发送其他字段。

转换规则如下：

- `State` 字符串直接作为 `input`；对象和数组编码为 JSON 文本。官方建议把结构化数据序列化成字符串，避免其中的键被当作内容块。
- `Instructions` 和描述字段中的字符串保持原文，对象和数组编码为 JSON 文本。
- `Boolean` 转为 `noul`；非 null 的 `TrueDescription`、`FalseDescription` 写入 `criteria.true_description`、`criteria.false_description`，两者都为 null 时省略 `criteria`。
- `Choice` 的 `criteria` 是选项 ID 到描述的对象；null 描述按官方约定发送空字符串。
- `Score` 的 `criteria` 是按 Levels 顺序排列的描述数组，等级索引从 0 开始。
- `questions` 以问题 ID 为键。问题和选项按键排序后序列化，请求体稳定；上游也会按 UTF-8 字节序排列选项键。调用方的请求不会被修改。

答案映射：`noul` 写入 `ProbabilityTrue`（`gemini-decision-1` 上游取值 `[0.01, 0.99]`，`gemini-decision-2` 扩展到完整 `[0, 1]`，超出对应范围的响应会被拒绝）；`choice` 写入 `Selected` 和 `Probabilities`；`score` 是按概率加权的期望等级，写入 `ScoreValue`，`Probabilities` 的键是从 0 开始的等级索引字符串。每个答案的 `confidence` 保存在 `ProviderMetadata["gemini"].answers[问题ID].confidence` 中。`score` 答案中的 `legend` 只是等级描述的回显，可在 `Raw` 中读取。响应不含模型字段，`Result.Model` 使用请求的模型 ID。

以下情况返回 `ErrInvalidResponse`，`Answers` 为 nil，已解析的 `Raw` 和 usage 保留：未知、重复、缺失或类型不符的答案；重复的对象键（包括顶层重复的 `answers`，以及仅大小写不同的字段名）；缺少 confidence 或概率；`noul` 超出该模型的合法范围；概率超出 [0,1]；`choice`、`score` 的概率和不为 1；答案与概率不一致。`usage` 自身重复或含重复键时无法确定用量，不返回结果。

官方示例把每个数值舍入到两到三位小数（其中一例的概率和为 1.01），因此一致性按舍入区间判断：两位小数的值代表 ±0.005 的区间，其余代表 ±0.0005，并截断到 [0,1]。

- 概率和：各区间下界之和不超过 1 且上界之和不小于 1，不再按选项数量放宽固定误差。
- `choice`：所选项的概率在舍入范围内不低于其他选项；`confidence` 与所选项的概率相符。
- `score`：分数落在这些区间允许的期望等级范围内；`gemini-decision-1` 的 `confidence` 与最高等级概率相符，`gemini-decision-2` 使用考虑分布离散度的 spread-aware `confidence`（仅校验位于 `[0, 1]`）。
- `noul`：`confidence` 与 `max(noul, 1 - noul)` 相符。

`confidence` 的含义取自官方示例（示例中分别为 0.97、0.99、0.83），文档没有给出公式；这些一致性检查未经线上验证。

输入被安全过滤拦截有两种文档形式，适配器都按 `ErrInvalidResponse` 处理，不返回答案，也不改用 Chat：

- 指南：HTTP 400，`error.code` 为 `safety`、`prohibited_content`、`blocklist`、`image_safety` 或 `content_blocked`。错误同时可用 `errors.As` 取得 `*evaluate.APIError`；响应体顶层带有效 `usage` 时，返回只含 `Raw` 和 usage 的结果，否则结果为 nil。
- 接口参考：HTTP 200，`prompt_feedback.block_reason` 非空且 `answers` 为空。响应带 usage 时予以保留。

其他非 2xx 响应是 provider 为 `gemini` 的 `*evaluate.APIError`。响应体读取失败时仍保留状态码和 `Retry-After`，`Body` 为空。

官方限制只在官方主机 `generativelanguage.googleapis.com` 上本地检查，自定义 base 不受约束：模型必须是 `gemini-decision-2` 或 `gemini-decision-1`；`State` 编码后不能为空；1 到 1,000 个问题；问题 ID 为 1 到 64 个 `[A-Za-z0-9_-]` 字符；Choice 有 2 到 255 个选项，选项 ID 为 1 到 128 个字符（不超过 512 个 UTF-8 字节），不含首尾空格、控制字符和非 ASCII 空格；Score 有 2 到 255 个非空等级。262,144 token 的上下文窗口、JSON 嵌套深度和媒体限制无法在本地判断，由上游校验。

现有缺口与文档未决事项：

- 只支持文本状态。上游的 `input` 还接受图片、音频、视频和 PDF 内容块（内联 base64 或 URI），但 `Request.State` 是 `any`，内容块形状的数组无法与普通结构化数据区分，而且 URI 块会让上游抓取外部地址。支持多模态需要新增公共类型，本次不做；形如内容块的状态仍按 JSON 文本发送。问题指令上游本来就只接受文本。
- 不支持 Vertex AI；官方文档只列出 Developer API。
- 两份官方文档对安全拦截的描述不一致（HTTP 400 与 HTTP 200 加 `prompt_feedback`），实际以哪种形式返回未经线上验证。
- 文档没有说明拦截响应是否带 usage，也没有给出一般错误（鉴权、限流、超限）的 JSON 结构；适配器只保留状态码、`Retry-After` 和响应体。
- usage 结构与 Interactions API 共用，包含 `total_cached_tokens` 等字段；该模型不支持缓存，适配器只读取 `total_input_tokens`、`total_output_tokens`、`total_tokens`，按模态的明细保留在 `Raw` 中。
- 本地测试只验证请求和响应映射，没有调用线上接口，不能证明上游接受这些请求。

## 用自部署 Qwen 模拟

同一份 `evaluate.Request` 可以交给 Chat 模拟。以下 `qwenAPIBase`、`qwenAPIKey`、`qwenModel` 和 `request` 均由调用方提供；需要导入 `chat` 包。

```go
effort := chat.ReasoningEffortLow
maxTokens := 2048

client := uniai.New(uniai.Config{
    OpenAIAPIBase: qwenAPIBase, // 例如 https://llm.example.com/v1
    OpenAIAPIKey: qwenAPIKey,
    EvaluateProvider: "openai",
    EvaluateModel: qwenModel,
    EvaluateEmulationMode: evaluate.EmulationForce,
    EvaluateEmulationOptions: &evaluate.EmulationOptions{
        ReasoningEffort: &effort,
        MaxTokens: &maxTokens,
    },
})

result, err := client.Evaluate(ctx, request)
if err != nil {
    return err
}
decision := *result.Answers["refund"].BooleanValue
```

这里使用已有 OpenAI 兼容 Chat 适配器，API key 仍须非空。无鉴权的自部署服务可使用服务允许的占位值。Chat 模拟使用所选 provider 的凭证、base 和 `ChatHeaders`；`EvaluateHTTPClient` 只影响原生 Evaluate。

模拟会把问题定义和派生的 JSON schema 放入 system 消息，把完整 State JSON 放入 user 消息。首版通过提示词要求结构化输出，并严格校验返回值；没有为各 provider 接入原生 JSON Schema constrained decoding，也不保证与 Jev 相同的判断质量。

### reasoning effort 与 token 上限

- `ReasoningEffort` 和 `MaxTokens` 通过既有 Chat 字段映射。请求中的非 nil 字段覆盖配置中的对应默认值；显式 `ReasoningEffortNone` 也会覆盖默认值。
- 自部署服务必须支持收到的参数。传入 `low`、`medium`、`high` 不保证服务实际区分这些档位；具体行为取决于模型、服务和 chat template。
- Schema 限定最终答案结构，不能推出 tokenizer 无关的精确 token 数，也不能推导 reasoning 的开销。`MaxTokens` 是否包含 reasoning 由后端决定；示例的 2048 只是配置值。
- 首版没有独立的 `thinking_token_budget` 或 `chat_template_kwargs` 透传字段。
- 已知会忽略参数的路径会提前返回 `ErrUnsupported`：`openai_codex` 的显式 MaxTokens，以及 `azure`、`cloudflare` 的显式 ReasoningEffort。其他模型限制沿用对应 Chat 适配器的检查和上游错误。

达到上限而被截断的响应会报错，不返回残缺答案，不追加纠正请求。

## 路由与默认值

| 参数 | 解析顺序 |
| --- | --- |
| Provider | `Request.Provider` → `Config.EvaluateProvider` → `typesafe` |
| Model | `Request.Model` → `Config.EvaluateModel`；仍为空则报错 |
| EmulationMode | 请求 → Evaluate 配置 → `off` |
| EmulationOptions | 模拟路径上按非 nil 字段合并请求与 Evaluate 配置 |

Evaluate 不继承 `Config.Provider` 或 Chat 模型默认值。

| 模式 | 行为 |
| --- | --- |
| `off` | 只调用原生 Evaluate；支持 `typesafe`、`openai`，以及模型为 `gemini-decision-2` 或 `gemini-decision-1` 的 `gemini` |
| `fallback` | 发送前判断：有原生路径则用原生，否则使用同一 provider/model 的 Chat 路径 |
| `force` | 只使用选定 provider/model 的 Chat 路径 |

`fallback` 不接受第二套备用 provider/model，也不会在原生 HTTP、超时或解析失败后再尝试 Chat。`typesafe` 没有 Chat 路径，因此不能使用 `force`。模拟每次调用一次 `chatOnce`；底层 Chat SDK 自带的重试行为仍然适用。

`openai` 现在具有原生路径，因此 `off` 和 `fallback` 都调用 Decisions；自部署 OpenAI 兼容 Chat 服务或不支持 Decisions 的模型应显式使用 `force`。`openai_resp` 仍只有 Chat 模拟路径。

`gemini` 按模型分流。模型是 `gemini-decision-2` 或 `gemini-decision-1` 时，`off` 和 `fallback` 都调用 Decisions，失败后不转入 Chat；`force` 返回 `ErrUnsupported`，因为该模型不提供文本生成，不会被发往 `generateContent`。其他 Gemini 模型行为不变：`fallback` 和 `force` 使用 Chat 模拟，`off` 返回 `ErrUnsupported`。

原生路径忽略配置中的模拟参数，但拒绝请求中显式提供的 `EmulationOptions` 和仅用于 Chat 计价的 `InferenceProvider`。

## 问题与答案

| Kind | 问题字段 | 原生 Jev / Decisions 答案 | Chat 模拟答案 |
| --- | --- | --- | --- |
| `Boolean` | Instructions；可选 TrueDescription / FalseDescription | ProbabilityTrue | BooleanValue |
| `Choice` | Instructions、非空 Options | Selected、Probabilities | Selected |
| `Score` | Instructions、至少两个有序 Levels | ScoreValue、小数评分、Probabilities | ScoreValue、整数等级索引 |

Score 使用从 0 开始的等级尺度。模拟要求整数形式的 JSON 数字，不接受小数或指数表示。公共 `ScoreValue` 为 `*float64`，可同时表达原生小数评分与模拟整数评分。原生概率不会自动按 0.5 转成 bool；业务阈值由调用方决定。

State、Instructions 和各描述支持字符串、对象、数组，嵌套值支持 JSON 原始类型。State 不允许 null，但可为空字符串、对象或数组。Instructions 必须存在，字符串不能只有空白。Choice 描述允许 null，Score 等级描述不允许 null。不同 Kind 的字段不能混用。TypeSafe 限制 Choice 最多 255 项、Score 最多 10 级；Gemini Decisions 的上限见上文。这些上限不应用于 Chat 模拟。[上游问题类型](https://docs.typesafe.ai/primitives)

答案必须覆盖全部问题。模拟仅接受完整 JSON 对象或单一 JSON 代码块；额外字段、重复字段、缺失字段、null、非法选项、越界等级、夹带正文、意外工具调用和未正常结束的生成都会返回错误。

`BooleanValue`、`ProbabilityTrue`、`ScoreValue` 和 token 计数用指针区分缺失与 false/0。模拟不编造概率分布或 confidence。TypeSafe 的 confidence 和 legend 保存在 `ProviderMetadata["typesafe"]` 中；Gemini 的 confidence 保存在 `ProviderMetadata["gemini"]` 中。

`Result.Model` 保留底层适配器返回的模型标识，可能仍是别名。`Raw` 保存原生响应或模拟的答案 JSON；模拟解析失败时保留原始文本，可能不是合法 JSON。默认 JSON 序列化时排除。请求中的 map、slice 和指针值在调用期间不能被并发修改。

## 用量与费用

原生 usage 保留缺失计数；仅在 input 和 output 都存在时补算缺失的 total。原生费用使用 `PricingCatalog.Evaluate`，按 provider 和响应模型名严格匹配，不使用 Chat 价格，也不跨 provider 或按任意 `/` 后缀猜测价格。

内置 Jev 价格与显式别名见 [`pricing.example.yaml`](../pricing.example.yaml)。未知模型或缺少 input/output 时，Cost 为 nil；完整的零用量和零价输出有效。

Decisions 的 `gpt-6-luna` 标准输入价格为每百万 token $0.10，输出价格为 0，独立于同名 Chat 模型计价。内置估算不包含地区处理和长上下文倍率；需要这些价格时可配置 `PricingCatalog.Evaluate`。完整上游 token 明细保存在 `Raw` 中。[价格说明](https://developers.openai.com/api/docs/guides/decisions#pricing-and-availability)

Gemini Decisions 的 `gemini-decision-2` 和 `gemini-decision-1` 付费层输入价格均为每百万 token $0.10，文本、图片、视频、音频和 PDF 同价；接口不产生输出 token，输出价格为 0。共享输入每次请求计一次，每个问题另计自己的指令和 criteria。这两个模型没有缓存、Batch、Flex 或 Priority 价格。内置估算不区分免费层，免费层调用的估算值会高于实际账单；需要时可用空的或自定义的 `PricingCatalog.Evaluate` 覆盖。价格于 2026-12-21 核对。[价格页](https://aistudio.google.com/docs/pricing#gemini-decision-2)

模拟沿用实际 Chat 请求的费用、缓存计费和 `InferenceProvider` 提示。完整 Chat usage 和 warnings 保存在 `ProviderMetadata[provider]` 中。当前 Chat usage 使用 int，因此模拟结果无法恢复上游计数“缺失”与“明确为零”的区别。传入空 `PricingCatalog` 可禁用估算。[费用配置](pricing.md)

即使 `err != nil`，也应检查 `result`：响应解析失败、答案校验失败或生成被截断时，结果会保留已收到的 usage、模型名和可计算的费用，`Answers` 为 nil。请求校验失败或底层未返回结果时，result 仍可能为 nil；未收到用量不代表没有消耗。

```go
result, err := client.Evaluate(ctx, request)
if result != nil && result.Usage != nil {
    recordUsage(result.Usage) // 调用方的用量记录函数
}
if err != nil {
    return err
}
// 只有成功时才使用 result.Answers。
```

`evalbench` 的 JSON 报告也保留失败调用返回的 result 和 usage；该次调用仍计为失败，不参与答案评分。

## 错误与接入边界

用 `errors.Is` 检查 `evaluate.ErrInvalidRequest`、`evaluate.ErrUnsupported`、`evaluate.ErrInvalidResponse`。原生非 2xx 响应使用 `*evaluate.APIError`，可通过 `errors.As` 取得 StatusCode、RetryAfter 和 Body。Error 文本不包含响应 Body。网络错误保留原始 cause，支持检查 context 取消或超时。

原生适配器不自动重试，复用已有响应体大小限制并关闭 body。Chat 模拟不执行工具、不启用流式回调、不请求模型修复输出。

首版没有通用 `systemone` 兼容入口。Laya、Kev、Nimble 等原生服务仍需要适配和语义验证；可通过普通 Chat 接口运行的模型可使用上述模拟路径。详见[设计方案](feat/feat_20260921_evaluate_api.md)。
