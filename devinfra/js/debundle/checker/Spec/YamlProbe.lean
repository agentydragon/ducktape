module

import Checker.Spec.Yaml
import Lean.Data.Json

open Debundle.Checker.AuthoredSpec Lean

private partial def encode : Yaml → Json
  | .scalar value => .str value
  | .sequence items => .arr (items.map encode)
  | .mapping fields => Json.mkObj (fields.toList.map fun (key, value) => (key, encode value))

public def main : IO UInt32 := do
  match Yaml.parse (← (← IO.getStdin).readToEnd) with
  | .ok yaml => IO.println (encode yaml).compress; return 0
  | .error reason => IO.eprintln reason; return 1
