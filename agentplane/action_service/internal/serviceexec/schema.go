package serviceexec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type object map[string]any

// Project supported request fields into JSON Schema. The service checks constraints
// such as UTF-8 byte limits that JSON Schema cannot express.
func inputSchema(input protoreflect.MessageDescriptor, depth int) (object, error) {
	if depth > 8 {
		return nil, fmt.Errorf("recursive or deeply nested action input: %s", input.FullName())
	}
	props := object{}
	schema := object{"type": "object", "additionalProperties": false, "properties": props}
	var required []string
	for i := 0; i < input.Fields().Len(); i++ {
		f := input.Fields().Get(i)
		name := string(f.Name())
		opts := f.Options()
		if proto.GetExtension(opts, actionpb.E_ActionOmit).(bool) {
			continue
		}
		// Remove translated rules from a copy, preserving all other constraints for reflection.
		rules := proto.CloneOf(proto.GetExtension(opts, validate.E_Field).(*validate.FieldRules))
		desc := proto.GetExtension(opts, actionpb.E_AgentFieldDescription).(string)
		// Protovalidate skips an unset field that has presence, and an ignored field at its
		// zero value, so the schema requires neither. A required oneof is below.
		optional := f.HasPresence() || rules.HasIgnore()
		if rules.HasIgnore() {
			rules.ClearIgnore()
		}
		var prop object
		var needed bool
		var err error
		if f.IsMap() {
			if f.MapKey().Kind() != protoreflect.StringKind {
				return nil, fmt.Errorf("unsupported map key %s", f.FullName())
			}
			// ProtoJSON writes a map as an object. Rules on its keys and values stay as text.
			var value object
			if value, _, err = valueSchema(f.MapValue(), &validate.FieldRules{}, depth); err != nil {
				return nil, err
			}
			prop = object{"type": "object", "additionalProperties": value}
			r := rules.GetMap()
			if r.HasMinPairs() {
				prop["minProperties"] = r.GetMinPairs()
				needed = r.GetMinPairs() > 0
				r.ClearMinPairs()
			}
			if r.HasMaxPairs() {
				prop["maxProperties"] = r.GetMaxPairs()
				r.ClearMaxPairs()
			}
			if r != nil && proto.Size(r) == 0 {
				rules.ClearMap()
			}
		} else {
			if f.Kind() == protoreflect.MessageKind && rules.GetRequired() {
				required = append(required, name)
				rules.ClearRequired()
			}
			if prop, needed, err = valueSchema(f, rules, depth); err != nil {
				return nil, err
			}
		}
		if f.IsList() {
			prop = object{"type": "array", "items": prop}
			r := rules.GetRepeated()
			if r.HasMinItems() {
				prop["minItems"] = r.GetMinItems()
				needed = needed || r.GetMinItems() > 0
				r.ClearMinItems()
			}
			if r.HasMaxItems() {
				prop["maxItems"] = r.GetMaxItems()
				r.ClearMaxItems()
			}
			if r != nil && proto.Size(r) == 0 {
				rules.ClearRepeated()
			}
		}
		if needed && !optional {
			required = append(required, name)
		}
		props[name] = prop
		// MCP clients expose field descriptions to models even when they strip
		// unknown JSON Schema keywords. Preserve the actual rules alongside the docs.
		if proto.Size(rules) != 0 {
			raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(rules)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.FullName(), err)
			}
			// protojson varies whitespace; keep the generated source reproducible.
			var compact bytes.Buffer
			if err := json.Compact(&compact, raw); err != nil {
				return nil, err
			}
			if desc != "" {
				desc += "\n"
			}
			desc += "Protovalidate: " + compact.String()
		}

		if desc != "" {
			prop["description"] = desc
		}

	}
	var exclusions []object
	for j := 0; j < input.Oneofs().Len(); j++ {
		oneof := input.Oneofs().Get(j)
		fields := oneof.Fields()
		if proto.GetExtension(oneof.Options(), validate.E_Oneof).(*validate.OneofRules).GetRequired() {
			var choices []object
			for i := 0; i < fields.Len(); i++ {
				choices = append(choices, object{"required": []string{string(fields.Get(i).Name())}})
			}
			if len(choices) == 1 {
				required = append(required, string(fields.Get(0).Name()))
			} else {
				exclusions = append(exclusions, object{"anyOf": choices})
			}
		}
		for i := 0; i < fields.Len(); i++ {
			f := fields.Get(i)
			for k := 0; k < i; k++ {
				other := fields.Get(k)
				exclusions = append(exclusions, object{"not": object{"required": []string{string(f.Name()), string(other.Name())}}})
			}
		}
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	if len(exclusions) > 0 {
		schema["allOf"] = exclusions
	}
	return schema, nil
}

// valueSchema projects one value of f, removing the rules it translates. needed reports a rule that
// makes the field required unless it has presence or is ignored.
func valueSchema(f protoreflect.FieldDescriptor, rules *validate.FieldRules, depth int) (object, bool, error) {
	prop := object{}
	needed := false
	require := func() { needed = true }
	switch f.Kind() {
	case protoreflect.MessageKind:
		switch f.Message().FullName() {
		case "google.protobuf.Duration":
			// ProtoJSON encodes Duration as a seconds string, not an object.
			prop["type"] = "string"
		case "google.protobuf.Timestamp":
			// ProtoJSON encodes Timestamp as an RFC 3339 string, not an object.
			prop["type"], prop["format"] = "string", "date-time"
		case "google.protobuf.FieldMask":
			// ProtoJSON encodes FieldMask as one string of comma-separated lowerCamelCase paths.
			prop["type"] = "string"
		case "google.protobuf.Struct":
			// ProtoJSON encodes Struct as any JSON object.
			prop["type"] = "object"
		default:
			nested, err := inputSchema(f.Message(), depth+1)
			if err != nil {
				return nil, false, err
			}
			prop = nested
		}
	case protoreflect.BoolKind:
		prop["type"] = "boolean"
	case protoreflect.EnumKind:
		// The names list only defined nonzero values, so it carries defined_only and a not_in of zero.
		r := rules.GetEnum()
		var names []string
		for j := 0; j < f.Enum().Values().Len(); j++ {
			v := f.Enum().Values().Get(j)
			n := int32(v.Number())
			if n != 0 && (len(r.GetIn()) == 0 || slices.Contains(r.GetIn(), n)) && !slices.Contains(r.GetNotIn(), n) {
				names = append(names, string(v.Name()))
			}
		}
		if r != nil {
			r.ClearDefinedOnly()
			r.SetIn(nil)
			r.SetNotIn(nil)
			if proto.Size(r) == 0 {
				rules.ClearEnum()
			}
		}
		prop["type"], prop["enum"] = "string", names
		if !f.IsList() {
			require()
		}
	case protoreflect.Uint64Kind:
		prop["type"], prop["pattern"], prop["maxLength"] = "string", "^(0|[1-9][0-9]*)$", 20
		if r := rules.GetUint64(); r.HasGt() && r.GetGt() == 0 {
			prop["pattern"] = "^[1-9][0-9]*$"
			r.ClearGt()
			require()
			if proto.Size(r) == 0 {
				rules.ClearUint64()
			}
		}
	case protoreflect.Uint32Kind:
		prop["type"], prop["minimum"] = "integer", 0
		r := rules.GetUint32()
		if r.HasGte() {
			prop["minimum"] = r.GetGte()
			r.ClearGte()
		}
		if r.HasLte() {
			prop["maximum"] = r.GetLte()
			r.ClearLte()
		}
		if r != nil && proto.Size(r) == 0 {
			rules.ClearUint32()
		}
		require()
	case protoreflect.StringKind:
		prop["type"] = "string"
		r := rules.GetString()
		if r.HasMaxLen() {
			prop["maxLength"] = r.GetMaxLen()
			r.ClearMaxLen()
		}
		if r.HasMinLen() {
			prop["minLength"] = r.GetMinLen()
			if r.GetMinLen() > 0 {
				require()
			}
			r.ClearMinLen()
		}
		if r.GetUuid() {
			prop["pattern"] = "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"
		} else if r.HasPattern() {
			// Both search unanchored. JSON Schema reads ECMA-262 and protovalidate RE2,
			// which agree on the plain classes, anchors and quantifiers these APIs use.
			prop["pattern"] = r.GetPattern()
			r.ClearPattern()
		}
		if r.GetMinBytes() > 0 || r.GetUuid() {
			prop["minLength"] = 1
			require()
		}
		if r != nil {
			r.ClearUuid()
			if r.GetMinBytes() == 1 {
				r.ClearMinBytes()
			}
			if proto.Size(r) == 0 {
				rules.ClearString()
			}
		}
	case protoreflect.Int32Kind:
		prop["type"] = "integer"
		r := rules.GetInt32()
		if r.HasGte() {
			prop["minimum"] = r.GetGte()
			r.ClearGte()
		}
		if r.HasLte() {
			prop["maximum"] = r.GetLte()
			r.ClearLte()
		}
		if r != nil && proto.Size(r) == 0 {
			rules.ClearInt32()
		}
	case protoreflect.Int64Kind:
		prop["type"] = "string"
		r := rules.GetInt64()
		switch {
		case r.HasGt() && r.GetGt() == 0:
			prop["pattern"] = "^[1-9][0-9]*$"
			r.ClearGt()
			require()
		case r.HasGte() && r.GetGte() == 0:
			prop["pattern"] = "^(0|[1-9][0-9]*)$"
			r.ClearGte()
		default:
			return nil, false, fmt.Errorf("unsupported int64 bounds on %s", f.FullName())
		}
		if proto.Size(r) == 0 {
			rules.ClearInt64()
		}
	default:
		return nil, false, fmt.Errorf("unsupported field %s", f.FullName())
	}
	return prop, needed, nil
}
