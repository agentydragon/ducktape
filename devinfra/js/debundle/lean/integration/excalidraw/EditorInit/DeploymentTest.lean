module

import EditorInit.Deployment

public section

open EditorInit Lean

private def draw (bits spelling : String) : Json :=
  Json.mkObj [("bits", .str bits), ("radix36", .str spelling)]

private def input (draws : List Json) (fields : List (String × Json) := []) : String :=
  (Json.mkObj ([("platform", .str "Linux"), ("userAgent", .str "test"), ("random", toJson draws)] ++ fields)).compress

def main : IO Unit := do
  let half := draw "3fe0000000000000" "0.i"
  let clipboard := Json.mkObj [("available", .bool true), ("readText", .bool true), ("writeText", .bool false),
    ("write", .bool true), ("item", .bool true), ("toBlob", .bool false)]
  let deployment ← IO.ofExcept (Deployment.parse (input [half, draw "0000000000000000" "0", half]
    [("now", toJson [123, 123, 124]), ("clipboard", clipboard), ("workerType", .str "function"),
      ("arraySorts", .arr #[Json.mkObj [("property", .str "label"), ("keys", toJson [[90], [65]]),
        ("order", toJson [1, 0])]])]))
  unless deployment.random.toList.map (·.bits) == [0x3fe0000000000000, 0, 0x3fe0000000000000] &&
      deployment.random.toList.map (·.radix36) == ["0.i", "0", "0.i"] &&
      deployment.now == #[123, 123, 124] && deployment.window.workerType.map (·.text) == some "function" &&
      (deployment.window.navigator.map (·.platform)) == some "Linux" &&
      (deployment.window.clipboard.bind (·.has "clipboard" "writeText")) == some false &&
      (deployment.arraySorts[0]?.map (·.order)) == some [1, 0] do
    throw (IO.userError "deployment observations did not survive decoding in order")
  for invalid in [input [draw "3ff0000000000000" "0.i"], input [draw "000000000000000g" "0"],
      input [draw "00000000" "0"], input [draw "0000000000000000" "0.0"],
      input [half, draw "3fe0000000000000" "0.j"],
      input [] [("now", toJson [8640000000000001])], input [] [("workerType", .str "Worker")]] do
    if (Deployment.parse invalid).isOk then throw (IO.userError s!"accepted invalid deployment: {invalid}")

end
