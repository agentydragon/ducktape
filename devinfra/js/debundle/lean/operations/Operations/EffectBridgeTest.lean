module

import Operations.MachineExchange

public section

open CoreJS EsmSplit EsmSplit.Approaches.Operations

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw <| IO.userError why

private def row (x : String) (reads : List String := []) : UnitSummary :=
  { src := "", defs := [x], eager := reads }

def main : IO Unit := do
  let p := Program.single [
    .decl .const "source" (.obj []),
    .decl .const "left" (.var "source"),
    .decl .let_ "right" (.var "source"),
    .decl .const "flag" (.bool true)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "link"
  let [source, left, right, flag] := unitsOf linked | throw <| IO.userError "schedule"
  let first := row "source"
  let l := row "left" ["source"]
  let r := row "right" ["source"]
  let f := row "flag"
  let rows := [first, l, r, f]
  let before := [source, left, right, flag]
  let after := [source, flag, right, left]
  let accepts := fun table =>
    (MachineExchange.checkFootprintSchedule? table before after 40 s).isSome
  require (accepts rows) "two aliases may read the same object"
  require (MachineExchange.checkSchedule? before after 40 s).isSome "inferred schedule"
  require (!accepts [first, row "left", r, f]) "missing alias read"
  require (!accepts [first, {l with hoisted := true}, r, f]) "spurious hoisting"
  require (!accepts [first, l, r, row "other"]) "wrong destination"
  require (!accepts [first, l, {r with deps := ["flag"]}, f]) "indirect dependency"
  require (!accepts [first, l, {r with effect := true}, {f with effect := true}]) "world order"
  require (!accepts [first, l, r]) "missing row"
  let .ok () reached := Machine.runUnits true 48 [source] s | throw <| IO.userError "prefix"
  let .ok () done := Machine.runUnits true 48 after s | throw <| IO.userError "reordered run"
  let some src := source.env.vars.lookup "source" | throw <| IO.userError "source address"
  let some (.obj ref) := (done.cellAt src).bind Binding.value | throw <| IO.userError "source object"
  for x in ["left", "right"] do
    let some a := source.env.vars.lookup x | throw <| IO.userError x
    require ((done.cellAt a).bind Binding.value == some (.obj ref)) "object identity"
  require (MachineExchange.checkFootprintSchedule? rows [left, flag] [flag, left] 40 s).isNone
    "TDZ read before prefix"
  let .throw _ _ := Machine.runUnits true 48 [left, flag] s | throw <| IO.userError "expected TDZ"
  -- Different spellings can denote the same imported cell. Rebinding flag
  -- to source would make the reordered alias observe a Boolean instead.
  let shadow : LinkedUnit := (flag.id, flag.stmt,
    {flag.env with vars := ("flag", src) :: flag.env.vars})
  require (!UnitSummaries.conflict rows 1 3) "counterexample must pass name test"
  require (MachineExchange.checkFootprintSchedule? rows [left, shadow] [shadow, left] 40 reached).isNone
    "aliased write"
  let .ok () changed := Machine.runUnits true 48 [shadow, left] reached
    | throw <| IO.userError "counterexample run"
  let some dest := left.env.vars.lookup "left" | throw <| IO.userError "alias address"
  require ((changed.cellAt dest).bind Binding.value == some (.bool true)) "counterexample lost"
