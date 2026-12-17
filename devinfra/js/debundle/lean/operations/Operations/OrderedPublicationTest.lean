module

import Operations.OrderedPublication
import EsmSplit.CoreJS.Machine
import NativeJs.Input

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def readPublic (lookup : Name → Option Addr) (name : Name) : M World.probe Val := do
  let some addr := lookup name | unknown s!"missing export {name}"
  readCell addr

/-- Hold the callback across a throw. The next call must return the very
object thrown by the first call. Read the mutable binding by its alias. -/
private def twice (lookup : Name → Option Addr) : M World.probe (List Val) := do
  let bump ← readPublic lookup "bump"
  let .error token ← attempt (Machine.call 64 bump .undef [.bool true]) | unknown "expected a throw"
  let first ← readPublic lookup "now"
  let again ← Machine.call 64 bump .undef [.bool false]
  unless token == again && (token matches .obj _) do unknown "lost token identity"
  return [first, ← readPublic lookup "now"]

private def repeatedCalls : IO Unit := do
  let entry := "entry.mjs"
  let provider := "counter.mjs"
  let parse := fun (input : GraphInput) name source => do
    let parsed ← NativeJs.resolveSource source
    input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (parse {} entry
    "import { bump, live, stable } from './counter.mjs'; export { bump, live as now, stable };")
  let input ← IO.ofExcept (parse input provider
    ("const token = {}; export let live = 0; export const stable = 0; " ++
     "export function bump(fail) { live += 1; if (fail) throw token; return token; }"))
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let move := Operation.move ⟨provider, "token.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((initial.apply move []).mapError (·.reason))
  let .isTrue ordered := (inferInstance : Decidable ((state.layout.proof matches .ordered _) = true))
    | throw (IO.userError "expected an ordered client graph")
  let before ← IO.ofExcept (checkLink state.installed)
  match found : state.before.modules.find? (·.name == entry) with
  | none => throw (IO.userError "missing public entry")
  | some m =>
    match resolved : EntryExports.resolve m.name before.linked with
    | .error why => throw (IO.userError why)
    | .ok names =>
      let .isTrue unique := (inferInstance : Decidable (names.map Prod.fst).Nodup)
        | throw (IO.userError "ambiguous public names")
      have transfer := GraphState.orderedClient ordered (before := before)
        (List.mem_of_find?_eq_some found) resolved unique Machine.call 64 twice
      let run := fun p => runPublicClient p m.name [] Machine.call 64 twice
      match done : run state.installed with
      | .ok outcome final =>
        have _candidate := (transfer outcome final).mp done
        unless outcome matches .ok [.num 1, .num 2] do throw (IO.userError "wrong client reads")
      | _ => throw (IO.userError "client stopped")
      let .ok (.ok [.num 1, .num 2]) _ := run state.layout.installed
        | throw (IO.userError "client lost a live binding or object identity")
      -- Both copies of the malformed namespace have the same rows. Which
      -- cell answers to "now" depends on whether the duplicate comes first.
      let ambiguous := fun (first : Bool) => { state.layout.installed with modules := state.layout.installed.modules.map fun mod =>
        if mod.name != entry then mod else
          let extra := [("now", "stable")]
          { mod with exports := if first then extra ++ mod.exports else mod.exports ++ extra } }
      let some a := exports World.probe (ambiguous true) | throw (IO.userError "missing first table")
      let some b := exports World.probe (ambiguous false) | throw (IO.userError "missing second table")
      unless decide (a.Perm b) && !decide (a.map Prod.fst).Nodup do throw (IO.userError "wrong control")
      let .ok (.ok [.num 0, .num 0]) _ := run (ambiguous true) | throw (IO.userError "expected stale reads")
      let .ok (.ok [.num 1, .num 2]) _ := run (ambiguous false) | throw (IO.userError "expected live reads")

/-- The original startup returns. A later choice of dispatch can throw
after the initializer's callee writes an export and before its result is set. -/
private def dispatch (raises : Bool) (fuel : Nat) : Call World.probe := fun callee receiver args => do
  let result ← Machine.call fuel callee receiver args
  modifyState fun s => { s with out := s.out.push "called" }
  if raises then throwVal result else pure result

private def run (raises : Bool) (p : Program) :=
  attempt (link p >>= fun ms => DirectCallSchedule.run (dispatch raises) 64 (unitsOf ms))
    (initialState World.probe p.regions [])

private def checkCells {w : World} (names : EntryExports.Bindings) (p : Program)
    (s : State w) (raises : Bool) : IO Unit := do
  let some cells := exports w p | throw (IO.userError "missing exports")
  for (name, expected) in [("live", some (.num 4 : Val)),
      ("result", if raises then none else some (.num 4)),
      ("done", if raises then none else some (.num 1))] do
    let some addr := names.lookup name | throw (IO.userError s!"missing source export {name}")
    unless cells.lookup name == some addr do throw (IO.userError s!"changed export address for {name}")
    let some cell := s.cellAt addr | throw (IO.userError s!"missing cell {name}")
    unless cell.value == expected do throw (IO.userError s!"wrong initialization or value of {name}")

def main : IO Unit := do
  repeatedCalls
  let entry := "entry.mjs"
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("const seed = 3; export let live = seed; function start() { live += 1; return live; } " ++
     "export const result = start(); export const done = 1;"))
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let op := Operation.move ⟨entry, "worker.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((initial.apply op []).mapError (·.reason))
  let .isTrue ordered := (inferInstance : Decidable ((state.layout.proof matches .ordered _) = true))
    | throw (IO.userError "expected an ordered layout")
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match accepted : state.checkDeploymentStartup deployment with
  | .error why => throw (IO.userError why)
  | .ok startup =>
    let before ← IO.ofExcept (checkLink state.installed)
    match found : state.before.modules.find? (·.name == entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name before.linked with
      | .error why => throw (IO.userError why)
      | .ok names =>
        -- Exercise eligibility with the checked raw program as the decode.
        have verified := startup.readback (actual := .ok state.checked.program) rfl
        have observations := (GraphState.orderedPublication accepted verified ordered).2.2 before original
          (List.mem_of_find?_eq_some found) names resolved
        -- Normal startup leaves both cells holding 4. A later throw distinguishes them.
        if names.lookup "live" == names.lookup "result" then throw (IO.userError "aliased live and result")
        let world := (HostPromise.premisesFor state.promises).startupWorld deployment.world
        for p in [state.installed, startup.candidate] do
          let .ok () final := Machine.runProgram world state.startupDisplay referenceFuel p
            | throw (IO.userError "machine startup did not complete")
          checkCells names p final false
        for raises in [false, true] do
          match done : run raises state.installed with
          | .ok outcome final =>
            have _transfer : ∃ exported, names.Perm exported ∧
                PublicEnding state.layout.installed exported [] (dispatch raises) 64 outcome final.out final.world
                  (fun a => readCell a final) := by
              obtain ⟨_, exported, _, perm, same⟩ := observations
              exact ⟨exported, perm, (same _ _ _ _ _ _).mp ⟨final, done, rfl, rfl, fun _ _ => rfl⟩⟩
            for p in [state.installed, startup.candidate] do
              let .ok exit s := run raises p | throw (IO.userError "unexpected stop")
              unless s.out == #["called"] && (if raises then exit matches .error (.num 4) else exit matches .ok ()) do
                throw (IO.userError "wrong effects or exit")
              checkCells names p s raises
          | _ => throw (IO.userError "missing original ending")

end
