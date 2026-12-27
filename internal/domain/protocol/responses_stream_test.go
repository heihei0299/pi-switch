package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

var _ TypedStreamEventEmitter = (*ResponsesSseToChat)(nil)

// RED: Responses-SSE-to-Chat-SSE converter (mirror of ChatSseToResponses).
func TestResponsesSseToChat_Stream(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	feed := []map[string]interface{}{
		{"type": "response.created", "response": map[string]interface{}{"id": "resp_1"}},
		{"type": "response.output_item.added", "output_index": float64(0),
			"item": map[string]interface{}{"id": "msg_1", "type": "message"}},
		{"type": "response.output_text.delta", "item_id": "msg_1",
			"output_index": float64(0), "content_index": float64(0), "delta": "hello"},
		{"type": "response.output_item.added", "output_index": float64(1),
			"item": map[string]interface{}{"id": "fc_1", "type": "function_call",
				"call_id": "call_1", "name": "get_time", "arguments": ""}},
		{"type": "response.function_call_arguments.delta", "item_id": "fc_1",
			"output_index": float64(1), "delta": "{}"},
		{"type": "response.completed", "response": map[string]interface{}{"id": "resp_1",
			"usage": map[string]interface{}{"input_tokens": float64(10),
				"output_tokens": float64(5), "total_tokens": float64(15)}}},
	}
	var chunks []map[string]interface{}
	for _, ev := range feed {
		out, err := c.PushEvent(ev)
		if err != nil {
			t.Fatalf("PushEvent: %v", err)
		}
		chunks = append(chunks, out...)
	}
	chunks = append(chunks, c.Finish()...)

	var sawText, sawTool bool
	var final map[string]interface{}
	for _, ch := range chunks {
		if ch["object"] != "chat.completion.chunk" {
			t.Fatalf("chunk object = %v, want chat.completion.chunk", ch["object"])
		}
		choices, _ := ch["choices"].([]interface{})
		if len(choices) == 0 {
			t.Fatalf("chunk has no choices: %v", ch)
		}
		first, _ := choices[0].(map[string]interface{})
		if fr, ok := first["finish_reason"]; ok && fr != nil {
			final = ch
			continue
		}
		delta, _ := first["delta"].(map[string]interface{})
		if delta == nil {
			continue
		}
		if delta["content"] == "hello" {
			sawText = true
		}
		if tcs, ok := delta["tool_calls"].([]interface{}); ok {
			for _, raw := range tcs {
				m, _ := raw.(map[string]interface{})
				fn, _ := m["function"].(map[string]interface{})
				if fn["name"] == "get_time" {
					sawTool = true
				}
				if args, _ := fn["arguments"].(string); args != "" && args != "{}" {
					t.Fatalf("unexpected arguments delta %q", args)
				}
			}
		}
	}
	if !sawText {
		t.Fatal("no text delta chunk with content hello")
	}
	if !sawTool {
		t.Fatal("no tool_calls chunk for get_time")
	}
	if final == nil {
		t.Fatal("no final chunk with finish_reason")
	}
	choices, _ := final["choices"].([]interface{})
	first, _ := choices[0].(map[string]interface{})
	if first["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason = %v, want tool_calls", first["finish_reason"])
	}
	usage, _ := final["usage"].(map[string]interface{})
	if usage["prompt_tokens"] != float64(10) || usage["completion_tokens"] != float64(5) {
		t.Fatalf("final usage = %v, want prompt 10 / completion 5", usage)
	}
}

func TestResponsesSseToChat_FailedEmitsErrorWithoutFinish(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	out, err := c.PushEvent(map[string]interface{}{
		"type":     "response.failed",
		"response": map[string]interface{}{"error": map[string]interface{}{"message": "boom"}},
	})
	if err != nil {
		t.Fatalf("PushEvent: %v", err)
	}
	out = append(out, c.Finish()...)
	var failure map[string]interface{}
	for _, event := range out {
		if raw, ok := event["error"].(map[string]interface{}); ok {
			failure = raw
		}
		if choices, ok := event["choices"].([]interface{}); ok && len(choices) > 0 {
			first, _ := choices[0].(map[string]interface{})
			if first["finish_reason"] != nil {
				t.Fatalf("failed stream emitted finish_reason %v", first["finish_reason"])
			}
		}
	}
	if failure == nil || failure["message"] != "boom" {
		t.Fatalf("failure event = %v, want upstream error", failure)
	}
}

// Contract: a failure after tool output must remain an error, not a successful tool_calls finish.
func TestResponsesSseToChat_FailedAfterToolsEmitsError(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	sawFailure := false
	for _, event := range []map[string]interface{}{
		{"type": "response.output_item.added", "item": map[string]interface{}{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "get_time", "arguments": ""}},
		{"type": "response.failed", "response": map[string]interface{}{"error": map[string]interface{}{"message": "boom"}}},
	} {
		out, err := c.PushEvent(event)
		if err != nil {
			t.Fatalf("PushEvent: %v", err)
		}
		for _, chunk := range out {
			if raw, ok := chunk["error"].(map[string]interface{}); ok && raw["message"] == "boom" {
				sawFailure = true
			}
			if choices, ok := chunk["choices"].([]interface{}); ok && len(choices) > 0 {
				first, _ := choices[0].(map[string]interface{})
				if first["finish_reason"] != nil {
					t.Fatalf("failed-after-tools emitted finish_reason %v", first["finish_reason"])
				}
			}
		}
	}
	if !sawFailure {
		t.Fatal("failed-after-tools did not emit upstream error")
	}
	out, err := c.PushEvent(map[string]interface{}{"type": "response.completed"})
	if err != nil {
		t.Fatalf("late completion: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("events after failed stream = %v", out)
	}
}

// RED c2: arguments delta without a preceding added must keep its payload.
func TestResponsesSseToChat_OrphanArgumentsDeltaKept(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	out, err := c.PushEvent(map[string]interface{}{
		"type": "response.function_call_arguments.delta", "item_id": "fc_9",
		"output_index": float64(0), "delta": "{\"x\":1}",
	})
	if err != nil {
		t.Fatalf("PushEvent: %v", err)
	}
	joined := ""
	for _, ch := range out {
		choices, _ := ch["choices"].([]interface{})
		if len(choices) == 0 {
			continue
		}
		delta, _ := choices[0].(map[string]interface{})["delta"].(map[string]interface{})
		if delta == nil {
			continue
		}
		if tcs, ok := delta["tool_calls"].([]interface{}); ok {
			for _, raw := range tcs {
				m, _ := raw.(map[string]interface{})
				fn, _ := m["function"].(map[string]interface{})
				if args, _ := fn["arguments"].(string); args != "" {
					joined += args
				}
			}
		}
	}
	if joined != "{\"x\":1}" {
		t.Fatalf("orphan arguments delta lost, got %q", joined)
	}
}

// Contract: failed/incomplete/truncated Responses streams must not become a successful tool_calls finish.
func TestResponsesSseToChat_IncompleteUsesLengthFinish(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	out, err := c.PushEvent(map[string]interface{}{
		"type": "response.incomplete",
		"response": map[string]interface{}{
			"status":             "incomplete",
			"incomplete_details": map[string]interface{}{"reason": "max_output_tokens"},
		},
	})
	if err != nil {
		t.Fatalf("PushEvent: %v", err)
	}
	out = append(out, c.Finish()...)
	for _, chunk := range out {
		choices, _ := chunk["choices"].([]interface{})
		if len(choices) == 0 {
			continue
		}
		first, _ := choices[0].(map[string]interface{})
		if first["finish_reason"] != nil && first["finish_reason"] != "length" {
			t.Fatalf("finish_reason = %v, want length", first["finish_reason"])
		}
		if first["finish_reason"] == "length" {
			return
		}
	}
	t.Fatal("incomplete stream did not emit length finish_reason")
}

func TestResponsesSseToChat_ContentFilterFinish(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	out, err := c.PushEvent(map[string]interface{}{
		"type": "response.incomplete",
		"response": map[string]interface{}{
			"status":             "incomplete",
			"incomplete_details": map[string]interface{}{"reason": "content_filter"},
		},
	})
	if err != nil {
		t.Fatalf("PushEvent: %v", err)
	}
	for _, chunk := range out {
		choices, _ := chunk["choices"].([]interface{})
		if len(choices) == 0 {
			continue
		}
		first, _ := choices[0].(map[string]interface{})
		if first["finish_reason"] == "content_filter" {
			return
		}
	}
	t.Fatal("content_filter stream did not preserve finish_reason")
}

func TestResponsesSseToChat_MalformedIncompleteEmitsError(t *testing.T) {
	c := NewResponsesSseToChat("gpt-4o-mini")
	out, err := c.PushEvent(map[string]interface{}{"type": "response.incomplete"})
	if err != nil {
		t.Fatalf("PushEvent: %v", err)
	}
	if len(out) != 1 || out[0]["error"] == nil {
		t.Fatalf("malformed incomplete event = %v, want explicit error", out)
	}
}

func TestResponsesSseToChatTypedPathMatchesMapPath(t *testing.T) {
	sequences := map[string][]string{
		"text-tools-usage": {
			`{"type":"response.created","response":{"id":"resp_1"}}`,
			`{"type":"response.output_text.delta","delta":"hello"}`,
			`{"type":"response.output_text.delta","delta":123}`,
			`{"type":"response.output_text.delta","delta":""}`,
			`{"type":"response.output_item.added","item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"get_time"}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}"}`,
			`{"type":"response.output_item.added","item":{"id":"fc_1","call_id":"late","name":"late_name"}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_orphan","delta":"{\"x\":1}"}`,
			`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
			`{"type":"response.output_text.delta","delta":"late"}`,
		},
		"late-added-fields-incomplete": {
			`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_2"}}`,
			`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"later"}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_2","delta":"{}"}`,
			`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"usage":{"input_tokens":2,"output_tokens":0}}}`,
		},
		"message-role-and-stop": {
			`{"type":"response.output_item.added","item":{"id":"msg_1","type":"message"}}`,
			`{"type":"response.output_item.added","item":"not-an-object"}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		},
		"failed-after-tools": {
			`{"type":"response.output_item.added","item":{"id":"fc_3","type":"function_call","call_id":"call_3","name":"f"}}`,
			`{"type":"response.failed","response":{"error":{"message":"boom"}}}`,
			`{"type":"response.completed","response":{}}`,
		},
		"malformed-incomplete": {
			`{"type":"response.incomplete"}`,
		},
		"derived-total-and-wrong-usage": {
			`{"type":"response.output_text.delta","delta":"x"}`,
			`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":3,"output_tokens":4}}}`,
		},
		"null-usage": {
			`{"type":"response.completed","response":{"usage":null}}`,
		},
		"unknown-and-wrong-types": {
			`{"type":5,"delta":true,"item_id":false}`,
			`{"type":"response.output_item.added","item":5}`,
			`{"type":"response.function_call_arguments.delta","item_id":5,"delta":false}`,
		},
		"escaped-and-duplicate-types": {
			`{"type":"response.output_text.delta","type":"response\u002eoutput_text.delta","delta":"escaped"}`,
			`{"type":"response.output_text.delta","delta":"kept","type":"response.unknown"}`,
		},
		"scratch-isolation": {
			`{"type":"response.output_text.delta","delta":"first"}`,
			`{"type":"response.output_text.delta"}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_4","delta":"{}"}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_4"}`,
		},
	}
	for name, sequence := range sequences {
		t.Run(name, func(t *testing.T) {
			oldConverter := fixedResponsesSseToChat()
			typedConverter := fixedResponsesSseToChat()
			for i, raw := range sequence {
				var decoded map[string]interface{}
				var oldEvents []map[string]interface{}
				var oldTerminal bool
				if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
					oldTerminal = isResponsesTerminal(decoded)
					var err error
					oldEvents, err = oldConverter.PushEvent(decoded)
					if err != nil {
						t.Fatalf("event %d old conversion: %v", i, err)
					}
				}
				typedEvents, typedTerminal, err := typedConverter.PushTypedEvent([]byte(raw))
				if err != nil {
					t.Fatalf("event %d typed conversion: %v", i, err)
				}
				if typedTerminal != oldTerminal {
					t.Fatalf("event %d terminal = %t, want %t", i, typedTerminal, oldTerminal)
				}
				assertTypedMatchesMap(t, i, oldEvents, typedEvents)
			}
			assertTypedMatchesMap(t, -1, oldConverter.Finish(), typedConverter.FinishTyped())
			oldUsage, _ := json.Marshal(oldConverter.UsagePayload())
			typedUsage, _ := json.Marshal(typedConverter.UsagePayload())
			if !reflect.DeepEqual(oldUsage, typedUsage) {
				t.Fatalf("usage payload = %s, want %s", typedUsage, oldUsage)
			}
		})
	}
}

func TestResponsesSseToChatTypedPathIgnoresNonObjectData(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", `"text"`, "123", "{broken"} {
		events, terminal, err := fixedResponsesSseToChat().PushTypedEvent([]byte(raw))
		if err != nil || terminal || len(events) != 0 {
			t.Fatalf("PushTypedEvent(%q) = (%v, %t, %v), want empty", raw, events, terminal, err)
		}
	}
}

func TestResponsesSseToChatEmitterMatchesMapPath(t *testing.T) {
	oldConverter := fixedResponsesSseToChat()
	newConverter := fixedResponsesSseToChat()
	sequence := []string{
		`{"type":"response.output_text.delta","delta":"hello"}`,
		`{"type":"response.output_item.added","item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"f"}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}"}`,
		`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":3,"output_tokens":4}}}`,
	}
	for i, raw := range sequence {
		var decoded map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatal(err)
		}
		wantTerminal := isResponsesTerminal(decoded)
		oldEvents, err := oldConverter.PushEvent(decoded)
		if err != nil {
			t.Fatal(err)
		}
		var emitted []TypedStreamEvent
		terminal, err := newConverter.PushTypedEventTo([]byte(raw), func(event TypedStreamEvent) {
			value, marshalErr := json.Marshal(event.Value)
			if marshalErr != nil {
				t.Fatalf("event %d marshal emitted value: %v", i, marshalErr)
			}
			emitted = append(emitted, TypedStreamEvent{
				Type:    event.Type,
				Value:   json.RawMessage(value),
				Failure: event.Failure,
			})
		})
		if err != nil || terminal != wantTerminal {
			t.Fatalf("event %d emitter = (%t, %v), want terminal=%t", i, terminal, err, wantTerminal)
		}
		assertTypedMatchesMap(t, i, oldEvents, emitted)
	}
	var oldFinish []map[string]interface{}
	oldFinish = append(oldFinish, oldConverter.Finish()...)
	var newFinish []TypedStreamEvent
	newConverter.FinishTypedTo(func(event TypedStreamEvent) {
		value, err := json.Marshal(event.Value)
		if err != nil {
			t.Fatalf("marshal finish value: %v", err)
		}
		newFinish = append(newFinish, TypedStreamEvent{
			Type:    event.Type,
			Value:   json.RawMessage(value),
			Failure: event.Failure,
		})
	})
	assertTypedMatchesMap(t, -1, oldFinish, newFinish)
}

func TestResponsesSseToChatTypedEventsRemainIndependent(t *testing.T) {
	converter := fixedResponsesSseToChat()
	events, _, err := converter.PushTypedEvent([]byte(
		`{"type":"response.output_item.added","item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"f"}}`,
	))
	if err != nil || len(events) != 2 {
		t.Fatalf("first PushTypedEvent = (%d events, %v), want 2", len(events), err)
	}
	first, _ := json.Marshal(events[0].Value)
	second, _ := json.Marshal(events[1].Value)
	if string(first) == string(second) {
		t.Fatalf("distinct events alias the same value: %s", first)
	}
	if _, _, err := converter.PushTypedEvent([]byte(
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}"}`,
	)); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(events[0].Value)
	if string(after) != string(first) {
		t.Fatalf("earlier event mutated from %s to %s", first, after)
	}
}

func fixedResponsesSseToChat() *ResponsesSseToChat {
	return &ResponsesSseToChat{
		Model:     "gpt-4o-mini",
		ChatID:    "chatcmpl-fixed",
		CreatedAt: 123,
		calls:     map[string]*responsesToolCall{},
	}
}

func isResponsesTerminal(data map[string]interface{}) bool {
	typ, _ := data["type"].(string)
	return typ == "response.completed" || typ == "response.incomplete" || typ == "response.failed"
}

func assertTypedMatchesMap(t *testing.T, index int, oldEvents []map[string]interface{}, typedEvents []TypedStreamEvent) {
	t.Helper()
	if len(typedEvents) != len(oldEvents) {
		t.Fatalf("event %d typed emitted %d chunks, want %d", index, len(typedEvents), len(oldEvents))
	}
	for i, oldEvent := range oldEvents {
		typedEvent := typedEvents[i]
		oldJSON, err := json.Marshal(oldEvent)
		if err != nil {
			t.Fatalf("event %d old marshal: %v", index, err)
		}
		typedJSON, err := json.Marshal(typedEvent.Value)
		if err != nil {
			t.Fatalf("event %d typed marshal: %v", index, err)
		}
		if !reflect.DeepEqual(typedJSON, oldJSON) {
			t.Fatalf("event %d chunk %d JSON = %s, want %s", index, i, typedJSON, oldJSON)
		}
		oldType, _ := oldEvent["type"].(string)
		if typedEvent.Type != oldType {
			t.Fatalf("event %d chunk %d type = %q, want %q", index, i, typedEvent.Type, oldType)
		}
		_, oldFailure := oldEvent["error"]
		if typedEvent.Failure != oldFailure {
			t.Fatalf("event %d chunk %d failure = %t, want %t", index, i, typedEvent.Failure, oldFailure)
		}
	}
}
