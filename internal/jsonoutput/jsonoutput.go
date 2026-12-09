package jsonoutput

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

func StripNonJSONLines(input string) string {
	lines := strings.Split(input, "\n")
	out := make([]string, 0, len(lines))
	depth := 0
	inString := false
	escape := false
	for _, line := range lines {
		if depth == 0 {
			trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
			if !startsWithJSONBrace(trimmed) && !hasJSONBraceWithin(trimmed, 20) {
				// A dropped line is prose. Its quotes and braces say nothing
				// about the JSON that follows, so it must not move the scanner.
				continue
			}
		}
		out = append(out, line)
		depth, inString, escape = updateJSONDepth(line, depth, inString, escape)
		if depth == 0 {
			// The value is closed; an unbalanced quote on the line was prose.
			inString, escape = false, false
		}
	}
	return strings.Join(out, "\n")
}

func CollectCandidates(text string) ([]string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, fmt.Errorf("empty tool decision")
	}
	candidates := []string{trimmed}
	if strings.Contains(trimmed, "```") {
		parts := strings.Split(trimmed, "```")
		for i := 1; i < len(parts); i += 2 {
			block := strings.TrimSpace(parts[i])
			block = stripCodeFenceLanguage(block)
			if block != "" {
				candidates = append(candidates, block)
			}
		}
	}
	candidates = append(candidates, FindSnippets(trimmed)...)
	if unquoted := UnquoteJSONStringPayload(trimmed); unquoted != "" {
		candidates = append(candidates, unquoted)
		candidates = append(candidates, FindSnippets(unquoted)...)
	}
	return candidates, nil
}

func FindSnippets(text string) []string {
	data := []byte(text)
	var snippets []string
	// Every failed scan restarts one byte later, so nested openers that never
	// form valid JSON would cost quadratic time. Openers already seen to stay
	// unclosed are skipped, and the remaining work is capped.
	budget := 32*len(data) + 64*1024
	var dead map[int]struct{}
	for i := 0; i < len(data) && budget > 0; i++ {
		if data[i] != '{' && data[i] != '[' {
			continue
		}
		if _, skip := dead[i]; skip {
			continue
		}
		snippet, scanned, unclosed := scanJSONSubstring(data, i)
		budget -= scanned
		if snippet != "" {
			snippets = append(snippets, snippet)
			i += len(snippet) - 1
			continue
		}
		if len(unclosed) > 0 {
			if dead == nil {
				dead = make(map[int]struct{}, len(unclosed))
			}
			for _, position := range unclosed {
				dead[position] = struct{}{}
			}
		}
	}
	return snippets
}

func NormalizeSingleJSONContent(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if isJSONObjectOrArray(trimmed) && json.Valid([]byte(trimmed)) {
		return trimmed, true
	}

	body, ok := singleCodeFenceBody(trimmed)
	if !ok {
		return "", false
	}
	body = strings.TrimSpace(body)
	if !isJSONObjectOrArray(body) {
		return "", false
	}
	if !json.Valid([]byte(body)) {
		return "", false
	}
	return body, true
}

// AttemptRepair fixes the usual damage in model-written JSON: trailing commas,
// an unterminated string, and missing closers after truncation. It tracks
// strings, so text inside string values is never rewritten, and it closes open
// containers innermost first.
func AttemptRepair(input string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return ""
	}
	if !strings.ContainsAny(trimmed, "{[") {
		return ""
	}

	out := make([]byte, 0, len(trimmed)+8)
	var stack []byte
	inString := false
	escaped := false
	dropTrailingComma := func() {
		end := len(out)
		for end > 0 && (out[end-1] == ' ' || out[end-1] == '\t' || out[end-1] == '\n' || out[end-1] == '\r') {
			end--
		}
		if end > 0 && out[end-1] == ',' {
			out = out[:end-1]
		}
	}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inString {
			out = append(out, ch)
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{', '[':
			stack = append(stack, ch)
		case '}', ']':
			dropTrailingComma()
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
		out = append(out, ch)
	}
	if inString {
		if escaped {
			// Drop a dangling backslash so the added quote ends the string.
			out = out[:len(out)-1]
		}
		out = append(out, '"')
	}
	if len(stack) > 0 {
		dropTrailingComma()
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			out = append(out, '}')
		} else {
			out = append(out, ']')
		}
	}
	return string(out)
}

func UnquoteJSONStringPayload(input string) string {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "\"") {
		return ""
	}
	var value string
	if err := json.Unmarshal([]byte(trimmed), &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func stripCodeFenceLanguage(block string) string {
	lineEnd := strings.IndexByte(block, '\n')
	if lineEnd == -1 {
		return strings.TrimSpace(block)
	}
	info := strings.TrimSpace(block[:lineEnd])
	if info == "" || strings.EqualFold(info, "json") {
		return strings.TrimSpace(block[lineEnd+1:])
	}
	return strings.TrimSpace(block)
}

func singleCodeFenceBody(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "```") {
		return "", false
	}
	lineEnd := strings.IndexByte(trimmed, '\n')
	if lineEnd == -1 {
		return "", false
	}
	info := strings.TrimSpace(trimmed[3:lineEnd])
	if info != "" && !strings.EqualFold(info, "json") {
		return "", false
	}
	bodyWithClose := strings.TrimRightFunc(trimmed[lineEnd+1:], unicode.IsSpace)
	if !strings.HasSuffix(bodyWithClose, "```") {
		return "", false
	}
	body := strings.TrimSpace(strings.TrimSuffix(bodyWithClose, "```"))
	return body, body != ""
}

func isJSONObjectOrArray(text string) bool {
	return strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
}

func startsWithJSONBrace(line string) bool {
	return strings.HasPrefix(line, "{") || strings.HasPrefix(line, "[")
}

func hasJSONBraceWithin(line string, limit int) bool {
	if line == "" || limit <= 0 {
		return false
	}
	if len(line) > limit {
		line = line[:limit]
	}
	return strings.ContainsAny(line, "{[")
}

func updateJSONDepth(line string, depth int, inString bool, escape bool) (int, bool, bool) {
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if ch == '\\' {
				escape = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return depth, inString, escape
}

// scanJSONSubstring looks for a JSON value starting at data[start]. It also
// reports how many bytes it read and, when the input ended first, the positions
// of the openers that were still open: none of them can start a value either.
func scanJSONSubstring(data []byte, start int) (snippet string, scanned int, unclosed []int) {
	var stack []int
	inString := false
	escape := false
	for i := start; i < len(data); i++ {
		ch := data[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if ch == '\\' {
				escape = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		switch ch {
		case '"':
			inString = true
		case '{', '[':
			stack = append(stack, i)
		case '}', ']':
			if len(stack) == 0 {
				return "", i - start + 1, nil
			}
			open := data[stack[len(stack)-1]]
			if (open == '{' && ch != '}') || (open == '[' && ch != ']') {
				return "", i - start + 1, nil
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				candidate := data[start : i+1]
				// Validation reads the span again.
				scanned = 2 * len(candidate)
				if json.Valid(candidate) {
					return string(candidate), scanned, nil
				}
				return "", scanned, nil
			}
		}
	}
	if inString {
		// The scan may have misread a quote; do not rule the openers out.
		return "", len(data) - start, nil
	}
	return "", len(data) - start, stack
}
