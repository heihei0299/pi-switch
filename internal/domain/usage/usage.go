package usage

import (
	"bytes"
	"encoding/json"
	"math"
)

type UsageSummary struct {
	PromptTokens          uint64 `json:"prompt_tokens"`
	CompletionTokens      uint64 `json:"completion_tokens"`
	CachedTokens          uint64 `json:"cached_tokens"`
	CacheWriteTokens      uint64 `json:"-"`
	ReasoningTokens       uint64 `json:"reasoning_tokens"`
	PromptTokensKnown     bool   `json:"-"`
	CompletionTokensKnown bool   `json:"-"`
	CachedTokensKnown     bool   `json:"-"`
	CacheWriteTokensKnown bool   `json:"-"`
	ReasoningTokensKnown  bool   `json:"-"`
}

func ExtractUsage(v map[string]interface{}) *UsageSummary {
	raw, ok := v["usage"].(map[string]interface{})
	if !ok {
		return nil
	}
	prompt, promptKnown := firstToken(raw, "input_tokens", "prompt_tokens")
	completion, completionKnown := firstToken(raw, "output_tokens", "completion_tokens")
	cacheWrite, cacheWriteKnown := firstToken(raw, "cache_creation_input_tokens")
	// Anthropic input_tokens excludes cache writes and reads. Responses input
	// already includes its cached subset. A Messages response or either cache
	// field identifies the Anthropic decomposition; missing parts stay unknown.
	_, hasRead := raw["cache_read_input_tokens"]
	_, hasWrite := raw["cache_creation_input_tokens"]
	if v["type"] == "message" || hasRead || hasWrite {
		prompt, promptKnown = firstToken(raw, "input_tokens")
		for _, key := range []string{"cache_creation_input_tokens", "cache_read_input_tokens"} {
			count, known := firstToken(raw, key)
			if !known || count > math.MaxInt64-prompt {
				promptKnown = false
				continue
			}
			prompt += count
		}
	}
	cached, cachedKnown := firstToken(raw, "cache_read_input_tokens")
	if !cachedKnown {
		for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
			if details, ok := raw[key].(map[string]interface{}); ok {
				cached, cachedKnown = firstToken(details, "cached_tokens")
				if cachedKnown {
					break
				}
			}
		}
	}
	if !cachedKnown {
		cached, cachedKnown = firstToken(raw, "cached_tokens", "prompt_cache_hit_tokens")
	}
	var reasoning uint64
	reasoningKnown := false
	for _, key := range []string{"completion_tokens_details", "output_tokens_details"} {
		if details, ok := raw[key].(map[string]interface{}); ok {
			reasoning, reasoningKnown = firstToken(details, "reasoning_tokens")
			if reasoningKnown {
				break
			}
		}
	}
	return &UsageSummary{
		PromptTokens: prompt, CompletionTokens: completion, CachedTokens: cached, CacheWriteTokens: cacheWrite, ReasoningTokens: reasoning,
		PromptTokensKnown: promptKnown, CompletionTokensKnown: completionKnown,
		CachedTokensKnown: cachedKnown, CacheWriteTokensKnown: cacheWriteKnown, ReasoningTokensKnown: reasoningKnown,
	}
}

// ExtractUsageJSON reads only the top-level type and usage members of an
// already-encoded JSON object. Non-streaming pass-through responses can be
// several MiB, so extracting usage must not materialize the whole body.
func ExtractUsageJSON(data []byte) *UsageSummary {
	typ, usageValue, ok := scanUsageEnvelope(data)
	if !ok {
		return extractUsageFallback(data)
	}
	if len(usageValue) == 0 || usageValue[0] != '{' {
		return nil
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(usageValue, &raw); err != nil {
		// encoding/json keeps partially decoded values on numeric overflow.
		// Preserve that legacy behavior on this rare path.
		return extractUsageFallback(data)
	}
	value := map[string]interface{}{"usage": raw}
	if len(typ) != 0 {
		var typeName string
		if json.Unmarshal(typ, &typeName) == nil && typeName == "message" {
			value["type"] = typeName
		}
	}
	return ExtractUsage(value)
}

func extractUsageFallback(data []byte) *UsageSummary {
	var value map[string]interface{}
	_ = json.Unmarshal(data, &value)
	return ExtractUsage(value)
}

func firstToken(source map[string]interface{}, keys ...string) (uint64, bool) {
	for _, key := range keys {
		switch n := source[key].(type) {
		case float64:
			if n >= 0 && n < float64(uint64(1)<<63) && math.Trunc(n) == n {
				return uint64(n), true
			}
		case int:
			if n >= 0 {
				return uint64(n), true
			}
		case int64:
			if n >= 0 {
				return uint64(n), true
			}
		case uint64:
			if n <= math.MaxInt64 {
				return n, true
			}
		case json.Number:
			if n, err := n.Int64(); err == nil && n >= 0 {
				return uint64(n), true
			}
		}
	}
	return 0, false
}

// NullableTokens keeps missing usage distinct from an explicitly reported zero
// at storage and JSON boundaries. A nil summary contains no token facts.
func (s *UsageSummary) NullableTokens() (prompt, completion, cached, reasoning *int64) {
	if s == nil {
		return
	}
	knownValue := func(value uint64, known bool) *int64 {
		if !known {
			return nil
		}
		n := int64(value)
		return &n
	}
	return knownValue(s.PromptTokens, s.PromptTokensKnown), knownValue(s.CompletionTokens, s.CompletionTokensKnown),
		knownValue(s.CachedTokens, s.CachedTokensKnown), knownValue(s.ReasoningTokens, s.ReasoningTokensKnown)
}

// shortcut: frames over 1 MiB are rejected; raise this only if a provider requires larger SSE events.
const maxSSEFrameBytes = 1 << 20

type SseUsageParser struct {
	buffer         []byte
	summary        *UsageSummary
	anthropicUsage map[string]interface{}
	overflow       bool
}

func NewSseUsageParser() *SseUsageParser { return &SseUsageParser{} }

// Push parses complete SSE frames while bounding the incomplete-frame buffer.
func (p *SseUsageParser) Push(chunk []byte) bool {
	if p.overflow {
		return false
	}
	for len(chunk) > 0 {
		if len(p.buffer) == 0 {
			if frameEnd, next, ok := findSSEFrameEnd(chunk); ok {
				if next > maxSSEFrameBytes {
					return p.overflowed()
				}
				p.handleFrame(chunk[:frameEnd])
				chunk = chunk[next:]
				continue
			}
			if len(chunk) > maxSSEFrameBytes {
				return p.overflowed()
			}
			p.buffer = append(p.buffer[:0], chunk...)
			return true
		}
		if len(p.buffer) >= maxSSEFrameBytes {
			return p.overflowed()
		}
		room := maxSSEFrameBytes - len(p.buffer)
		n := min(len(chunk), room)
		p.buffer = append(p.buffer, chunk[:n]...)
		chunk = chunk[n:]
		buffered := p.buffer
		consumed := 0
		for {
			frameEnd, next, ok := findSSEFrameEnd(buffered[consumed:])
			if !ok {
				break
			}
			p.handleFrame(buffered[consumed : consumed+frameEnd])
			consumed += next
		}
		if consumed > 0 {
			p.buffer = p.buffer[:copy(p.buffer, buffered[consumed:])]
		}
	}
	return true
}

func (p *SseUsageParser) overflowed() bool {
	p.overflow = true
	p.buffer = nil
	return false
}

// findSSEFrameEnd returns the frame end and the position after the earliest
// SSE separator. The parser checks both accepted separators, so a frame that
// ends \n\n before a later \r\n\r\n must not wait for the second one.
func findSSEFrameEnd(data []byte) (frameEnd, next int, ok bool) {
	pos := 0
	for pos < len(data) {
		index := bytes.IndexByte(data[pos:], '\n')
		if index < 0 {
			return 0, 0, false
		}
		end := pos + index
		if end+1 < len(data) && data[end+1] == '\n' {
			return end, end + 2, true
		}
		if end+2 < len(data) && end > 0 && data[end-1] == '\r' && data[end+1] == '\r' && data[end+2] == '\n' {
			return end - 1, end + 3, true
		}
		pos = end + 1
	}
	return 0, 0, false
}

func (p *SseUsageParser) handleFrame(frame []byte) {
	for len(frame) > 0 {
		line := frame
		if end := bytes.IndexByte(frame, '\n'); end >= 0 {
			line = frame[:end]
			frame = frame[end+1:]
		} else {
			frame = nil
		}
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		p.HandleData(bytes.TrimSpace(line[len("data:"):]))
	}
}

func isDoneData(data []byte) bool {
	return len(data) == 6 && data[0] == '[' && data[1] == 'D' && data[2] == 'O' && data[3] == 'N' && data[4] == 'E' && data[5] == ']'
}

// HandleData processes one already-trimmed SSE data field. Callers that
// extract frames themselves use it to parse usage without scanning the same
// stream a second time; framing validation remains their responsibility.
func (p *SseUsageParser) HandleData(data []byte) {
	if p.overflow || len(data) == 0 || isDoneData(data) {
		return
	}
	// Usage only comes from a JSON member named "usage". A frame with no
	// backslash cannot spell that member any other way, so skip decoding
	// the common delta/keepalive events that carry no usage at all.
	if !bytes.Contains(data, []byte("usage")) && bytes.IndexByte(data, '\\') < 0 {
		return
	}
	var v map[string]interface{}
	if err := json.Unmarshal(data, &v); err != nil {
		return
	}
	if typ, ok := v["type"].(string); ok {
		switch typ {
		case "message_start":
			if msg, ok := v["message"].(map[string]interface{}); ok {
				if raw, ok := msg["usage"].(map[string]interface{}); ok {
					p.captureAnthropicUsage(raw)
				}
			}
		case "message_delta":
			if raw, ok := v["usage"].(map[string]interface{}); ok {
				p.captureAnthropicUsage(raw)
			}
		default:
			usageSource := v
			if _, ok := v["usage"]; !ok {
				if resp, ok := v["response"].(map[string]interface{}); ok {
					if _, ok := resp["usage"]; ok {
						usageSource = resp
					} else {
						return
					}
				} else {
					return
				}
			}
			if s := ExtractUsage(usageSource); s != nil {
				p.summary = s
			}
		}
		return
	}
	if s := ExtractUsage(v); s != nil {
		p.summary = s
	}
}

func (p *SseUsageParser) captureAnthropicUsage(raw map[string]interface{}) {
	if p.anthropicUsage == nil {
		p.anthropicUsage = map[string]interface{}{}
	}
	for _, key := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if value, present := raw[key]; present {
			p.anthropicUsage[key] = value
		}
	}
}

func (p *SseUsageParser) Finish() *UsageSummary {
	if p.summary != nil {
		return p.summary
	}
	if len(p.anthropicUsage) == 0 {
		return nil
	}
	return ExtractUsage(map[string]interface{}{"type": "message", "usage": p.anthropicUsage})
}
