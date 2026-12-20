module

public import Operations.Machine.Checkpoint
public import EsmSplit.CoreJS.WindowGuard

@[expose] public section

namespace CoreJS.HostBranch

open WindowGuard EsmSplit.Approaches.Operations MachineCheckpoint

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

theorem linked_schedule (display : Display) (fuel : Nat) (p : Program) (env : Env)
    (tops : p.tops = [(0, guardStmt), (1, result)]) (regions : p.regions = 2)
    (linked : List (Module × Env))
    (scopes : p.scopes [(0, []), (1, entryEnv.vars)] p.loaded = .ok linked)
    (units : unitsOf linked = schedule env) :
    beforeJobs W display fuel p = Machine.runUnits fuel (schedule env) (ready W display) := by
  have ids : (checkIdentities [(0, guardStmt), (1, result)] : M W Unit) = pure () := by
    simp [checkIdentities]
  have sorted : (schedule env).mergeSort (fun a b => decide (a.id ≤ b.id)) = schedule env := by
    apply List.mergeSort_of_pairwise
    simp [schedule, LinkedUnit.id]
  unfold beforeJobs link linkUsingScopes
  have ret {α : Type} (a : α) (s : State W) : (pure a : M W α) s = .ok a s := rfl
  have hoists : initFunctions (schedule env) (ready W display) = .ok () (ready W display) := rfl
  simp only [tops, regions, ids, pure_bind, M.bind_apply, allocated, scopes, units, sorted, lift, ret,
    hoists]

theorem source_schedule (display : Display) (fuel : Nat) :
    beforeJobs W display fuel original = Machine.runUnits fuel (schedule entryEnv) (ready W display) := by
  have tops : original.tops = [(0, guardStmt), (1, result)] := by
    unfold Program.tops
    rw [List.mergeSort_of_pairwise (by decide)]
    rfl
  exact linked_schedule display fuel original entryEnv tops rfl
    [(⟨"entry.mjs", [], [(0, guardStmt), (1, result)], names⟩, entryEnv)] rfl rfl

theorem split_schedule (display : Display) (fuel : Nat) :
    beforeJobs W display fuel splitGuard =
      Machine.runUnits fuel (schedule { vars := [], this := .undef }) (ready W display) := by
  have tops : splitGuard.tops = [(0, guardStmt), (1, result)] := by
    unfold Program.tops
    rw [List.mergeSort_of_pairwise (by decide)]
    rfl
  exact linked_schedule display fuel splitGuard _ tops rfl
    [(⟨"guard.mjs", [], [(0, guardStmt)], []⟩, { vars := [], this := .undef }),
     (⟨"entry.mjs", [⟨"guard.mjs", []⟩], [(1, result)], names⟩, entryEnv)] rfl rfl

/-- The result declaration needs ten ticks. The preceding guard needs at
least twelve, so the declaration always has enough once the guard returns. -/
theorem result_step (obj : W.hostInObject "window" = true)
    (display : Display) (start finish : W.σ) (reply : Bool)
    (answers : Answers W "y" start reply finish) (n : Nat) :
    inRegion 1 (Machine.execStmt (n+10) entryEnv result) { ready W display with world := ⟨start, #[]⟩ } =
      .ok .normal { ready W display with
        world := ⟨finish, #[]⟩
        cells := #[#[], #[], #[⟨some (.bool reply), false⟩]] } := by
  let s := { ready W display with region := 2, world := ⟨start, #[]⟩ }
  let k := [Machine.Frame.declStmt entryEnv .const "result"]
  have step := probe_ok obj "y" entryEnv s reply finish answers k (n+2)
  rw [inRegion_result]
  have hit : Machine.execStmt (n+10) entryEnv result s =
      .ok .normal { s with world := ⟨finish, #[]⟩, cells := #[#[], #[], #[⟨some (.bool reply), false⟩]] } := by
    change (Machine.run (n+2+7) (.expr entryEnv (probe "y"), k) >>= Machine.Ret.flow?) s = _
    rw [M.bind_apply, step]
    rfl
  rw [hit]
  rfl

/-- Only the returning branch requires a second answer. Index the path
by its exact synchronous exit, including the region of a throwing guard. -/
inductive Path (W : World) (display : Display) : Option Val → State W → Prop where
  | present {finish} (x : Answers W "x" W.init true finish) :
      Path W display (some (.str "present")) { ready W display with region := 1, world := ⟨finish, #[]⟩ }
  | absent {afterX reply finish} (x : Answers W "x" W.init false afterX)
      (y : Answers W "y" afterX reply finish) :
      Path W display none { ready W display with
        world := ⟨finish, #[]⟩
        cells := #[#[], #[], #[⟨some (.bool reply), false⟩]] }

/-- Both the successful and unanswered second probe run in region 2.
The guard has reset its own region and left the export untouched. -/
private theorem afterGuard (obj : W.hostInObject "window" = true)
    (display : Display) (env : Env) {afterX : W.σ} (x : Answers W "x" W.init false afterX)
    (fuel : Nat) (exit : Res W Unit)
    (tailRun : ∀ n, Machine.runUnits (n+12) [(1, result, entryEnv)]
      { ready W display with world := ⟨afterX, #[]⟩ } = exit) :
    Machine.runUnits fuel (schedule env) (ready W display) =
      if fuel < 12 then .fuel else exit := by
  rw [schedule, guardStmt, run_guard obj fuel 0 "x" "present" env _ _ x]
  simp only [cost, Bool.false_eq_true, ↓reduceIte]
  split
  · rfl
  · obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 12 := ⟨fuel - 12, by omega⟩
    exact tailRun n

/-- The guard determines the exact per-unit budget of the schedule. A
throw reaches the end of the activation one tick later than a return. -/
theorem schedule_progress (obj : W.hostInObject "window" = true)
    {display error s} (path : Path W display error s) (env : Env) (fuel : Nat) :
    Machine.runUnits fuel (schedule env) (ready W display) =
      if fuel < cost error.isSome then .fuel else ending error s s := by
  cases path with
  | present x =>
    rw [schedule, guardStmt, run_guard obj fuel 0 "x" "present" env _ _ x]
    rfl
  | absent x y =>
    refine afterGuard obj display env x fuel _ fun n => ?_
    rw [Machine.runUnits, M.bind_apply, result_step obj display _ _ _ y (n+2)]
    rfl

/-- Both layouts link to the same two units. Only the guard's lexical
environment changes. Carry the exact pre-drain result through the production
checkpoint, including a refusal that never starts the drain. -/
private theorem both (W : World) (display : Display) (fuel : Nat) (exit : Res W Unit)
    (scheduleRun : ∀ env, Machine.runUnits fuel (schedule env) (ready W display) = exit)
    (finishRun : exit.bindM (fun _ => Machine.drainJobs fuel fuel) = exit) :
    Machine.runProgram W display fuel original = exit ∧
    Machine.runProgram W display fuel splitGuard = exit := by
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish, source_schedule, split_schedule,
    scheduleRun, scheduleRun, finishRun]
  exact ⟨rfl, rfl⟩

theorem progress (obj : W.hostInObject "window" = true)
    {display error s} (path : Path W display error s) (fuel : Nat) :
    let exit : Res W Unit := if fuel < cost error.isSome then .fuel else ending error s s
    Machine.runProgram W display fuel original = exit ∧
    Machine.runProgram W display fuel splitGuard = exit := by
  intro exit
  refine both W display fuel exit ?_ ?_
  · exact fun env => schedule_progress obj path env fuel
  · unfold exit
    split
    · rfl
    cases path <;> cases fuel <;> rfl

/-- Resolving the second window binding may succeed even when the host
cannot answer the membership query. Keep that last successful transition,
the declaration's region and the uninitialized export. -/
theorem missingResult (obj : W.hostInObject "window" = true)
    (display : Display) {afterX middle : W.σ} (x : Answers W "x" W.init false afterX)
    (lookup : W.hostRef (.binding "window") afterX = some (.identity "window", middle))
    (missing : W.hostIn "window" "y" middle = none) (fuel : Nat) :
    let exit : Res W Unit := if fuel < 12 then .fuel else
      .unknown (.model "unsupported host in y in window")
        { ready W display with region := 2, world := ⟨middle, #[]⟩ }
    Machine.runProgram W display fuel original = exit ∧
    Machine.runProgram W display fuel splitGuard = exit := by
  intro exit
  refine both W display fuel exit ?_ ?_
  · intro env
    refine afterGuard obj display env x fuel _ fun n => ?_
    rw [Machine.runUnits, M.bind_apply, inRegion_result]
    let s := { ready W display with region := 2, world := ⟨afterX, #[]⟩ }
    let k := [Machine.Frame.declStmt entryEnv .const "result"]
    have stopped : Machine.execStmt (n+12) entryEnv result s =
        .unknown (.model "unsupported host in y in window") { s with world := ⟨middle, #[]⟩ } := by
      change (Machine.run (n+4+7) (.expr entryEnv (probe "y"), k) >>= Machine.Ret.flow?) s = _
      rw [M.bind_apply, probe_unanswered obj "y" entryEnv s lookup missing k (n+4)]
      rfl
    erw [stopped]
  · unfold exit
    split <;> rfl

end CoreJS.HostBranch

end
