package inference

import (
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
)

// Outbound JSON objects are consumed as JSON values, so their member order is
// not an input requirement. Keep the v1 value semantics while avoiding map-key
// sorting on every nested request object.
var outboundJSONOptions = jsonv2.JoinOptions(jsonv1.DefaultOptionsV1(), jsonv2.Deterministic(false))

func marshalOutboundBody(body map[string]interface{}) ([]byte, error) {
	return jsonv2.Marshal(body, outboundJSONOptions)
}
