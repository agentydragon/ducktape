module

import EditorInit.Deployment

public section

open EditorInit Lean

private def spelling (bits text : String) (radix : Nat := 36) : Json :=
  Json.mkObj [("bits", .str bits), ("radix", toJson radix), ("text", .str text)]

private def input (draws : List String) (fields : List (String × Json) := []) : String :=
  (Json.mkObj ([("platform", .str "Linux"), ("userAgent", .str "test"), ("random", toJson draws)] ++ fields)).compress

def main : IO Unit := do
  let half := "3fe0000000000000"
  let zero := "0000000000000000"
  let clipboard := Json.mkObj [("available", .bool true), ("readText", .bool true), ("writeText", .bool false),
    ("write", .bool true), ("item", .bool true), ("toBlob", .bool false)]
  let deployment ← IO.ofExcept (Deployment.parse (input [half, zero, half]
    [("now", toJson [123, 123, 124]), ("numberFormatting", toJson [spelling half "0.i", spelling zero "0"]), ("clipboard", clipboard), ("workerType", .str "function"),
      ("arraySorts", .arr #[Json.mkObj [("property", .str "label"), ("keys", toJson [[90], [65]]),
        ("order", toJson [1, 0])]])]))
  unless deployment.random.toList == [0x3fe0000000000000, 0, 0x3fe0000000000000] &&
      deployment.toStartupReplay.format? 0x3fe0000000000000 36 == some "0.i" &&
      deployment.now == #[123, 123, 124] && deployment.window.workerType.map (·.text) == some "function" &&
      deployment.window.navigator.platform == some "Linux" &&
      (deployment.window.clipboard.bind (·.has "clipboard" "writeText")) == some false &&
      (deployment.arraySorts[0]?.map (·.order)) == some [1, 0] do
    throw (IO.userError "deployment observations did not survive decoding in order")
  for invalid in [input ["3ff0000000000000"], input ["000000000000000g"], input ["00000000"],
      input [] [("numberFormatting", toJson [spelling half "0.i", spelling half "0.j"])],
      input [] [("numberFormatting", toJson [spelling half "0.i" 37])],
      input [] [("now", toJson [8640000000000001])], input [] [("workerType", .str "Worker")]] do
    if (Deployment.parse invalid).isOk then throw (IO.userError s!"accepted invalid deployment: {invalid}")

end
