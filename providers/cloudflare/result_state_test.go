package cloudflare

import "testing"

func TestToChatResultIgnoresReasoningItemsInAnswerText(t *testing.T) {
	payload := `{"status":"completed","output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"The user says hi."}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello"}]},{"type":"message","content":[{"type":"output_text","text":" there!"}]}]}`
	out := toChatResult([]byte(payload), "m")
	if out.Text != "Hello there!" {
		t.Fatalf("text = %q", out.Text)
	}
}

func TestToChatResultToolCallsSetFinishReasonAndIDs(t *testing.T) {
	out := toChatResult([]byte(`{"status":"completed","output":[{"type":"function_call","name":"f","arguments":"{}","call_id":"c1"}]}`), "m")
	if out.FinishReason != "tool_calls" || out.ToolCalls[0].ID != "c1" {
		t.Fatalf("responses shape: finish=%q calls=%#v", out.FinishReason, out.ToolCalls)
	}
	out = toChatResult([]byte(`{"response":null,"tool_calls":[{"name":"f","arguments":{"a":1}},{"name":"g","arguments":{}}]}`), "m")
	if out.FinishReason != "tool_calls" || out.ToolCalls[0].ID != "call_1" || out.ToolCalls[1].ID != "call_2" {
		t.Fatalf("flat shape: finish=%q calls=%#v", out.FinishReason, out.ToolCalls)
	}
}
