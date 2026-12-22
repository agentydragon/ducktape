module

import Operations.Machine.DenseSpread
import Operations.Machine.Exchange

open CoreJS EsmSplit.Approaches.Operations

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def checkCopy (u : LinkedUnit) (name : Name) (s : State World.probe)
    (expected : List Val) : IO Unit := do
  let .ok (.obj addr) _ := readVar u.env name s | throw (IO.userError "missing copy")
  require (addr == ⟨u.id+1, 0⟩) "allocation followed position instead of unit identity"
  let .ok vs _ := iteratorValues 32 (Machine.call 32) (.obj addr) s
    | throw (IO.userError "copy is not iterable")
  require (vs == expected) "wrong spread values"

private def checkMember : IO Unit := do
  let audio := Expr.get (.var "settings") (.str "audio")
  let p := Program.single [
    .decl .const "settings" (.obj [.init (.str "audio") (.obj [.init (.str "extension") (.str "before")])]),
    .expr (.arr [.str "retained"]),
    .decl .const "formats" (.arr [.str "mp3", .get audio (.str "extension")])]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "settings link")
  let [base, keep, copy] := unitsOf linked | throw (IO.userError "settings schedule")
  let write : LinkedUnit := (keep.id,
    .expr (.arr [.assign (.member audio (.str "extension")) (.str "after")]), keep.env)
  for (peer, allowed, expected) in [(keep, true, "before"), (write, false, "after")] do
    let before := [base, peer, copy]
    let after := [base, copy, peer]
    require ((MachineExchange.checkSchedule? before after 64 ready).isSome == allowed)
      "wrong own-data exchange"
    let .ok () late := Machine.runUnits 72 before ready | throw (IO.userError "late read")
    let .ok () early := Machine.runUnits 72 after ready | throw (IO.userError "early read")
    checkCopy copy "formats" late [.str "mp3", .str expected]
    checkCopy copy "formats" early [.str "mp3", .str "before"]

public def main : IO Unit := do
  checkMember
  let p := Program.single [
    .decl .const "first" (.arr (List.replicate 5 (.str "a"))),
    .decl .const "second" (.arr (List.replicate 10 (.str "b"))),
    .decl .const "empty" (.arr []),
    .decl .const "alias" (.var "first"),
    .decl .const "marker" (.str ":"),
    .expr (.arr [.str "retained"]),
    .decl .const "combined" (.arr [.spreadArg (.var "first"), .spreadArg (.var "second")]),
    .decl .const "prefixed" (.arr [.str "date:", .spreadArg (.var "first")]),
    .decl .const "copy" (.arr [.spreadArg (.var "empty")])]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link")
  let [a, b, empty, alias, marker, keep, combined, prefixed, copy] := unitsOf linked
    | throw (IO.userError "schedule")
  let producers := [a, b, empty, alias]
  let before := unitsOf linked
  let after := producers ++ [combined, prefixed, copy, marker, keep]
  let first := List.replicate 5 (Val.str "a")
  let second := List.replicate 10 (Val.str "b")
  for (us, vs) in [(before, after), (after, before)] do
    require (MachineExchange.checkSchedule? us vs 64 ready).isSome "direct spread schedule"
    let .ok () done := Machine.runUnits 72 us ready | throw (IO.userError "spread run")
    require (done.objAt ⟨keep.id+1, 0⟩).isSome "discarded array allocation"
    checkCopy combined "combined" done (first ++ second)
    checkCopy prefixed "prefixed" done (.str "date:" :: first)
    checkCopy copy "copy" done []

  let .ok () reached := Machine.runUnits 72 producers ready | throw (IO.userError "prefix")
  let closed := [a, b, empty, marker, keep, combined, prefixed, copy]
  require (MachineDenseSpread.closedSpread closed) "missed a dense table"
  require (!MachineDenseSpread.closedSpread before) "admitted a separate alias declaration"
  require (!MachineDenseSpread.closedSpread [a, b, keep]) "no spread declaration"
  -- Check both sides of each absolute cutoff. The long second iterator
  -- outlasts the frames; the empty spread and discarded literal do not.
  for (u, cutoff) in [(empty, 6), (keep, 10), (copy, 10), (prefixed, 14), (combined, 19)] do
    let some budget := MachineDenseSpread.arrayBudget? reached u
      | throw (IO.userError "missing linked array budget")
    require (budget.threshold == cutoff) "wrong array cutoff"
    let .fuel := Machine.runUnits (cutoff-1) [u] reached | throw (IO.userError "early completion")
    let .ok () _ := Machine.runUnits cutoff [u] reached | throw (IO.userError "late completion")
  require (MachineDenseSpread.arrayBudget? ready combined).isNone "budget with uninitialized input"
  let us := [keep, combined]
  let vs := [combined, keep]
  -- The second spread needs ten values and one final iterator step.
  require (MachineExchange.checkSchedule? us vs 11 reached).isSome "iterator boundary"
  require (MachineExchange.checkSchedule? us vs 10 reached).isNone "exhausted iterator"
  let .ok () _ := Machine.runUnits 19 vs reached | throw (IO.userError "expected completion")
  let .fuel := Machine.runUnits 18 vs reached | throw (IO.userError "expected fuel")
  require (MachineExchange.checkSchedule? us vs 64 ready).isNone "uninitialized operand"
  require (MachineExchange.checkFootprintSchedule? [] us vs 64 reached).isNone "missing summaries"

  let .ok (.obj addr) _ := readVar a.env "first" reached | throw (IO.userError "source")
  let iterator := Val.symbol (.wellKnown .iterator)
  for (target, key) in [(addr, iterator), (arrayProto, iterator), (arrayIteratorProto, .str "next")] do
    let .ok () changed := setProp (Machine.call 32) (.obj target) key .undef reached
      | throw (IO.userError "iterator mutation")
    require (MachineExchange.checkSchedule? us vs 64 changed).isNone "stale iterator descriptors"
    require (MachineDenseSpread.arrayBudget? changed combined).isNone "stale iterator budget"

  let .ok () accessor := defineOwn addr (.str "0") {get := some .undef} reached
    | throw (IO.userError "index mutation")
  require (MachineExchange.checkSchedule? us vs 64 accessor).isNone "indexed accessor"

  -- The alias cell and its referent live in different regions. Neither
  -- region may be replaced by the discarded allocation.
  let viaAlias : LinkedUnit := (combined.id,
    .decl .const "combined" (.arr [.spreadArg (.var "alias")]), combined.env)
  let accepts := fun peer =>
    (MachineExchange.checkSchedule? [peer, viaAlias] [viaAlias, peer] 64 reached).isSome
  require (accepts keep) "independent allocation across alias"
  for owner in [alias, a] do
    require (!accepts (owner.id, keep.stmt, keep.env)) "overlapping cell or array region"

  let write : LinkedUnit := (keep.id,
    .expr (.assign (.member (.var "alias") (.str "0")) (.str "changed")), keep.env)
  let early := [combined, write]
  let late := [write, combined]
  require (MachineExchange.checkSchedule? late early 64 reached).isNone "crossed aliased write"
  let .ok () old := Machine.runUnits 72 early reached | throw (IO.userError "early copy")
  let .ok () new := Machine.runUnits 72 late reached | throw (IO.userError "late copy")
  checkCopy combined "combined" old (first ++ second)
  checkCopy combined "combined" new (.str "changed" :: first.tail ++ second)
