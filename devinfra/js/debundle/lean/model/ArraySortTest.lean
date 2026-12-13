module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def pinnedKeys : List String := ["\uE000", "𐀀", "a"]

private def pinnedKeyUnits : List (List Nat) := [[0xe000], [0xd800, 0xdc00], [0x61]]

private def sortWorld (keys : List (List Nat)) (order : List Nat) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host "Array.prototype.sort" receiver [comparator] false, state =>
      (.prim (.replayArraySort "rank" keys order) [receiver, comparator], state)
    | .host "Array.prototype.sort" _ _ false, state =>
      (.unknown "Array.sort has no supported observation", state)
    | .value value, state => (.done value, state)
    | _, state => (.unknown "unexpected opaque call", state)

private def comparator : Expr :=
  .func (.mk (.fixed "compare") .arrow false ["left", "right"]
    [.ret (.cond
      (.binary .gt (.get (.var "left") (.str "rank")) (.get (.var "right") (.str "rank")))
      (.num 1) (.unary .neg (.num 1)))])

private def unsupportedComparator : Expr :=
  .func (.mk (.fixed "compare") .arrow false ["left", "right"] [.ret (.num 0)])

private def arrayExpr (values : List String) : Expr :=
  .arr (values.map fun value => .obj [.init (.str "rank") (.str (JSString.text value))])

private def sortScenario (keys : List (List Nat)) (order : List Nat) (values : List String)
    (compare : Expr) (hole : Bool) : M (sortWorld keys order) (List String) := do
  let env : Env := ⟨[], .undef, none⟩
  let receiver ← evalExpr 1000 env (arrayExpr values)
  if hole then discard (deleteProp receiver (.str "1"))
  let fn ← evalExpr 1000 env compare
  let method ← getProp (callFn 1000) receiver (.str "sort")
  let result ← callFn 1000 method receiver [fn]
  unless result == receiver do unknown "Array.sort did not return the input receiver"
  (List.range values.length).mapM fun index => do
    let item ← getProp (callFn 1000) result (.str (toString index))
    let rank ← getProp (callFn 1000) item (.str "rank")
    match rank with
    | .str value =>
      match value.toString? with
      | some value => pure value
      | none => unknown "Array.sort returned an ill-formed string key"
    | _ => unknown "Array.sort returned a non-string key"

private def runSort (keys : List (List Nat)) (order : List Nat) (values : List String)
    (compare : Expr) (hole : Bool := false) : Res (sortWorld keys order) (List String) :=
  sortScenario keys order values compare hole (initialState (sortWorld keys order) 1 [])

private def expectUnknown (result : Res w α) (needle : String) : IO Unit := do
  match result with
  | .unknown (.model reason) _ =>
    unless (reason.splitOn needle).length > 1 do
      throw (IO.userError s!"expected refusal containing {needle}, got {reason}")
  | .unknown (.world reason) _ =>
    unless (reason.splitOn needle).length > 1 do
      throw (IO.userError s!"expected refusal containing {needle}, got {reason}")
  | _ => throw (IO.userError s!"expected Array.sort replay to refuse {needle}")

private def checkFallbacks (order : List Nat) : IO Unit := do
  expectUnknown (runSort pinnedKeyUnits order pinnedKeys unsupportedComparator) "pure two-parameter"
  expectUnknown (runSort pinnedKeyUnits [0, 1, 2] pinnedKeys comparator) "ascending UTF-16 permutation"
  expectUnknown (runSort pinnedKeyUnits order pinnedKeys comparator true) "dense array"
  let repeated := [pinnedKeys[0]!, pinnedKeys[0]!, pinnedKeys[2]!]
  let repeatedUnits := [pinnedKeyUnits[0]!, pinnedKeyUnits[0]!, pinnedKeyUnits[2]!]
  expectUnknown (runSort repeatedUnits order repeated comparator) "comparison keys are repeated"

private def parseOrder (input : String) : Except String (List Nat) := do
  let parts := input.trimAscii.toString.splitOn ","
  if parts == [""] then throw "missing native Array.sort permutation"
  parts.mapM fun part =>
    match part.toNat? with
    | some value => pure value
    | none => throw s!"invalid native sort index {part}"

def main : IO Unit := do
  let input ← (← IO.getStdin).readToEnd
  let order ← IO.ofExcept (parseOrder input)
  checkFallbacks order
  match runSort pinnedKeyUnits order pinnedKeys comparator with
  | .ok values _ =>
    IO.println "true"
    for value in values do IO.println value
  | .unknown reason _ => throw (IO.userError s!"Array.sort replay: {reason.message}")
  | .throw _ _ => throw (IO.userError "Array.sort replay unexpectedly threw")
  | .fuel => throw (IO.userError "Array.sort replay exhausted fuel")
  | .violated promise => throw (IO.userError s!"Array.sort replay violated {promise}")

end
