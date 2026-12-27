package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"
)

// ResponsesSseToChat converts an upstream Responses SSE stream into
// OpenAI Chat Completions chunks. It mirrors ChatSseToResponses in the
// opposite direction: text deltas become delta.content chunks, function
// call arguments become tool_calls chunks, and the terminal
// response.completed event becomes the finish_reason chunk carrying usage.
type ResponsesSseToChat struct {
	Model     string
	ChatID    string
	CreatedAt uint64
	// Usage holds the raw Responses-format usage map from response.completed,
	// for the same usage.ExtractUsage fallback the server applies elsewhere.
	Usage interface{}

	started bool
	calls   map[string]*responsesToolCall
	order   []string
	failed  string
	done    bool

	typedScratch responsesTypedEvent
	chunkScratch responsesChatChunkJSON
	usageScratch responsesChatUsageJSON
}

type responsesToolCall struct {
	index      int
	itemID     string
	callID     string
	name       string
	headerSent bool
}

func NewResponsesSseToChat(model string) *ResponsesSseToChat {
	now := time.Now()
	return &ResponsesSseToChat{
		Model:     model,
		ChatID:    fmt.Sprintf("chatcmpl-%d", now.UnixNano()),
		CreatedAt: uint64(now.Unix()),
		calls:     map[string]*responsesToolCall{},
	}
}

func (c *ResponsesSseToChat) chunk(delta map[string]interface{}, finish *string) map[string]interface{} {
	choice := map[string]interface{}{"index": 0, "delta": delta, "finish_reason": nil}
	if finish != nil {
		choice["finish_reason"] = *finish
		choice["delta"] = map[string]interface{}{}
	}
	return map[string]interface{}{
		"id":      c.ChatID,
		"object":  "chat.completion.chunk",
		"created": c.CreatedAt,
		"model":   c.Model,
		"choices": []interface{}{choice},
	}
}

func (c *ResponsesSseToChat) roleChunk() map[string]interface{} {
	c.started = true
	return c.chunk(map[string]interface{}{"role": "assistant"}, nil)
}

func (c *ResponsesSseToChat) ensureStarted() map[string]interface{} {
	if !c.started {
		return c.roleChunk()
	}
	return nil
}

// PushEvent consumes one decoded Responses SSE data payload and returns zero
// or more Chat chunks. Unknown event types are ignored.
func (c *ResponsesSseToChat) PushEvent(data map[string]interface{}) ([]map[string]interface{}, error) {
	if c.done {
		return nil, nil
	}
	typ, _ := data["type"].(string)
	var out []map[string]interface{}
	emit := func(ch map[string]interface{}) {
		if ch != nil {
			out = append(out, ch)
		}
	}
	switch typ {
	case "response.created":
		emit(c.roleChunk())
	case "response.output_text.delta":
		emit(c.ensureStarted())
		if delta, ok := data["delta"].(string); ok && delta != "" {
			emit(c.chunk(map[string]interface{}{"content": delta}, nil))
		}
	case "response.output_item.added":
		item, _ := data["item"].(map[string]interface{})
		if item == nil {
			break
		}
		if item["type"] != "function_call" {
			emit(c.ensureStarted())
			break
		}
		itemID, _ := item["id"].(string)
		if itemID == "" {
			if id, ok := item["call_id"].(string); ok {
				itemID = id
			}
		}
		if itemID == "" {
			break
		}
		if old, dup := c.calls[itemID]; dup {
			// A late added after synthesized state only fills blanks.
			if old.name == "" {
				old.name, _ = item["name"].(string)
			}
			if old.callID == "" {
				old.callID, _ = item["call_id"].(string)
			}
			break
		}
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		st := &responsesToolCall{
			index:  len(c.order),
			itemID: itemID,
			callID: callID,
			name:   name,
		}
		c.calls[itemID] = st
		c.order = append(c.order, itemID)
		emit(c.ensureStarted())
		emit(c.toolHeaderChunk(st, ""))
		st.headerSent = true
	case "response.function_call_arguments.delta":
		itemID, _ := data["item_id"].(string)
		st := c.calls[itemID]
		if st == nil {
			// Upstream skipped output_item.added: synthesize state so the
			// payload survives. The header is suppressed until a name (or a
			// late added) arrives; deltas stream headerless.
			st = &responsesToolCall{index: len(c.order), itemID: itemID}
			c.calls[itemID] = st
			c.order = append(c.order, itemID)
			st.headerSent = true
		}
		delta, _ := data["delta"].(string)
		emit(c.ensureStarted())
		if !st.headerSent {
			emit(c.toolHeaderChunk(st, ""))
			st.headerSent = true
		}
		if delta != "" {
			emit(c.toolDeltaChunk(st, delta))
		}
	case "response.completed", "response.incomplete":
		resp, _ := data["response"].(map[string]interface{})
		if resp != nil {
			if u, ok := resp["usage"]; ok {
				c.Usage = u
			}
		}
		c.done = true
		reason, ok := c.finishReasonForResponse(resp, typ == "response.incomplete")
		if !ok {
			out = append(out, map[string]interface{}{
				"error": map[string]interface{}{"message": "unsupported Responses terminal state", "type": "upstream_error"},
			})
			break
		}
		out = append(out, c.finishChunk(reason))
	case "response.failed":
		if resp, ok := data["response"].(map[string]interface{}); ok {
			if em, ok := resp["error"].(map[string]interface{}); ok {
				c.failed, _ = em["message"].(string)
			}
		}
		c.done = true
		message := c.failed
		if message == "" {
			message = "upstream Responses request failed"
		}
		out = append(out, map[string]interface{}{
			"error": map[string]interface{}{"message": message, "type": "upstream_error"},
		})
	}
	return out, nil
}

func (c *ResponsesSseToChat) toolHeaderChunk(st *responsesToolCall, args string) map[string]interface{} {
	return c.chunk(map[string]interface{}{
		"tool_calls": []interface{}{map[string]interface{}{
			"index": st.index,
			"id":    st.callID,
			"type":  "function",
			"function": map[string]interface{}{
				"name":      st.name,
				"arguments": args,
			},
		}},
	}, nil)
}

func (c *ResponsesSseToChat) toolDeltaChunk(st *responsesToolCall, delta string) map[string]interface{} {
	return c.chunk(map[string]interface{}{
		"tool_calls": []interface{}{map[string]interface{}{
			"index": st.index,
			"function": map[string]interface{}{
				"arguments": delta,
			},
		}},
	}, nil)
}

func (c *ResponsesSseToChat) finishReason() string {
	if len(c.order) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func (c *ResponsesSseToChat) finishReasonForResponse(resp map[string]interface{}, incompleteEvent bool) (string, bool) {
	status, _ := resp["status"].(string)
	details, _ := resp["incomplete_details"].(map[string]interface{})
	reason, _ := details["reason"].(string)
	return finishReasonForState(status, incompleteEvent, reason, len(c.order) > 0)
}

func finishReasonForState(status string, incompleteEvent bool, reason string, hasTools bool) (string, bool) {
	if incompleteEvent || status == "incomplete" {
		switch reason {
		case "max_output_tokens", "max_tokens", "length":
			return "length", true
		case "content_filter":
			return "content_filter", true
		default:
			return "", false
		}
	}
	if status == "failed" {
		return "", false
	}
	if hasTools {
		return "tool_calls", true
	}
	return "stop", true
}

// finishChunk emits the terminal Chat chunk with the given finish_reason and
// converted usage. Responses usage maps to Chat usage inline (input->prompt,
// output->completion); richer detail parsing stays in usage.ExtractUsage via
// the Usage field fallback in the server relay.
func (c *ResponsesSseToChat) finishChunk(reason string) map[string]interface{} {
	ch := c.chunk(map[string]interface{}{}, &reason)
	if m, ok := c.Usage.(map[string]interface{}); ok {
		num := func(k string) interface{} {
			if v, ok := m[k]; ok {
				return v
			}
			return float64(0)
		}
		prompt := num("input_tokens")
		completion := num("output_tokens")
		total := num("total_tokens")
		if total == float64(0) {
			if pf, ok := prompt.(float64); ok {
				if cf, ok := completion.(float64); ok {
					total = float64(pf + cf)
				}
			}
		}
		ch["usage"] = map[string]interface{}{
			"prompt_tokens":     prompt,
			"completion_tokens": completion,
			"total_tokens":      total,
		}
	}
	return ch
}

// Finish drains terminal chunks. Responses streams always terminate via
// response.completed/failed, so this is normally empty; it only emits a stop
// chunk when the upstream closed the body without a terminal event.
func (c *ResponsesSseToChat) Finish() []map[string]interface{} {
	if c.done {
		return nil
	}
	c.done = true
	return []map[string]interface{}{c.finishChunk("stop")}
}

// UsagePayload returns the raw Responses usage payload from response.completed.
func (c *ResponsesSseToChat) UsagePayload() interface{} {
	if c == nil {
		return nil
	}
	return c.Usage
}

// PushTypedEvent is the streaming hot path for Responses-to-Chat conversion.
// It decodes only the members that affect the conversion and emits typed
// chunks that encode to the exact JSON shapes produced by PushEvent.
func (c *ResponsesSseToChat) PushTypedEvent(data []byte) ([]TypedStreamEvent, bool, error) {
	var out []TypedStreamEvent
	terminal, err := c.pushTypedEvent(data, func(event TypedStreamEvent) {
		out = append(out, cloneResponsesTypedEvent(event))
	})
	return out, terminal, err
}

// PushTypedEventTo emits events synchronously without allocating a result
// slice or an owned chunk for each event.
func (c *ResponsesSseToChat) PushTypedEventTo(data []byte, emit func(TypedStreamEvent)) (bool, error) {
	return c.pushTypedEvent(data, emit)
}

func (c *ResponsesSseToChat) pushTypedEvent(data []byte, emit func(TypedStreamEvent)) (bool, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return false, nil
	}
	raw := &c.typedScratch
	*raw = responsesTypedEvent{}
	if err := json.Unmarshal(data, raw); err != nil {
		return false, nil
	}
	typ := raw.Type
	terminal := typ == responsesEventCompleted || typ == responsesEventIncomplete || typ == responsesEventFailed
	if c.done {
		return terminal, nil
	}
	switch typ {
	case responsesEventCreated:
		emit(c.typedRoleChunk())
	case responsesEventOutputTextDelta:
		if !c.started {
			emit(c.typedRoleChunk())
		}
		if delta := string(raw.Delta); delta != "" {
			emit(c.typedChunk(responsesChatDeltaJSON{Content: delta}, nil, nil))
		}
	case responsesEventOutputItemAdded:
		item := raw.Item
		if !item.Present {
			break
		}
		if string(item.Type) != "function_call" {
			if !c.started {
				emit(c.typedRoleChunk())
			}
			break
		}
		itemID := string(item.ID)
		if itemID == "" {
			itemID = string(item.CallID)
		}
		if itemID == "" {
			break
		}
		if old, dup := c.calls[itemID]; dup {
			if old.name == "" {
				old.name = string(item.Name)
			}
			if old.callID == "" {
				old.callID = string(item.CallID)
			}
			break
		}
		st := &responsesToolCall{
			index:  len(c.order),
			itemID: itemID,
			callID: string(item.CallID),
			name:   string(item.Name),
		}
		c.calls[itemID] = st
		c.order = append(c.order, itemID)
		if !c.started {
			emit(c.typedRoleChunk())
		}
		emit(c.typedToolHeaderChunk(st))
		st.headerSent = true
	case responsesEventFunctionCallArgumentsDelta:
		itemID := string(raw.ItemID)
		st := c.calls[itemID]
		if st == nil {
			st = &responsesToolCall{index: len(c.order), itemID: itemID}
			c.calls[itemID] = st
			c.order = append(c.order, itemID)
			st.headerSent = true
		}
		delta := string(raw.Delta)
		if !c.started {
			emit(c.typedRoleChunk())
		}
		if !st.headerSent {
			emit(c.typedToolHeaderChunk(st))
			st.headerSent = true
		}
		if delta != "" {
			emit(c.typedToolDeltaChunk(st, delta))
		}
	case responsesEventCompleted, responsesEventIncomplete:
		if raw.Response.Present && raw.Response.Usage.Present {
			c.Usage = raw.Response.Usage.Value
		}
		c.done = true
		reason, ok := finishReasonForState(
			string(raw.Response.Status),
			typ == responsesEventIncomplete,
			string(raw.Response.Incomplete.Reason),
			len(c.order) > 0,
		)
		if !ok {
			emit(responsesStreamError("unsupported Responses terminal state"))
			break
		}
		emit(c.typedFinishChunk(reason))
	case responsesEventFailed:
		message := ""
		if raw.Response.Present {
			message = string(raw.Response.Error.Message)
		}
		c.failed = message
		c.done = true
		if message == "" {
			message = "upstream Responses request failed"
		}
		emit(responsesStreamError(message))
	}
	return terminal, nil
}

// FinishTyped is the typed counterpart of Finish.
func (c *ResponsesSseToChat) FinishTyped() []TypedStreamEvent {
	var out []TypedStreamEvent
	c.finishTyped(func(event TypedStreamEvent) {
		out = append(out, cloneResponsesTypedEvent(event))
	})
	return out
}

// FinishTypedTo emits the missing terminal chunk directly to emit.
func (c *ResponsesSseToChat) FinishTypedTo(emit func(TypedStreamEvent)) {
	c.finishTyped(emit)
}

func (c *ResponsesSseToChat) finishTyped(emit func(TypedStreamEvent)) {
	if c.done {
		return
	}
	c.done = true
	emit(c.typedFinishChunk("stop"))
}

func (c *ResponsesSseToChat) typedChunk(delta responsesChatDeltaJSON, finish *string, usage *responsesChatUsageJSON) TypedStreamEvent {
	c.chunkScratch = responsesChatChunkJSON{
		Choices: [1]responsesChatChoiceJSON{{
			Delta:        delta,
			FinishReason: finish,
			Index:        0,
		}},
		Created: c.CreatedAt,
		ID:      c.ChatID,
		Model:   c.Model,
		Object:  "chat.completion.chunk",
		Usage:   usage,
	}
	return TypedStreamEvent{Value: &c.chunkScratch}
}

func (c *ResponsesSseToChat) typedRoleChunk() TypedStreamEvent {
	c.started = true
	return c.typedChunk(responsesChatDeltaJSON{Role: "assistant"}, nil, nil)
}

func (c *ResponsesSseToChat) typedToolHeaderChunk(st *responsesToolCall) TypedStreamEvent {
	return c.typedChunk(responsesChatDeltaJSON{ToolCalls: []responsesChatToolHeaderJSON{{
		Function: responsesChatFunctionHeaderJSON{Arguments: "", Name: st.name},
		ID:       st.callID,
		Index:    st.index,
		Type:     "function",
	}}}, nil, nil)
}

func (c *ResponsesSseToChat) typedToolDeltaChunk(st *responsesToolCall, delta string) TypedStreamEvent {
	return c.typedChunk(responsesChatDeltaJSON{ToolCalls: []responsesChatToolDeltaJSON{{
		Function: responsesChatFunctionDeltaJSON{Arguments: delta},
		Index:    st.index,
	}}}, nil, nil)
}

func (c *ResponsesSseToChat) typedFinishChunk(reason string) TypedStreamEvent {
	var usage *responsesChatUsageJSON
	if m, ok := c.Usage.(map[string]interface{}); ok {
		num := func(key string) interface{} {
			if v, ok := m[key]; ok {
				return v
			}
			return float64(0)
		}
		prompt := num("input_tokens")
		completion := num("output_tokens")
		total := num("total_tokens")
		if total == float64(0) {
			if pf, ok := prompt.(float64); ok {
				if cf, ok := completion.(float64); ok {
					total = float64(pf + cf)
				}
			}
		}
		c.usageScratch = responsesChatUsageJSON{
			CompletionTokens: completion,
			PromptTokens:     prompt,
			TotalTokens:      total,
		}
		usage = &c.usageScratch
	}
	return c.typedChunk(responsesChatDeltaJSON{}, &reason, usage)
}

func cloneResponsesTypedEvent(event TypedStreamEvent) TypedStreamEvent {
	chunk, ok := event.Value.(*responsesChatChunkJSON)
	if !ok {
		return event
	}
	cloned := *chunk
	if chunk.Usage != nil {
		usage := *chunk.Usage
		cloned.Usage = &usage
	}
	event.Value = &cloned
	return event
}

func responsesStreamError(message string) TypedStreamEvent {
	return TypedStreamEvent{
		Value: &responsesChatErrorJSON{Error: responsesChatErrorDetailJSON{
			Message: message,
			Type:    "upstream_error",
		}},
		Failure: true,
	}
}

// responsesChat* structs declare fields in the same lexicographic order that
// encoding/json uses for the map-based path, keeping relay bytes stable.
type responsesChatChunkJSON struct {
	Choices [1]responsesChatChoiceJSON `json:"choices"`
	Created uint64                     `json:"created"`
	ID      string                     `json:"id"`
	Model   string                     `json:"model"`
	Object  string                     `json:"object"`
	Usage   *responsesChatUsageJSON    `json:"usage,omitempty"`
}

type responsesChatChoiceJSON struct {
	Delta        responsesChatDeltaJSON `json:"delta"`
	FinishReason *string                `json:"finish_reason"`
	Index        int                    `json:"index"`
}

type responsesChatDeltaJSON struct {
	Content   string      `json:"content,omitempty"`
	Role      string      `json:"role,omitempty"`
	ToolCalls interface{} `json:"tool_calls,omitempty"`
}

type responsesChatToolHeaderJSON struct {
	Function responsesChatFunctionHeaderJSON `json:"function"`
	ID       string                          `json:"id"`
	Index    int                             `json:"index"`
	Type     string                          `json:"type"`
}

type responsesChatFunctionHeaderJSON struct {
	Arguments string `json:"arguments"`
	Name      string `json:"name"`
}

type responsesChatToolDeltaJSON struct {
	Function responsesChatFunctionDeltaJSON `json:"function"`
	Index    int                            `json:"index"`
}

type responsesChatFunctionDeltaJSON struct {
	Arguments string `json:"arguments"`
}

type responsesChatUsageJSON struct {
	CompletionTokens interface{} `json:"completion_tokens"`
	PromptTokens     interface{} `json:"prompt_tokens"`
	TotalTokens      interface{} `json:"total_tokens"`
}

type responsesChatErrorJSON struct {
	Error responsesChatErrorDetailJSON `json:"error"`
}

type responsesChatErrorDetailJSON struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

type responsesTypedEvent struct {
	Type     responsesEventKind  `json:"type"`
	Delta    streamLaxString     `json:"delta"`
	ItemID   streamLaxString     `json:"item_id"`
	Item     responsesTypedItem  `json:"item"`
	Response responsesTypedReply `json:"response"`
}

type responsesEventKind uint8

const (
	responsesEventUnknown responsesEventKind = iota
	responsesEventCreated
	responsesEventOutputTextDelta
	responsesEventOutputItemAdded
	responsesEventFunctionCallArgumentsDelta
	responsesEventCompleted
	responsesEventIncomplete
	responsesEventFailed
)

// UnmarshalJSON maps the small set of event names that drive conversion to a
// compact enum without allocating a string for every delta event. Escaped or
// non-string values fall back to the same tolerant decoding as streamLaxString.
func (k *responsesEventKind) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '"' {
		return nil
	}
	if bytes.IndexByte(data, '\\') < 0 && len(data) >= 2 && utf8.Valid(data[1:len(data)-1]) {
		switch {
		case bytes.Equal(data, []byte(`"response.created"`)):
			*k = responsesEventCreated
		case bytes.Equal(data, []byte(`"response.output_text.delta"`)):
			*k = responsesEventOutputTextDelta
		case bytes.Equal(data, []byte(`"response.output_item.added"`)):
			*k = responsesEventOutputItemAdded
		case bytes.Equal(data, []byte(`"response.function_call_arguments.delta"`)):
			*k = responsesEventFunctionCallArgumentsDelta
		case bytes.Equal(data, []byte(`"response.completed"`)):
			*k = responsesEventCompleted
		case bytes.Equal(data, []byte(`"response.incomplete"`)):
			*k = responsesEventIncomplete
		case bytes.Equal(data, []byte(`"response.failed"`)):
			*k = responsesEventFailed
		default:
			*k = responsesEventUnknown
		}
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case "response.created":
		*k = responsesEventCreated
	case "response.output_text.delta":
		*k = responsesEventOutputTextDelta
	case "response.output_item.added":
		*k = responsesEventOutputItemAdded
	case "response.function_call_arguments.delta":
		*k = responsesEventFunctionCallArgumentsDelta
	case "response.completed":
		*k = responsesEventCompleted
	case "response.incomplete":
		*k = responsesEventIncomplete
	case "response.failed":
		*k = responsesEventFailed
	default:
		*k = responsesEventUnknown
	}
	return nil
}

type responsesTypedItem struct {
	Present bool
	Type    streamLaxString
	ID      streamLaxString
	CallID  streamLaxString
	Name    streamLaxString
}

func (i *responsesTypedItem) UnmarshalJSON(data []byte) error {
	if !jsonObject(data) {
		return nil
	}
	var fields struct {
		Type   streamLaxString `json:"type"`
		ID     streamLaxString `json:"id"`
		CallID streamLaxString `json:"call_id"`
		Name   streamLaxString `json:"name"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*i = responsesTypedItem{
		Present: true,
		Type:    fields.Type,
		ID:      fields.ID,
		CallID:  fields.CallID,
		Name:    fields.Name,
	}
	return nil
}

type responsesTypedReply struct {
	Present    bool
	Status     streamLaxString
	Incomplete responsesTypedIncomplete
	Usage      responsesTypedOptionalValue
	Error      responsesTypedError
}

func (r *responsesTypedReply) UnmarshalJSON(data []byte) error {
	if !jsonObject(data) {
		return nil
	}
	var fields struct {
		Status            streamLaxString             `json:"status"`
		IncompleteDetails responsesTypedIncomplete    `json:"incomplete_details"`
		Usage             responsesTypedOptionalValue `json:"usage"`
		Error             responsesTypedError         `json:"error"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*r = responsesTypedReply{
		Present:    true,
		Status:     fields.Status,
		Incomplete: fields.IncompleteDetails,
		Usage:      fields.Usage,
		Error:      fields.Error,
	}
	return nil
}

type responsesTypedIncomplete struct {
	Reason streamLaxString
}

func (r *responsesTypedIncomplete) UnmarshalJSON(data []byte) error {
	if !jsonObject(data) {
		return nil
	}
	var fields struct {
		Reason streamLaxString `json:"reason"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	r.Reason = fields.Reason
	return nil
}

type responsesTypedError struct {
	Message streamLaxString
}

func (e *responsesTypedError) UnmarshalJSON(data []byte) error {
	if !jsonObject(data) {
		return nil
	}
	var fields struct {
		Message streamLaxString `json:"message"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	e.Message = fields.Message
	return nil
}

type responsesTypedOptionalValue struct {
	Present bool
	Value   interface{}
}

func (v *responsesTypedOptionalValue) UnmarshalJSON(data []byte) error {
	v.Present = true
	return json.Unmarshal(data, &v.Value)
}

type streamLaxString string

func (s *streamLaxString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '"' {
		return nil
	}
	if len(data) >= 2 && data[len(data)-1] == '"' {
		content := data[1 : len(data)-1]
		simple := true
		for _, b := range content {
			if b < 0x20 || b == '\\' || b == '"' {
				simple = false
				break
			}
		}
		if simple && utf8.Valid(content) {
			*s = streamLaxString(string(content))
			return nil
		}
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*s = streamLaxString(value)
	return nil
}

func jsonObject(data []byte) bool {
	data = bytes.TrimSpace(data)
	return len(data) > 0 && data[0] == '{'
}
