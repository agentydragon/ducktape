module

import EsmSplit.CoreJS.Machine.MachineHiddenRegion

open CoreJS

/-- The same environment is in scope throughout, but only the suffix
reads the hidden cell. The first write must survive either throw. -/
private def exercise (early : Bool) : IO Unit := do
  let hidden : Addr := ⟨1, 0⟩
  let visible : Addr := ⟨2, 0⟩
  let env : Env := { vars := [("secret", hidden), ("seen", visible)], this := .undef }
  let s := { initialState World.probe 4 [] with
    cells := #[#[], #[⟨some (.num 0), true⟩], #[⟨some (.bool false), true⟩], #[], #[]] }
  let restored : Array Binding := #[⟨some (.num 9), true⟩]
  let pre : List LinkedUnit :=
    [(1, .expr (.assign (.var "seen") (.bool true)), env),
     (2, if early then .throw (.num 7) else .expr (.num 7), env)]
  let suffix : List LinkedUnit := [(3, .throw (.var "secret"), env)]
  let full := Machine.runUnits 32 (pre ++ suffix) (s.put 1 #[] restored)
  let resumed := ((Machine.runUnits 32 pre s).put 1 #[] restored).bindM
    (fun _ => Machine.runUnits 32 suffix)
  for result in [full, resumed] do
    let .throw (.num value) t := result | throw (IO.userError "lost throw")
    unless value == (if early then 7 else 9) && t.region == (if early then 3 else 4) do
      throw (IO.userError "wrong observer or reset the region on throw")
    unless t.cellAt visible == some ⟨some (.bool true), true⟩ &&
        t.cellAt hidden == some ⟨some (.num 9), true⟩ do
      throw (IO.userError "lost the visible write or the restored binding")
  let .throw (.num 0) _ := Machine.runUnits 32 suffix s
    | throw (IO.userError "the observer did not distinguish the original binding")

public def main : IO Unit := do
  exercise false
  exercise true
