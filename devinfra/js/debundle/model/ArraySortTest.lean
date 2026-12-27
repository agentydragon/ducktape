module

import ModelMachineExpr

public section

open CoreJS

private def pinnedKeys : List String := ["\uE000", "𐀀", "a"]

private def pinnedKeyUnits : List (List Nat) := [[0xe000], [0xd800, 0xdc00], [0x61]]

private def sortWorld (keys : List (List Nat)) (order : List Nat) (available : Bool := true) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host (.intrinsic .«%Array.prototype.sort%») receiver [comparator] false, state =>
      ((if available then .arraySortReplay ⟨"rank", keys, order⟩ receiver comparator
        else .unknown "Array.sort observation exhausted"), state)
    | .host (.intrinsic .«%Array.prototype.sort%») _ _ false, state =>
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
    (compare : Expr) (hole : Bool) (available : Bool := true) : M (sortWorld keys order available) (List String) := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 1000 env
  let call := Machine.call 1000
  let receiver ← eval (arrayExpr values)
  if hole then discard (deleteProp receiver (.str "1"))
  let fn ← eval compare
  let method ← getProp call receiver (.str "sort")
  let result ← call method receiver [fn]
  unless result == receiver do unknown "Array.sort did not return the input receiver"
  (List.range values.length).mapM fun index => do
    let item ← getProp call result (.str (toString index))
    let rank ← getProp call item (.str "rank")
    match rank with
    | .str value =>
      match value.toString? with
      | some value => pure value
      | none => unknown "Array.sort returned an ill-formed string key"
    | _ => unknown "Array.sort returned a non-string key"

private def runSort (keys : List (List Nat)) (order : List Nat) (values : List String)
    (compare : Expr) (hole : Bool := false) (available : Bool := true) : Res (sortWorld keys order available) (List String) :=
  sortScenario keys order values compare hole available (initialState (sortWorld keys order available) 1 [])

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
  expectUnknown (runSort pinnedKeyUnits [0, 0, 2] pinnedKeys comparator) "ascending UTF-16 permutation"
  expectUnknown (runSort pinnedKeyUnits [0, 1, 9] pinnedKeys comparator) "ascending UTF-16 permutation"
  expectUnknown (runSort pinnedKeyUnits order pinnedKeys comparator true) "dense array"
  expectUnknown (runSort [[0x61], [0x62], [0x63]] order pinnedKeys comparator) "input keys differ"
  expectUnknown (runSort pinnedKeyUnits order pinnedKeys comparator false false) "observation exhausted"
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
