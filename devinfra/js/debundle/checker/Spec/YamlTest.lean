module

import Checker.Spec.Yaml

public section

open Debundle.Checker.AuthoredSpec

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def testMultilineFlow : IO Unit := do
  let parsed ← IO.ofExcept <| Yaml.parse <| String.intercalate "\n" [
    "values: [",
    "  alpha, # comment outside a quoted scalar",
    "  \"beta",
    "    # hash inside double quotes\",",
    "  'it''s",
    "    # hash inside single quotes',",
    "  \"line one",
    "",
    "    line two\",",
    "  {label: \"gamma, # nested quoted data\", nested: [one,",
    "    two]},",
    "  final",
    "  ]"]
  let values ← IO.ofExcept <| Yaml.find parsed "values"
  check (values == .sequence #[
    .scalar "alpha",
    .scalar "beta # hash inside double quotes",
    .scalar "it's # hash inside single quotes",
    .scalar "line one\nline two",
    .mapping #[
      ("label", .scalar "gamma, # nested quoted data"),
      ("nested", .sequence #[.scalar "one", .scalar "two"])],
    .scalar "final"])
    "multiline flow comments, quoted scalars, or nested collections parsed incorrectly"
  let root ← IO.ofExcept <| Yaml.parse "[alpha,\n  beta]"
  check (root == .sequence #[.scalar "alpha", .scalar "beta"])
    "a root-level multiline flow sequence was not parsed"
  let sequenceItem ← IO.ofExcept <| Yaml.parse "values:\n  - [alpha,\n    beta]\n"
  let items ← IO.ofExcept <| Yaml.find sequenceItem "values"
  check (items == .sequence #[.sequence #[.scalar "alpha", .scalar "beta"]])
    "a multiline flow collection in a block sequence item was not parsed"

private def testMatchColon : IO Unit := do
  let source := "var label = \"key: value\";"
  let parseMatch := fun value => Yaml.parse ("source_matches:\n  - match: " ++ value ++ "\n")
  for value in [source, "key:\tvalue", "key:"] do
    if (parseMatch value).isOk then throw (IO.userError s!"accepted plain match scalar: {value}")
  if (Yaml.parse "source_matches: [{match: var label = \"key: value\";}]").isOk then
    throw (IO.userError "accepted a mapping separator inside a plain flow value")
  let plain ← IO.ofExcept (parseMatch "key:value # comment: ignored")
  check ((← IO.ofExcept (Yaml.find plain "source_matches")) ==
    .sequence #[.mapping #[("match", .scalar "key:value")]]) "changed a valid plain match"
  for value in ["'" ++ source ++ "'", "\"var label = \\\"key: value\\\";\"", "|-\n      " ++ source] do
    let parsed ← IO.ofExcept (parseMatch value)
    let matchesYaml ← IO.ofExcept (Yaml.find parsed "source_matches")
    check (matchesYaml == .sequence #[.mapping #[("match", .scalar source)]])
      "quoting or a literal block changed the match text"

def main : IO Unit := do
  testMatchColon
  testMultilineFlow
  let plain ← IO.ofExcept <| Yaml.parse <| String.intercalate "\n" [
    "team's: /team's/app/ # docs/",
    "width: 2\" # inches",
    "flow: [team's, # comment",
    "  'quoted # value', {key: another's}]"]
  check (plain == .mapping #[
    ("team's", .scalar "/team's/app/"), ("width", .scalar "2\""),
    ("flow", .sequence #[.scalar "team's", .scalar "quoted # value",
      .mapping #[("key", .scalar "another's")]])])
    "a quote inside plain text hid a comment or a delimiter"
  let quoted ← IO.ofExcept <| Yaml.parse <| String.intercalate "\n" [
    "'it''s: # a key': [\"a\\\" ] # b\",",
    "  'c'' ] # d'] # outside"]
  check (quoted == .mapping #[("it's: # a key", .sequence #[.scalar "a\" ] # b", .scalar "c' ] # d"])])
    "escaped quotes exposed a mapping separator, flow delimiter or comment"
  match Yaml.parse "value: [alpha,\n  beta\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unterminated multiline flow collection")
  match Yaml.parse "value: [alpha,\n  , beta]\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an empty item in a multiline flow collection")
  match Yaml.parse "value: *outside\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unresolved YAML alias")
  match Yaml.parse "value: 1\nvalue: 2\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted a duplicate YAML mapping key")
  for source in [
      "key: &label text", "key: [!!str text]", "!local key: text",
      "key: &label [one]", "key: !local {nested: two}", "key: !!seq [one]",
      "? [key]\n: value", "key: first\n---\nkey: second", "# no document"] do
    if (Yaml.parse source).isOk then throw (IO.userError s!"accepted unsupported YAML: {source}")

end
