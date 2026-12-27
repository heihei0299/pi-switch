package provider

import (
	"strings"
	"testing"
)

func TestUpstreamUnmarshalRejectsOnlyTopLevelExactNullExposure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "missing", raw: `{}`},
		{name: "empty", raw: `{"exposedModels":[]}`},
		{name: "null", raw: `{"exposedModels": null}`, wantErr: true},
		{name: "duplicate last null", raw: `{"exposedModels":[],"exposedModels":null}`, wantErr: true},
		{name: "duplicate last array", raw: `{"exposedModels":null,"exposedModels":[]}`},
		{name: "escaped exact key", raw: `{"expos\u0065dModels":null}`, wantErr: true},
		{name: "different case", raw: `{"ExposedModels":null}`},
		{name: "nested field", raw: `{"headers":{"exposedModels":null}}`},
		{name: "array value", raw: `{"models":[{"exposedModels":null}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var upstream Upstream
			err := upstream.UnmarshalJSON([]byte(tc.raw))
			if tc.wantErr && (err == nil || !strings.Contains(err.Error(), "exposedModels")) {
				t.Fatalf("error = %v, want exposedModels rejection", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestUpstreamUnmarshalPreservesMalformedJSONError(t *testing.T) {
	var upstream Upstream
	if err := upstream.UnmarshalJSON([]byte(`{"exposedModels":null,`)); err == nil {
		t.Fatal("malformed JSON without field closing punctuation succeeded")
	}
}
