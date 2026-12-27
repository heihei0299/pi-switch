package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

var _ TypedStreamEventEmitter = (*ChatSseToResponses)(nil)

func TestChatSseToResponsesTypedPathMatchesMapPath(t *testing.T) {
	sequences := []struct {
		name  string
		steps []string
	}{
		{
			name: "text reasoning and length finish",
			steps: []string{
				`{"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":2},"completion_tokens_details":{"reasoning_tokens":1}},"choices":[{"delta":{"reasoning_content":"think","content":"answer"}}]}`,
				`{"choices":[{"delta":{"reasoning_content":"ing","content":""}}]}`,
				`{"choices":[{"delta":{}}]}`,
				`{"choices":[{"delta":{},"finish_reason":"length"}]}`,
			},
		},
		{
			name: "tool calls and duplicate indexes",
			steps: []string{
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"first","arguments":"{\"a\":"}},{"index":1,"id":"call_2","function":{"name":"second"}},null]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}},{"index":1,"function":{"arguments":""}},{"index":2,"id":"call_3","function":{"name":"third","arguments":"ok"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"tail"}}]},"finish_reason":"tool_calls"}]}`,
			},
		},
		{
			name: "text then tool output order",
			steps: []string{
				`{"choices":[{"delta":{"content":"hello"}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"tool","arguments":"{}"}}]}}]}`,
				`{"choices":[{"delta":{"content":" world"},"finish_reason":"stop"}]}`,
			},
		},
		{
			name: "invalid choices usage only and content filter",
			steps: []string{
				`{"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10},"choices":null}`,
				`{"choices":[{"delta":{"content":"x"},"finish_reason":"content_filter"}]}`,
				`{"usage":null,"choices":[null]}`,
				`{"choices":[]}`,
				`{"choices":{}}`,
				`null`,
				`[]`,
				`"text"`,
				`not-json`,
			},
		},
		{
			name: "finish reason before invalid delta",
			steps: []string{
				`{"choices":[{"finish_reason":"length","delta":null}]}`,
				`{"choices":[{"finish_reason":"stop","delta":[]}]}`,
				`{"choices":[{"finish_reason":7,"delta":{"content":"ok"}}]}`,
			},
		},
	}

	for _, tc := range sequences {
		t.Run(tc.name, func(t *testing.T) {
			oldConverter := NewChatSseToResponses("model")
			newConverter := NewChatSseToResponses("model")
			oldConverter.ResponseID, newConverter.ResponseID = "resp_test", "resp_test"
			oldConverter.CreatedAt, newConverter.CreatedAt = 1700000000, 1700000000

			for i, raw := range tc.steps {
				var decoded map[string]interface{}
				var oldEvents []map[string]interface{}
				if json.Unmarshal([]byte(raw), &decoded) == nil {
					var err error
					oldEvents, err = oldConverter.PushFrame(decoded)
					if err != nil {
						t.Fatalf("step %d PushFrame: %v", i, err)
					}
				}
				typedEvents, terminal, err := newConverter.PushTypedEvent([]byte(raw))
				if err != nil {
					t.Fatalf("step %d PushTypedEvent: %v", i, err)
				}
				if terminal {
					t.Fatalf("step %d typed chat event unexpectedly terminal", i)
				}
				assertTypedEventsMatchMaps(t, i, oldEvents, typedEvents)
				if got, want := newConverter.UsagePayload(), oldConverter.UsagePayload(); !reflect.DeepEqual(got, want) {
					t.Fatalf("step %d UsagePayload = %#v, want %#v", i, got, want)
				}
			}
			assertTypedEventsMatchMaps(t, len(tc.steps), oldConverter.Finish(), newConverter.FinishTyped())
		})
	}
}

func assertTypedEventsMatchMaps(t *testing.T, step int, want []map[string]interface{}, got []TypedStreamEvent) {
	t.Helper()
	var values []interface{}
	for i, event := range got {
		values = append(values, event.Value)
		if event.Failure {
			t.Fatalf("step %d typed event %q unexpectedly marked failure", step, event.Type)
		}
		if i < len(want) {
			wantType, _ := want[i]["type"].(string)
			if event.Type != wantType {
				t.Fatalf("step %d typed event type = %q, want %q", step, event.Type, wantType)
			}
		}
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("step %d marshal map events: %v", step, err)
	}
	gotJSON, err := json.Marshal(values)
	if err != nil {
		t.Fatalf("step %d marshal typed events: %v", step, err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("step %d typed JSON = %s, want %s", step, gotJSON, wantJSON)
	}
}

func TestChatSseToResponsesEmitterMatchesMapPath(t *testing.T) {
	oldConverter := NewChatSseToResponses("model")
	newConverter := NewChatSseToResponses("model")
	oldConverter.ResponseID, newConverter.ResponseID = "resp_test", "resp_test"
	oldConverter.CreatedAt, newConverter.CreatedAt = 1700000000, 1700000000
	for i, raw := range []string{
		`{"choices":[{"delta":{"content":"a"}}]}`,
		`{"choices":[{"delta":{"content":"b"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
	} {
		var decoded map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatal(err)
		}
		oldEvents, err := oldConverter.PushFrame(decoded)
		if err != nil {
			t.Fatal(err)
		}
		var emitted []TypedStreamEvent
		terminal, err := newConverter.PushTypedEventTo([]byte(raw), func(event TypedStreamEvent) {
			value, marshalErr := json.Marshal(event.Value)
			if marshalErr != nil {
				t.Fatalf("step %d marshal emitted value: %v", i, marshalErr)
			}
			emitted = append(emitted, TypedStreamEvent{
				Type:    event.Type,
				Value:   json.RawMessage(value),
				Failure: event.Failure,
			})
		})
		if err != nil || terminal {
			t.Fatalf("step %d emitter = (%t, %v), want non-terminal", i, terminal, err)
		}
		assertTypedEventsMatchMaps(t, i, oldEvents, emitted)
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
	assertTypedEventsMatchMaps(t, len(oldFinish), oldFinish, newFinish)
}
