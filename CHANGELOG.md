# Changelog

## v0.2.0

### Breaking change

Removed `github.com/quailyquaily/uniai/chat/openai`, including `Client`,
`New`, `Client.CreateChatCompletion`, `ToChatOptions`, `ToOpenAIResponse`
and `AssistantMessageParam`. Code importing this package will no longer compile.

Use `(*uniai.Client).Chat` with native options and results. Follow the
[migration guide](README.md#migrating-from-chatopenai) before upgrading,
or stay on v0.1.97, the last release with the adapter.

OpenAI Chat Completions, Responses, Azure OpenAI and compatible endpoints
remain available. Existing native callers need no changes for this removal.

### Dependencies

Removed the OpenAI Go SDK and the indirect tidwall dependencies
`gjson`, `match`, `pretty` and `sjson`. Applications using the SDK directly
should keep their own requirement.
