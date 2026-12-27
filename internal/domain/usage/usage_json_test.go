package usage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestExtractUsageJSONMatchesMapExtraction(t *testing.T) {
	inputs := []string{
		`{"type":"response.completed","usage":{"input_tokens":100,"output_tokens":50,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":10}}}`,
		`{"type":"message","usage":{"input_tokens":100,"output_tokens":50,"cache_creation_input_tokens":200,"cache_read_input_tokens":700}}`,
		`{"usage":{"prompt_tokens":8,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":6}}}`,
		`{"type":"response.completed","usage":{"input_tokens":0,"output_tokens":0}}`,
		`{"type":"response.completed","usage":{}}`,
		`{"type":"response.completed","usage":null}`,
		`{"type":"response.completed","usage":"invalid"}`,
		`{"type":1,"usage":{"input_tokens":1}}`,
		`{"content":"large","nested":{"usage":{"input_tokens":999}}}`,
		`{"type":"response.completed","usage":{"input_tokens":1e1000}}`,
		`{"type":"response.completed","content":"\u003c","usage":{"input_tokens":3}}`,
		`[{"type":"response.completed","usage":{"input_tokens":1}}]`,
		`{"type":"response.completed","usage":{"input_tokens":1}`,
	}
	for index, input := range inputs {
		var value map[string]interface{}
		_ = json.Unmarshal([]byte(input), &value)
		want := ExtractUsage(value)
		got := ExtractUsageJSON([]byte(input))
		if !usageSummaryEqual(got, want) {
			t.Errorf("input %d: ExtractUsageJSON() = %+v, want %+v", index, got, want)
		}
	}
}

func TestExtractUsageJSONFollowsTopLevelFieldRules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  *UsageSummary
	}{
		{
			name:  "case insensitive",
			input: `{"TYPE":"response.completed","USAGE":{"input_tokens":10,"output_tokens":2}}`,
			want: &UsageSummary{
				PromptTokens: 10, CompletionTokens: 2,
				PromptTokensKnown: true, CompletionTokensKnown: true,
			},
		},
		{
			name:  "escaped names",
			input: `{"t\u0079pe":"message","us\u0061ge":{"input_tokens":100,"output_tokens":2,"cache_creation_input_tokens":20,"cache_read_input_tokens":5}}`,
			want: &UsageSummary{
				PromptTokens: 125, CompletionTokens: 2, CacheWriteTokens: 20,
				CachedTokens: 5, CachedTokensKnown: true, PromptTokensKnown: true,
				CompletionTokensKnown: true, CacheWriteTokensKnown: true,
			},
		},
		{
			name:  "duplicate last object",
			input: `{"usage":{"input_tokens":1,"output_tokens":1},"usage":{"input_tokens":2,"output_tokens":3}}`,
			want: &UsageSummary{
				PromptTokens: 2, CompletionTokens: 3,
				PromptTokensKnown: true, CompletionTokensKnown: true,
			},
		},
		{
			name:  "duplicate last null",
			input: `{"usage":{"input_tokens":1,"output_tokens":1},"usage":null}`,
		},
		{
			name:  "trailing data",
			input: `{"usage":{"input_tokens":1,"output_tokens":1}} x`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractUsageJSON([]byte(tc.input))
			if !usageSummaryEqual(got, tc.want) {
				t.Fatalf("ExtractUsageJSON() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func usageSummaryEqual(left, right *UsageSummary) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func BenchmarkExtractUsageJSON(b *testing.B) {
	content := strings.Repeat("x", 1<<20)
	raw := []byte(fmt.Sprintf(`{"id":"resp","type":"response.completed","output":[{"type":"message","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":100,"output_tokens":50,"input_tokens_details":{"cached_tokens":20}}}`, content))
	for _, tc := range []struct {
		name string
		run  func(*testing.B)
	}{
		{"full_map", func(b *testing.B) {
			var value map[string]interface{}
			if err := json.Unmarshal(raw, &value); err != nil {
				b.Fatal(err)
			}
			if ExtractUsage(value) == nil {
				b.Fatal("usage missing")
			}
		}},
		{"usage_only", func(b *testing.B) {
			if ExtractUsageJSON(raw) == nil {
				b.Fatal("usage missing")
			}
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tc.run(b)
			}
		})
	}
}
