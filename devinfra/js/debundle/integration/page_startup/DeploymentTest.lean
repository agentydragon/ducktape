module

import Checker.Startup.Deployment

public section

open Debundle.Checker Lean

private def spelling (bits text : String) (radix : Nat := 36) : Json :=
  Json.mkObj [("bits", .str bits), ("radix", toJson radix), ("text", .str text)]

private def input (draws : List String) (fields : List (String × Json) := []) : Json :=
  Json.mkObj (("random", toJson draws) :: fields)

def main : IO Unit := do
  let half := "3fe0000000000000"
  let zero := "0000000000000000"
  let replay ← IO.ofExcept (StartupReplay.parse (input [half, zero, half]
    [("now", toJson [123, 123, 124]), ("numberFormatting", toJson [spelling half "0.i", spelling zero "0"]),
      ("arraySorts", .arr #[Json.mkObj [("property", .str "label"), ("keys", toJson [[90], [65]]),
        ("order", toJson [1, 0])]])]))
  let some sorts := replay.arraySorts
    | throw (IO.userError "supplied sort observations disappeared during decoding")
  unless replay.random.toList == [0x3fe0000000000000, 0, 0x3fe0000000000000] &&
      replay.format? 0x3fe0000000000000 36 == some "0.i" &&
      replay.now == #[123, 123, 124] &&
      (sorts[0]?.map (·.order)) == some [1, 0] do
    throw (IO.userError "startup inputs did not survive decoding in order")
  for invalid in [input ["3ff0000000000000"], input ["000000000000000g"], input ["00000000"],
      input [] [("rootId", .str "app")], -- Only a full Window deployment configures the page.
      input [] [("numberFormatting", toJson [spelling half "0.i", spelling half "0.j"])],
      input [] [("numberFormatting", toJson [spelling half "0.i" 37])],
      input [] [("now", toJson [8640000000000001])]] do
    if (StartupReplay.parse invalid).isOk then throw (IO.userError s!"accepted invalid startup inputs: {invalid.compress}")

end
