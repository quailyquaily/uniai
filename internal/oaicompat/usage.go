package oaicompat

import "github.com/quailyquaily/uniai/chat"

// ChatCompletionCachedInputTokens extracts cache-hit prompt tokens from an
// OpenAI-compatible Chat Completions usage payload.
//
// Standard OpenAI responses use prompt_tokens_details.cached_tokens. Some
// compatible backends instead return a top-level cached_tokens field under
// usage, so this falls back to that shape only when the standard field is not
// present.
func ChatCompletionCachedInputTokens(usage CompletionUsage) int {
	if usage.PromptTokensDetails.CachedTokens != nil {
		return int(*usage.PromptTokensDetails.CachedTokens)
	}
	if usage.CachedTokens != nil {
		return int(*usage.CachedTokens)
	}
	return 0
}

// ChatCompletionCacheWriteTokens extracts prompt tokens written to cache from
// an OpenAI Chat Completions usage payload.
func ChatCompletionCacheWriteTokens(usage CompletionUsage) int {
	return int(usage.PromptTokensDetails.CacheWriteTokens)
}

// ChatCompletionUsageToChatUsage maps a Chat Completions usage payload into chat.Usage.
func ChatCompletionUsageToChatUsage(usage CompletionUsage) chat.Usage {
	return chat.Usage{
		InputTokens:  int(usage.PromptTokens),
		OutputTokens: int(usage.CompletionTokens),
		TotalTokens:  int(usage.TotalTokens),
		Cache: chat.UsageCache{
			CachedInputTokens:        ChatCompletionCachedInputTokens(usage),
			CacheCreationInputTokens: ChatCompletionCacheWriteTokens(usage),
		},
	}
}
