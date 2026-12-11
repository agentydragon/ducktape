module

public import EsmSplit.CoreJS.World
public import Lean.Data.Json

public section

namespace CoreJS.DateNow

/-- Ordered nonnegative millisecond timestamps in the ECMAScript date range. -/
def parse (json : Lean.Json) : Except String (Array Nat) := do
  let times ← (← json.getArr?).mapM Lean.Json.getNat?
  unless times.all (· ≤ 8640000000000000) do throw "Date.now outside the supported ECMAScript date range"
  return times

/-- Replay one call and advance the cursor if the sequence contains a timestamp. -/
def step (times : Array Nat) (consumed : Nat) : Request × Nat :=
  match times[consumed]? with
  | some ms => (.done (.prim (.num (Float.ofNat ms))), consumed + 1)
  | none => (.unknown "Date.now exhausted the deployment input", consumed)

end CoreJS.DateNow

end
