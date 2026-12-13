module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.WindowGuard

@[expose] public section

namespace CoreJS.HostBranch

open WindowGuard

def guardStmt := WindowGuard.stmt "x" "present"
def result := Stmt.decl .const "result" (probe "y")
def names := [("result", "result")]

def original : Program := ⟨"entry.mjs", [
  ⟨"entry.mjs", [], [(0, guardStmt), (1, result)], names⟩]⟩

def splitGuard : Program := ⟨"entry.mjs", [
  ⟨"entry.mjs", [⟨"guard.mjs", []⟩], [(1, result)], names⟩,
  ⟨"guard.mjs", [], [(0, guardStmt)], []⟩]⟩

variable {W : World}

def entryEnv : Env := { vars := [("result", ⟨2, 0⟩)], this := .undef }

def ready (W : World) (display : Display) : State W :=
  { initialState W 2 display with cells := #[#[], #[], #[⟨none, false⟩]] }

def schedule (env : Env) : List LinkedUnit :=
  [(0, guardStmt, env), (1, result, entryEnv)]

theorem allocated (display : Display) :
    declareTops [(0, guardStmt), (1, result)] (initialState W 2 display) =
      .ok [(0, []), (1, entryEnv.vars)] (ready W display) := by
  rfl

theorem linked_schedule (display : Display) (p : Program) (env : Env)
    (tops : p.tops = [(0, guardStmt), (1, result)]) (regions : p.regions = 2)
    (linked : List (Module × Env))
    (scopes : p.scopes [(0, []), (1, entryEnv.vars)] p.loaded = .ok linked)
    (units : unitsOf linked = schedule env) :
    runProgram W display 4 p = runUnits 4 (schedule env) (ready W display) := by
  have ids : (checkIdentities [(0, guardStmt), (1, result)] : M W Unit) = pure () := by
    simp [checkIdentities]
  have sorted : (schedule env).mergeSort (fun a b => decide (a.id ≤ b.id)) = schedule env := by
    apply List.mergeSort_of_pairwise
    simp [schedule, LinkedUnit.id]
  unfold runProgram link linkUsingScopes
  have ret {α : Type} (a : α) (s : State W) : (pure a : M W α) s = .ok a s := rfl
  have hoists : initFunctions (schedule env) (ready W display) = .ok () (ready W display) := rfl
  simp only [tops, regions, ids, pure_bind, M.bind_apply, allocated, scopes, units, sorted, lift, ret,
    hoists]

theorem source_schedule (display : Display) :
    runProgram W display 4 original = runUnits 4 (schedule entryEnv) (ready W display) := by
  have tops : original.tops = [(0, guardStmt), (1, result)] := by
    unfold Program.tops
    rw [List.mergeSort_of_pairwise (by decide)]
    rfl
  exact linked_schedule display original entryEnv tops rfl
    [(⟨"entry.mjs", [], [(0, guardStmt), (1, result)], names⟩, entryEnv)] rfl rfl

theorem split_schedule (display : Display) :
    runProgram W display 4 splitGuard =
      runUnits 4 (schedule { vars := [], this := .undef }) (ready W display) := by
  have tops : splitGuard.tops = [(0, guardStmt), (1, result)] := by
    unfold Program.tops
    rw [List.mergeSort_of_pairwise (by decide)]
    rfl
  exact linked_schedule display splitGuard _ tops rfl
    [(⟨"guard.mjs", [], [(0, guardStmt)], []⟩, { vars := [], this := .undef }),
     (⟨"entry.mjs", [⟨"guard.mjs", []⟩], [(1, result)], names⟩, entryEnv)] rfl rfl

theorem result_step (obj : W.hostInObject "window" = true)
    (display : Display) (start finish : W.σ) (reply : Bool)
    (answers : Answers W "y" start reply finish) :
    runUnit 4 entryEnv 1 result { ready W display with world := ⟨start, #[]⟩ } =
      .ok .normal { ready W display with
        world := ⟨finish, #[]⟩
        cells := #[#[], #[], #[⟨some (.bool reply), false⟩]] } := by
  let s := { ready W display with region := 2, world := ⟨start, #[]⟩ }
  have step := probe_ok obj "y" entryEnv s reply finish answers
  simp only [runUnit, inRegion, modifyState, M.bind_apply, result, execStmt]
  rw [step]
  rfl

/-- Only the returning branch requires a second answer. The result index records
the exported Boolean, or none when the guard throws. -/
inductive Path (W : World) : Option Bool → W.σ → Prop where
  | present {finish} (x : Answers W "x" W.init true finish) : Path W none finish
  | absent {afterX reply finish} (x : Answers W "x" W.init false afterX)
      (y : Answers W "y" afterX reply finish) : Path W (some reply) finish

def ending (W : World) (display : Display) (finish : W.σ) : Option Bool → Res W Unit
  | none => .throw (.str "present") { ready W display with region := 1, world := ⟨finish, #[]⟩ }
  | some reply => .ok () { ready W display with
      world := ⟨finish, #[]⟩
      cells := #[#[], #[], #[⟨some (.bool reply), false⟩]] }

theorem schedule_progress (obj : W.hostInObject "window" = true)
    {reply finish} (path : Path W reply finish) (env : Env) (display : Display) :
    runUnits 4 (schedule env) (ready W display) = ending W display finish reply := by
  cases path with
  | present x =>
    rw [schedule, guardStmt, run_guard obj (fuel := 4) (by decide) 0 "x" "present" env _ _ x]
    rfl
  | absent x y =>
    rw [schedule, guardStmt, run_guard obj (fuel := 4) (by decide) 0 "x" "present" env _ _ x,
      ite_eq_right (by decide), runUnits, M.bind_apply]
    erw [result_step obj display _ _ _ y]
    rfl

theorem progress (obj : W.hostInObject "window" = true)
    {reply finish} (path : Path W reply finish) (display : Display) {fuel : Nat} (enough : 4 ≤ fuel) :
    runProgram W display fuel original = ending W display finish reply ∧
    runProgram W display fuel splitGuard = ending W display finish reply := by
  have done : ending W display finish reply ≠ .fuel := by cases reply <;> simp [ending]
  constructor
  · exact fuel_mono ((source_schedule display).trans (schedule_progress obj path _ display)) done enough
  · exact fuel_mono ((split_schedule display).trans (schedule_progress obj path _ display)) done enough

end CoreJS.HostBranch

end
