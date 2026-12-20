module

import Operations.Machine.Prefix
import Operations.Reference

open EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

private def denseAdmission : IO Unit := do
  let table := Stmt.decl .const "table" (.arr [.str "entry"])
  let copy := Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")])
  let select (units : List Stmt) (ps : List HostPromise) (base : World) : IO (List (Nat × String) × Bool) := do
    let link ← IO.ofExcept (checkLink (Program.single units))
    let selected := ReferenceRun.select link ps base
    return (selected.1.sealed, selected.2.isOk)
  let ps := [HostPromise.nativeArrayIteration]
  let closed := [table, .expr (.str "ignored"), .expr (.num 7), .expr (.arr [.str "unused"]), copy]
  let (sealed, ok) ← select closed ps World.probe
  unless ok && [arrayProto, arrayIteratorProto].all (fun a =>
      sealed.lookup a.index == some "native-array-iteration") do
    throw (IO.userError "expected both native iterator seals")
  let spread := Expr.spreadArg (.var "table")
  let empty := Stmt.decl .const "table" (.arr [])
  let wide := Stmt.decl .const "table" (.arr [.str "a", .str "b", .str "c"])
  let combined := Stmt.decl .const "combined" (.arr [spread, spread])
  for units in [[empty, copy, .decl .const "again" (.arr [spread])],
      [wide, combined, .decl .const "again" (.arr [.spreadArg (.var "combined")])]] do
    let link ← IO.ofExcept (checkLink (Program.single units))
    discard <| IO.ofExcept (ReferenceRun.of link ps World.probe).certificate
  let link ← IO.ofExcept (checkLink (Program.single closed))
  let [baseUnit, text, number, discarded, spreadUnit] := unitsOf link.linked
    | throw (IO.userError "unexpected closed schedule")
  let swapped := [baseUnit, number, text, discarded, spreadUnit]
  unless (MachinePrefix.compare? link.ready (unitsOf link.linked) swapped).isSome do
    throw (IO.userError "expected equal spread schedules at every fuel")
  -- Discarding a string preserves the state but still requires fuel.
  let ready := {link.ready with region := 0}
  if (MachinePrefix.compare? ready [] [text]).isSome then
    throw (IO.userError "accepted different exhaustion thresholds")
  let retained := ReferenceRun.ofWithExecution link ps World.probe
  discard <| IO.ofExcept retained.run.certificate
  let .covered := retained.run.coverage [baseUnit.id, spreadUnit.id]
    | throw (IO.userError "lost coverage in the sealed spread world")
  unless retained.startupExecution.isNone do
    throw (IO.userError "reused a dense-spread execution in the unsealed startup world")
  let (ordinary, _) ← select closed [] World.probe
  unless ordinary.isEmpty do throw (IO.userError "unrequested iterator seals")
  let busy := {World.probe with sealed := [(arrayProto.index, "existing")]}
  let (kept, accepted) ← select closed ps busy
  if accepted || kept != busy.sealed then throw (IO.userError "reused or overwrote a conflicting seal")
  for units in [[table], [copy, table], [.decl .const "table" (.str "scalar"), copy],
      [table, .expr (.arr [.spreadArg (.var "table")])],
      [table, .decl .const "alias" (.var "table"), copy],
      [table, .expr (.get (.var "table") (.str "length")), copy],
      [table, .decl .const "other" (.bool true), copy]] do
    let (seals, admitted) ← select units ps World.probe
    if admitted || !seals.isEmpty then throw (IO.userError "unexpected dense admission")

/-- A queued reaction can stop after the selected unit completed.
The same coverage claim must fail for a missing unit. -/
private def drainCoverage : IO Unit := do
  let p := Program.single [.expr (.call (.func (.mk (.fixed "read") .asyncFn false [] [
    .expr (.prim .awaitValue [.null]), .expr (.prim (.globalRef "hook") [])])) [])]
  let link ← IO.ofExcept (checkLink p)
  let [unit] := unitsOf link.linked | throw (IO.userError "expected one scheduled unit")
  let run := ReferenceRun.of link [] World.probe
  let .drain (.unknown (.unansweredHostRef (.binding "hook"))) := run.ending
    | throw (IO.userError "expected a stopped reaction")
  if run.certificate.isOk then throw (IO.userError "certified a stopped drain")
  let .unknown := run.coverage [unit.id, unit.id + 1]
    | throw (IO.userError "claimed coverage for an absent unit")
  match covered : run.coverage [unit.id] with
  | .covered =>
    have _completed := ((ReferenceRun.covered_iff link [] World.probe [] [unit.id]).mp covered).2.2
    pure ()
  | _ => throw (IO.userError "lost the completed unit before the drain")

public def main : IO Unit := do
  denseAdmission
  drainCoverage
  let positions := Std.HashMap.ofList [(7, 0), (12, 1), (20, 2)]
  let check (ending : Ending) (ids : List Nat) (expected : String) : IO Unit := do
    let actual := (Coverage.classify ending positions ids).label
    unless actual == expected do
      throw (IO.userError s!"coverage for {ids}: expected {expected}, got {actual}")
  for ending in [Ending.stopped .fuel 12 1, Ending.threw 12 1] do
    check ending [7] "before-stop"
    check ending [12, 20] "after-stop"
    check ending [7, 12] "straddles-stop"
    check ending [7, 99] "unknown"
    check ending [99] "unknown"
    check ending [] "not-applicable"
  check .normal [7, 99] "unknown"
  check .normal [7] "covered"
  check .budget [7] "unknown"
