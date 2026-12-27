module

import Yaml.Parser
import Std.Data.HashSet

public section

/-! Read the YAML subset used by Debundle authoring files. Anchors, aliases
and tags are unsupported. Flow collections can span physical lines. -/

namespace Debundle.Checker.AuthoredSpec

inductive Yaml where
  | scalar (value : String)
  | sequence (values : Array Yaml)
  | mapping (values : Array (String × Yaml))
  deriving Repr, Inhabited, BEq

namespace Yaml

private abbrev Events := List _root_.Yaml.SpannedEvent

private def checkProps (props : _root_.Yaml.NodeProps) (pos : _root_.Yaml.Pos) : Except String Unit := do
  if props.anchor.isSome then throw s!"YAML {pos}: anchors are unsupported"
  if props.tag.isSome then throw s!"YAML {pos}: explicit tags are unsupported"

/-- Read events before schema resolution: `001`, `null` and `false` are strings.
Mapping order is significant to the spec reader. -/
private partial def node (events : Events) : Except String (Yaml × Events) := do
  let e :: rest := events | throw "expected a YAML value"
  match e.event with
  | .scalar text _ props =>
    checkProps props e.span.start
    return (.scalar text, rest)
  | .seqStart props _ =>
    checkProps props e.span.start
    let mut tail := rest
    let mut items := #[]
    repeat
      if let ⟨.seqEnd, _⟩ :: more := tail then return (.sequence items, more)
      let (item, more) ← node tail
      items := items.push item
      tail := more
    throw "unterminated YAML sequence"
  | .mapStart props _ =>
    checkProps props e.span.start
    let mut tail := rest
    let mut fields : Array (String × Yaml) := #[]
    let mut keys : Std.HashSet String := {}
    repeat
      let key :: more := tail | throw "unterminated YAML mapping"
      if let .mapEnd := key.event then return (.mapping fields, more)
      let .scalar name _ p := key.event | throw s!"YAML {key.span.start}: expected a scalar key"
      checkProps p key.span.start
      if keys.contains name then throw s!"YAML {key.span.start}: duplicate YAML key {repr name}"
      keys := keys.insert name
      let (value, after) ← node more
      fields := fields.push (name, value)
      tail := after
    throw "unterminated YAML mapping"
  | .alias _ => throw s!"YAML {e.span.start}: aliases are unsupported"
  | _ => throw s!"YAML {e.span.start}: expected a value"

def parse (source : String) : Except String Yaml := do
  let events ← (_root_.Yaml.Parser.parseSpannedEvents source { maxDocuments := 1 }).mapError toString
  let ⟨.streamStart, _⟩ :: ⟨.docStart _, _⟩ :: body := events.toList
    | throw "expected a nonempty YAML document"
  let (value, [⟨.docEnd _, _⟩, ⟨.streamEnd, _⟩]) ← node body
    | throw "expected one YAML document"
  return value

def entries : Yaml → Except String (Array (String × Yaml))
  | .mapping values => pure values
  | _ => throw "expected a YAML mapping"

def values : Yaml → Except String (Array Yaml)
  | .sequence values => pure values
  | _ => throw "expected a YAML sequence"

def valuesOrEmpty : Yaml → Except String (Array Yaml)
  | .scalar "" | .scalar "null" | .scalar "~" => pure #[]
  | value => values value

def string : Yaml → Except String String
  | .scalar value => pure value
  | _ => throw "expected a YAML string scalar"

def find (value : Yaml) (key : String) : Except String Yaml := do
  let fields ← entries value
  match fields.find? (·.1 == key) with
  | some (_, field) => pure field
  | none => throw ("missing YAML field " ++ reprStr key)

def find? (value : Yaml) (key : String) : Except String (Option Yaml) := do
  let fields ← entries value
  pure ((fields.find? (·.1 == key)).map (·.2))

def knownKeys (value : Yaml) (context : String) (allowed : List String) : Except String Unit := do
  for (key, _) in (← entries value) do
    unless allowed.contains key do throw (s!"{context}: unsupported field " ++ reprStr key)

def getString (value : Yaml) (key : String) : Except String String := do
  string (← find value key)

def strings (value : Yaml) : Except String (Array String) := do
  (← values value).mapM string

end Yaml

end Debundle.Checker.AuthoredSpec

end
