module

import Operations.OrderedPublication
import EsmSplit.CoreJS.Machine
import NativeJs.Input

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- The original startup returns. A later choice of dispatch can throw
after the initializer's callee writes an export and before its result is set. -/
private def dispatch (raises : Bool) (fuel : Nat) : Call World.probe := fun callee receiver args => do
  let result ← Machine.call true fuel callee receiver args
  modifyState fun s => { s with out := s.out.push "called" }
  if raises then throwVal result else pure result

private def run (raises : Bool) (p : Program) :=
  attempt (link p >>= fun ms => DirectCallSchedule.run (dispatch raises) 64 (unitsOf ms))
    (initialState World.probe p.regions [])

def main : IO Unit := do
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
              let some cells := exports World.probe p | throw (IO.userError "missing exports")
              for (name, expected) in [("live", some (.num 4 : Val)),
                  ("result", if raises then none else some (.num 4)),
                  ("done", if raises then none else some (.num 1))] do
                let some cell := cells.lookup name >>= s.cellAt | throw (IO.userError s!"missing cell {name}")
                unless cell.value == expected do
                  throw (IO.userError s!"wrong initialization or value of {name}")
          | _ => throw (IO.userError "missing original ending")

end
