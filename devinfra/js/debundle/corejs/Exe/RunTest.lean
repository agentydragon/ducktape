module

import CoreJS.Exe.Run

open CoreJS Lean

public def main : IO Unit := do
  let tags : List (String × TypeofTag) := [
    ("undefined", .undefined), ("object", .object), ("boolean", .boolean), ("number", .number),
    ("string", .string), ("symbol", .symbol), ("function", .function), ("bigint", .bigint)]
  for (text, expected) in tags do
    let .ok actual := Decode.typeofTag text | throw (IO.userError s!"failed to parse typeof tag {text}")
    unless actual == expected do throw (IO.userError s!"wrong typeof tag for {text}")
  let .error _ := Decode.typeofTag "banana" |
    throw (IO.userError "accepted an impossible typeof result")

  let json ← IO.ofExcept <| Json.parse
    "{\"hostTypes\":[[\"factory\",\"function\"]],\"hostIn\":[[\"window\",\"ready\",false]]}"
  let input ← IO.ofExcept <| Decode.replayInput json fun _ _ => pure (Program.single [])
  let expectedTypes : List (HostIdentity × String) := [(SpecRealm.hostName "factory", "function")]
  let actualTypes : List (HostIdentity × String) :=
    input.hostTypes.map fun (name, tag) => (name, TypeofTag.text tag)
  unless actualTypes == expectedTypes do
    throw (IO.userError "ReplayInput did not retain the typed host typeof result")
  let expectedIn : List HostInObservation :=
    [{ receiver := SpecRealm.hostName "window", key := "ready", present := false }]
  unless input.hostIn == expectedIn do
    throw (IO.userError "ReplayInput did not decode named host membership fields")

  let invalid ← IO.ofExcept <| Json.parse "{\"hostTypes\":[[\"factory\",\"banana\"]]}"
  match Decode.replayInput invalid fun _ _ => pure (Program.single []) with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "ReplayInput accepted an unknown typeof result")
