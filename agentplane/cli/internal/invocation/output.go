package invocation

import (
	"bytes"
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// ShowProto buffers the whole result so an invalid item cannot leave a partial page on stdout.
func ShowProto[T proto.Message](a *Invocation, messages []T, options protojson.MarshalOptions) error {
	var out bytes.Buffer
	for _, message := range messages {
		raw, err := ProtoJSONWithOptions(message, options)
		if err != nil {
			return err
		}
		if err := json.Compact(&out, raw); err != nil {
			return InvalidResponse("%v", err)
		}
		out.WriteByte('\n')
	}
	return a.WriteOutput(out.Bytes())
}

// ShowJSON writes one compact JSON value.
func (a *Invocation) ShowJSON(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return InvalidResponse("%v", err)
	}
	return a.WriteOutput(append(raw, '\n'))
}

func (a *Invocation) WriteOutput(data []byte) error {
	if _, err := a.stdout.Write(data); err != nil {
		return ClientFailure(ExitRefused, "INTERNAL", "write stdout: %v", err)
	}
	return nil
}

func (a *Invocation) AnnounceKey(key string) {
	fmt.Fprintf(a.Stderr(), "{\"idempotency_key\": %q}\n", key)
}
