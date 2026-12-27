package protocol

import (
	"encoding/json"
	"fmt"
)

type chatResponsesInput struct {
	Choices []chatResponsesChoice `json:"choices"`
	Usage   json.RawMessage       `json:"usage"`
}

type chatResponsesChoice struct {
	FinishReason string             `json:"finish_reason"`
	Delta        chatResponsesDelta `json:"delta"`
}

type chatResponsesDelta struct {
	ReasoningContent string                   `json:"reasoning_content"`
	Content          string                   `json:"content"`
	ToolCalls        []*chatResponsesToolCall `json:"tool_calls"`
}

type chatResponsesToolCall struct {
	Index    float64                `json:"index"`
	ID       string                 `json:"id"`
	Function *chatResponsesFunction `json:"function"`
}

type chatResponsesFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatResponsesContentPart struct {
	Annotations []interface{} `json:"annotations"`
	Text        string        `json:"text"`
	Type        string        `json:"type"`
}

type chatResponsesMessageItem struct {
	Content []interface{} `json:"content"`
	ID      string        `json:"id"`
	Role    string        `json:"role"`
	Status  string        `json:"status"`
	Type    string        `json:"type"`
}

type chatResponsesFunctionCallItem struct {
	Arguments string `json:"arguments"`
	CallID    string `json:"call_id"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Type      string `json:"type"`
}

type chatResponsesIncompleteDetails struct {
	Reason string `json:"reason"`
}

type chatResponsesResponse struct {
	CreatedAt         float64                         `json:"created_at"`
	ID                string                          `json:"id"`
	IncompleteDetails *chatResponsesIncompleteDetails `json:"incomplete_details,omitempty"`
	Model             string                          `json:"model"`
	Object            string                          `json:"object"`
	Output            []interface{}                   `json:"output"`
	Status            string                          `json:"status"`
	Usage             interface{}                     `json:"usage,omitempty"`
}

type chatResponsesEvent struct {
	Response chatResponsesResponse `json:"response"`
	Type     string                `json:"type"`
}

type chatResponsesItemAddedEvent struct {
	Item        interface{} `json:"item"`
	OutputIndex int         `json:"output_index"`
	Type        string      `json:"type"`
}

type chatResponsesContentPartAddedEvent struct {
	ContentIndex int                      `json:"content_index"`
	ItemID       string                   `json:"item_id"`
	OutputIndex  int                      `json:"output_index"`
	Part         chatResponsesContentPart `json:"part"`
	Type         string                   `json:"type"`
}

type chatResponsesTextDeltaEvent struct {
	ContentIndex int    `json:"content_index"`
	Delta        string `json:"delta"`
	ItemID       string `json:"item_id"`
	OutputIndex  int    `json:"output_index"`
	Type         string `json:"type"`
}

type chatResponsesArgumentsDeltaEvent struct {
	Delta       string `json:"delta"`
	ItemID      string `json:"item_id"`
	OutputIndex int    `json:"output_index"`
	Type        string `json:"type"`
}

type chatResponsesTextDoneEvent struct {
	ContentIndex int    `json:"content_index"`
	ItemID       string `json:"item_id"`
	OutputIndex  int    `json:"output_index"`
	Text         string `json:"text"`
	Type         string `json:"type"`
}

type chatResponsesContentPartDoneEvent struct {
	ContentIndex int                      `json:"content_index"`
	ItemID       string                   `json:"item_id"`
	OutputIndex  int                      `json:"output_index"`
	Part         chatResponsesContentPart `json:"part"`
	Type         string                   `json:"type"`
}

type chatResponsesArgumentsDoneEvent struct {
	Arguments   string `json:"arguments"`
	ItemID      string `json:"item_id"`
	OutputIndex int    `json:"output_index"`
	Type        string `json:"type"`
}

// PushTypedEvent consumes one Chat Completions SSE data payload without
// building the intermediate map tree used by PushFrame. Chat streams carry
// their terminal marker as the separate [DONE] frame, so the per-event
// terminal flag is always false.
func (c *ChatSseToResponses) PushTypedEvent(data []byte) ([]TypedStreamEvent, bool, error) {
	var events []TypedStreamEvent
	terminal, err := c.pushTypedEvent(data, false, func(event TypedStreamEvent) {
		events = append(events, event)
	})
	return events, terminal, err
}

// PushTypedEventTo emits converted Responses events synchronously so the
// streaming relay can avoid per-delta event slices and chunk allocations.
func (c *ChatSseToResponses) PushTypedEventTo(data []byte, emit func(TypedStreamEvent)) (bool, error) {
	return c.pushTypedEvent(data, true, emit)
}

func (c *ChatSseToResponses) pushTypedEvent(data []byte, reusable bool, emit func(TypedStreamEvent)) (bool, error) {
	input := &c.typedInput
	clear(input.Choices)
	input.Choices = input.Choices[:0]
	input.Usage = nil
	if err := json.Unmarshal(data, input); err != nil {
		events, terminal, fallbackErr := c.pushTypedEventFallback(data)
		if fallbackErr != nil {
			return terminal, fallbackErr
		}
		for _, event := range events {
			emit(event)
		}
		return terminal, nil
	}
	if input.Usage != nil {
		var usage interface{}
		if json.Unmarshal(input.Usage, &usage) != nil {
			return false, nil
		}
		c.Usage = chatUsageToResponsesUsageGeneric(usage)
	}
	if len(input.Choices) == 0 {
		return false, nil
	}
	choice := input.Choices[0]
	if choice.FinishReason != "" {
		c.FinishReason = choice.FinishReason
	}
	delta := choice.Delta
	if reasoning := delta.ReasoningContent; reasoning != "" {
		for _, event := range c.typedOpenText() {
			emit(event)
		}
		c.appendText(reasoning)
		c.emitTypedTextDelta(reasoning, reusable, emit)
	}
	if content := delta.Content; content != "" {
		for _, event := range c.typedOpenText() {
			emit(event)
		}
		c.appendText(content)
		c.emitTypedTextDelta(content, reusable, emit)
	}
	if delta.ToolCalls != nil {
		if !c.ResponseStarted {
			c.ResponseStarted = true
			emit(c.typedCreated())
		}
		for _, call := range delta.ToolCalls {
			if call == nil {
				continue
			}
			idx := int(call.Index)
			var slot *ChatToolCallState
			for i := range c.ToolCalls {
				if c.ToolCalls[i].Index == idx {
					slot = &c.ToolCalls[i]
					break
				}
			}
			if slot == nil {
				newSlot := ChatToolCallState{
					Index:       idx,
					ItemID:      fmt.Sprintf("fc_%d_%d", c.OutputIndex, idx),
					OutputIndex: c.OutputIndex,
				}
				newSlot.CallID = call.ID
				if call.Function != nil {
					newSlot.Name = call.Function.Name
				}
				c.OutputIndex++
				emit(c.typedFunctionCallAdded(&newSlot))
				c.ToolCalls = append(c.ToolCalls, newSlot)
				slot = &c.ToolCalls[len(c.ToolCalls)-1]
			}
			if call.Function != nil && call.Function.Arguments != "" {
				slot.Arguments += call.Function.Arguments
				c.emitTypedArgumentsDelta(slot, call.Function.Arguments, reusable, emit)
			}
		}
	}
	return false, nil
}

// pushTypedEventFallback keeps malformed or non-standard Chat chunks on the
// map path so their tolerant coercion behavior remains byte-for-byte exact.
func (c *ChatSseToResponses) pushTypedEventFallback(data []byte) ([]TypedStreamEvent, bool, error) {
	var decoded map[string]interface{}
	if json.Unmarshal(data, &decoded) != nil {
		return nil, false, nil
	}
	events, err := c.PushFrame(decoded)
	if err != nil {
		return nil, false, err
	}
	var typed []TypedStreamEvent
	for _, event := range events {
		typ, _ := event["type"].(string)
		_, hasError := event["error"]
		typed = append(typed, TypedStreamEvent{
			Type:    typ,
			Value:   event,
			Failure: hasError || typ == "response.failed",
		})
	}
	return typed, false, nil
}

func (c *ChatSseToResponses) typedCreated() TypedStreamEvent {
	return TypedStreamEvent{Type: "response.created", Value: &chatResponsesEvent{
		Response: chatResponsesResponse{
			CreatedAt: float64(c.CreatedAt),
			ID:        c.ResponseID,
			Model:     c.Model,
			Object:    "response",
			Output:    []interface{}{},
			Status:    "in_progress",
		},
		Type: "response.created",
	}}
}

// typedOpenText emits the response/message/part opening events once, shared
// by content and reasoning deltas.
func (c *ChatSseToResponses) typedOpenText() []TypedStreamEvent {
	var events []TypedStreamEvent
	if !c.ResponseStarted {
		c.ResponseStarted = true
		events = append(events, c.typedCreated())
	}
	if !c.MessageOpen {
		c.MessageOpen = true
		c.MessageItemID = fmt.Sprintf("msg_%d", c.OutputIndex)
		c.MessageOutputIndex = c.OutputIndex
		c.OutputIndex++
		events = append(events, TypedStreamEvent{
			Type: "response.output_item.added",
			Value: &chatResponsesItemAddedEvent{
				Item: &chatResponsesMessageItem{
					Content: []interface{}{},
					ID:      c.MessageItemID,
					Role:    "assistant",
					Status:  "in_progress",
					Type:    "message",
				},
				OutputIndex: c.MessageOutputIndex,
				Type:        "response.output_item.added",
			},
		})
		events = append(events, TypedStreamEvent{
			Type: "response.content_part.added",
			Value: &chatResponsesContentPartAddedEvent{
				ContentIndex: 0,
				ItemID:       c.MessageItemID,
				OutputIndex:  c.MessageOutputIndex,
				Part: chatResponsesContentPart{
					Annotations: []interface{}{},
					Text:        "",
					Type:        "output_text",
				},
				Type: "response.content_part.added",
			},
		})
	}
	return events
}

func (c *ChatSseToResponses) typedTextDelta(delta string) TypedStreamEvent {
	return TypedStreamEvent{Type: "response.output_text.delta", Value: &chatResponsesTextDeltaEvent{
		ContentIndex: 0,
		Delta:        delta,
		ItemID:       c.MessageItemID,
		OutputIndex:  c.MessageOutputIndex,
		Type:         "response.output_text.delta",
	}}
}

func (c *ChatSseToResponses) emitTypedTextDelta(delta string, reusable bool, emit func(TypedStreamEvent)) {
	if !reusable {
		emit(c.typedTextDelta(delta))
		return
	}
	c.typedTextDeltaScratch = chatResponsesTextDeltaEvent{
		ContentIndex: 0,
		Delta:        delta,
		ItemID:       c.MessageItemID,
		OutputIndex:  c.MessageOutputIndex,
		Type:         "response.output_text.delta",
	}
	emit(TypedStreamEvent{Type: "response.output_text.delta", Value: &c.typedTextDeltaScratch})
}

func (c *ChatSseToResponses) typedFunctionCallAdded(call *ChatToolCallState) TypedStreamEvent {
	return TypedStreamEvent{Type: "response.output_item.added", Value: &chatResponsesItemAddedEvent{
		Item: &chatResponsesFunctionCallItem{
			Arguments: "",
			CallID:    call.CallID,
			ID:        call.ItemID,
			Name:      call.Name,
			Status:    "in_progress",
			Type:      "function_call",
		},
		OutputIndex: call.OutputIndex,
		Type:        "response.output_item.added",
	}}
}

func (c *ChatSseToResponses) typedArgumentsDelta(call *ChatToolCallState, delta string) TypedStreamEvent {
	return TypedStreamEvent{Type: "response.function_call_arguments.delta", Value: &chatResponsesArgumentsDeltaEvent{
		Delta:       delta,
		ItemID:      call.ItemID,
		OutputIndex: call.OutputIndex,
		Type:        "response.function_call_arguments.delta",
	}}
}

func (c *ChatSseToResponses) emitTypedArgumentsDelta(call *ChatToolCallState, delta string, reusable bool, emit func(TypedStreamEvent)) {
	if !reusable {
		emit(c.typedArgumentsDelta(call, delta))
		return
	}
	c.typedArgumentsDeltaScratch = chatResponsesArgumentsDeltaEvent{
		Delta:       delta,
		ItemID:      call.ItemID,
		OutputIndex: call.OutputIndex,
		Type:        "response.function_call_arguments.delta",
	}
	emit(TypedStreamEvent{Type: "response.function_call_arguments.delta", Value: &c.typedArgumentsDeltaScratch})
}
func (c *ChatSseToResponses) typedMessageItem(status string) *chatResponsesMessageItem {
	return &chatResponsesMessageItem{
		Content: []interface{}{chatResponsesContentPart{
			Annotations: []interface{}{},
			Text:        c.Text,
			Type:        "output_text",
		}},
		ID:     c.MessageItemID,
		Role:   "assistant",
		Status: status,
		Type:   "message",
	}
}

func (c *ChatSseToResponses) typedFunctionCallItem(call *ChatToolCallState, status string) *chatResponsesFunctionCallItem {
	return &chatResponsesFunctionCallItem{
		Arguments: call.Arguments,
		CallID:    call.CallID,
		ID:        call.ItemID,
		Name:      call.Name,
		Status:    status,
		Type:      "function_call",
	}
}

func (c *ChatSseToResponses) typedCompletedOutput(status string) []interface{} {
	out := make([]interface{}, 0, len(c.ToolCalls)+1)
	if c.MessageOpen && c.Text != "" {
		out = append(out, c.typedMessageItem(status))
	}
	for i := range c.ToolCalls {
		out = append(out, c.typedFunctionCallItem(&c.ToolCalls[i], status))
	}
	return out
}

// FinishTyped drains the terminal Responses events using the same state
// transitions and JSON shapes as Finish.
func (c *ChatSseToResponses) FinishTyped() []TypedStreamEvent {
	var events []TypedStreamEvent
	status := c.outputItemStatus()
	if c.MessageOpen && c.Text != "" {
		events = append(events, TypedStreamEvent{Type: "response.output_text.done", Value: &chatResponsesTextDoneEvent{
			ContentIndex: 0,
			ItemID:       c.MessageItemID,
			OutputIndex:  c.MessageOutputIndex,
			Text:         c.Text,
			Type:         "response.output_text.done",
		}})
		events = append(events, TypedStreamEvent{Type: "response.content_part.done", Value: &chatResponsesContentPartDoneEvent{
			ContentIndex: 0,
			ItemID:       c.MessageItemID,
			OutputIndex:  c.MessageOutputIndex,
			Part: chatResponsesContentPart{
				Annotations: []interface{}{},
				Text:        c.Text,
				Type:        "output_text",
			},
			Type: "response.content_part.done",
		}})
		events = append(events, TypedStreamEvent{Type: "response.output_item.done", Value: &chatResponsesItemAddedEvent{
			Item:        c.typedMessageItem(status),
			OutputIndex: c.MessageOutputIndex,
			Type:        "response.output_item.done",
		}})
	}
	for i := range c.ToolCalls {
		call := &c.ToolCalls[i]
		events = append(events, TypedStreamEvent{Type: "response.function_call_arguments.done", Value: &chatResponsesArgumentsDoneEvent{
			Arguments:   call.Arguments,
			ItemID:      call.ItemID,
			OutputIndex: call.OutputIndex,
			Type:        "response.function_call_arguments.done",
		}})
		events = append(events, TypedStreamEvent{Type: "response.output_item.done", Value: &chatResponsesItemAddedEvent{
			Item:        c.typedFunctionCallItem(call, status),
			OutputIndex: call.OutputIndex,
			Type:        "response.output_item.done",
		}})
	}
	finalStatus, incompleteReason := responsesStatusForChatFinish(c.FinishReason)
	response := chatResponsesResponse{
		CreatedAt: float64(c.CreatedAt),
		ID:        c.ResponseID,
		Model:     c.Model,
		Object:    "response",
		Output:    c.typedCompletedOutput(status),
		Status:    finalStatus,
		Usage:     c.Usage,
	}
	if incompleteReason != "" {
		response.IncompleteDetails = &chatResponsesIncompleteDetails{Reason: incompleteReason}
	}
	eventType := "response." + finalStatus
	events = append(events, TypedStreamEvent{Type: eventType, Value: &chatResponsesEvent{
		Response: response,
		Type:     eventType,
	}})
	return events
}

// FinishTypedTo drains terminal events without retaining an intermediate
// result slice; terminal emission happens once per stream.
func (c *ChatSseToResponses) FinishTypedTo(emit func(TypedStreamEvent)) {
	for _, event := range c.FinishTyped() {
		emit(event)
	}
}
