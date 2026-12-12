// Package resourceproto converts between resource API structs and their protobuf
// representations. The two schemas share JSON field names.
package resourceproto

import (
	"encoding/json"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Encode fills and returns the supplied message. A resource field unknown to
// the protobuf schema is an error.
func Encode[M proto.Message](resource any, message M) (M, error) {
	data, err := json.Marshal(resource)
	if err != nil {
		return message, err
	}
	return message, protojson.Unmarshal(data, message)
}

// Decode reads a typed message into a resource using its usual JSON decoder.
// Unknown JSON fields are ignored by default, so unstructured requests that
// require strict validation need their own decoder.
func Decode(message proto.Message, resource any) error {
	data, err := protojson.Marshal(message)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, resource)
}
