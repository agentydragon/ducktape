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
