module

import Checker.Machine.Outer.TerminalExport
import EsmSplit.CoreJS.Equivalence.StateMatch
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink Debundle.Checker

/-- Intercept just invoke(update). Run the actual JS callback with the
remaining budget so its assignment precedes either kind of reply. -/
private def reenter (site : TerminalCall) (raises : Bool) (fuel : Nat) : Call World.probe :=
  fun callee this args => do
    unless callee == site.callee && this == .undef && args == [site.argument] do
      unknown "wrong request"
    unless fuel == 90 do unknown "wrong dispatch budget"
    Machine.call fuel site.argument .undef [.bool raises]

private def exercise (p : Program) (site : TerminalCall) (live : Addr) (start : State World.probe)
    (raises : Bool) : IO Unit := do
  let some cells := exports World.probe p | throw (IO.userError "missing exports")
  unless cells.lookup "result" == some site.result && cells.lookup "live" == some live do
    throw (IO.userError "changed published cell")
  let run := MachineOuter.linkedRun p [] (reenter site raises)
  let .unknown (.model "wrong dispatch budget") early := run 99
    | throw (IO.userError "one tick less did not reach the budget check")
  unless (StateMatch.probe start early).isSome do throw (IO.userError "changed state before dispatch")
  let expected := Machine.call 90 site.argument .undef [.bool raises] start
  let done ← match raises, expected, run 100 with
    | false, .ok (.num 7) t, .ok () s => do
      unless (StateMatch.probe {t.assign site.result (.num 7) with region := 0} s).isSome &&
          s.cellAt site.result == some ⟨some (.num 7), false⟩ do
        throw (IO.userError "did not bind in the callback's successor state")
      pure s
    | true, .throw (.num 42) t, .throw (.num 42) s => do
      unless (StateMatch.probe t s).isSome && s.region == site.id + 1 &&
          s.cellAt site.result == some ⟨none, false⟩ do
        throw (IO.userError "resumed the declaration after a throw")
      pure s
    | _, _, _ => throw (IO.userError "unexpected callback outcome")
  unless (done.cellAt live).bind (·.value) == some (.num 11) do
    throw (IO.userError "lost the write to the live export")

public def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "export var live; function invoke(fn) { return fn(false); } function update(fail) { live = 11; if (fail) throw 42; return 7; } export const result = invoke(update);")
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let original ← IO.ofExcept graph.originalLink
  let ops := [Operation.batch [{ source := graph.entry, target := "functions.mjs", units := [0, 1, 2], importOrder := .declared [] }] [(graph.entry, ["functions.mjs"])] .preserve,
    .batch [{ source := graph.entry, target := "call.mjs", units := [3], importOrder := .declared ["functions.mjs"] }] [(graph.entry, ["functions.mjs", "call.mjs"])] .preserve]
  match accepted : applyAll (·.apply · []) graph ops,
      resolved : EntryExports.resolve graph.installed.entry original.link.linked with
  | .error why, _ => throw (IO.userError (toString why))
  | .ok moved, .ok cells =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "missing ordered evidence")
    let some ⟨site, checked⟩ := (terminalCall? original.link).attach
      | throw (IO.userError "expected one lexical call")
    let .isTrue exported := (inferInstance : Decidable (("result", site.result) ∈ cells))
      | throw (IO.userError "result is not exported")
    let some live := cells.lookup "live" | throw (IO.userError "missing live binding")
    let start := {original.link.ready with region := site.id + 1}
    unless (start.cellAt live).bind (·.value) == some .undef do throw (IO.userError "expected hoisted var")
    for raises in [false, true] do
      have _both := GraphState.applyAll_outerTerminalExport accepted ordered checked resolved exported []
        (reenter site raises) 85
      exercise graph.installed site live start raises
      exercise moved.layout.installed site live start raises
  | _, .error why => throw (IO.userError why)
