module

import Operations.SpecYaml

public section

open EsmSplit.Approaches.Operations.AuthoredSpec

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
    "]"]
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

def main : IO Unit := do
  testMultilineFlow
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

end
