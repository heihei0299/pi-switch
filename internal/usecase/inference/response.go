package inference

import (
	"encoding/json"
	jsontext "encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/heihei0299/pi-switch/internal/domain/usage"
)

type processedResponse struct {
	Body  []byte
	Usage *usage.UsageSummary
	Cost  *float64
}

func processNonStreamResponse(request PreparedRequest, raw []byte) (processedResponse, error) {
	body := raw
	var usageSum *usage.UsageSummary
	if request.ProtocolPlan.NeedsConvert() {
		var response map[string]interface{}
		if err := unmarshalUpstreamJSON(raw, &response); err != nil {
			return processedResponse{}, fmt.Errorf("upstream response is not valid JSON: %w", err)
		}
		converted, err := request.ProtocolPlan.TransformResponse(response, request.Model)
		if err != nil {
			return processedResponse{}, err
		}
		body, err = json.Marshal(converted)
		if err != nil {
			return processedResponse{}, fmt.Errorf("converted response is not serializable: %w", err)
		}
		usageSum = usage.ExtractUsage(response)
	} else {
		usageSum = usage.ExtractUsageJSON(raw)
	}
	return processedResponse{Body: body, Usage: usageSum, Cost: usage.CalcUsageCost(request.ModelEntry, usageSum)}, nil
}

// Unmarshal uses the v2 decoder with the map semantics callers depend on:
// duplicate names keep their last value and invalid UTF-8 is replaced.
func unmarshalUpstreamJSON(raw []byte, dst *map[string]interface{}) error {
	return jsonv2.Unmarshal(raw, dst, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
}
