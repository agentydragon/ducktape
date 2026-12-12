module

public import EsmSplit.CoreJS.HoistedFunctionLink

@[expose] public section

namespace CoreJS.LoopProgress

/-- Everything one loop turn does before either finishing or stepping into
the next iteration. In particular the condition, body, and increment can
all call the world or throw. -/
def turn {w : World} (fuel : Nat) (env : Env) (fresh : List Name)
    (test update : Expr) (body : Stmt) (postTest : Bool) : M w (Flow ⊕ Env) := do
  unless ← loopCondition (!postTest) (evalExpr fuel env test) do return .inl .normal
  match ← execStmt fuel env body with
  | .brk => return .inl .normal
  | .ret v => return .inl (.ret v)
  | .breakTo target => return .inl (.breakTo target)
  | .continueTo target => return .inl (.continueTo target)
  | _ =>
    unless ← loopCondition postTest (evalExpr fuel env test) do return .inl .normal
    let next ← copyBindings env fresh
    let _ ← evalExpr fuel next update
    return .inr next

/-- This decomposition uses the stock evaluator for the whole loop and for
every subevaluation performed in the turn. -/
theorem unfoldLoop {w : World} (fuel : Nat) (env : Env) (fresh : List Name)
    (test update : Expr) (body : Stmt) (postTest : Bool) :
    (loop (fuel + 1) env fresh test update body postTest : M w Flow) =
    (turn fuel env fresh test update body postTest >>= fun
      | .inl flow => pure flow
      | .inr next => loop fuel next fresh test update body postTest) := by
  simp only [loop, turn, bind_assoc]
  congr 1
  funext cond
  cases cond <;> simp
  congr 1
  funext result
  cases result <;> simp [bind_assoc] <;>
    congr 1 <;> funext cond <;> cases cond <;> simp [bind_assoc]

theorem turn_mono {w : World} {n m : Nat} (h : n ≤ m) (env : Env) (fresh : List Name)
    (test update : Expr) (body : Stmt) (postTest : Bool) :
    (turn n env fresh test update body postTest : M w _) ⊑ turn m env fresh test update body postTest := by
  have ih := CoreJS.mono (W := w) n m h
  cases postTest <;> simp only [turn, loopCondition, Bool.not_true, Bool.not_false,
    Bool.false_eq_true, ↓reduceIte] <;> mono ih

/-- Once any bound completes, every other bound either reaches that result
or exhausts its budget. This applies to successful steps only. -/
private theorem completedOrFuel {w : World} {α} (run : Nat → M w α)
    (monotone : ∀ {i j}, i ≤ j → run i ⊑ run j) {s t v} {m : Nat}
    (done : run m s = .ok v t) (n : Nat) :
    run n s = .fuel ∨ run n s = .ok v t := by
  have up := monotone (Nat.le_max_left m n) s
  have down := monotone (Nat.le_max_right m n) s
  rcases up with stopped | same
  · rw [done] at stopped; cases stopped
  · rcases down with stopped | next
    · exact .inl stopped
    · exact .inr (next.trans (same.symm.trans done))

/-- A witness supplies a single chain of environments and states. Each turn
actually reaches its increment and its next iteration at some finite bound. -/
def History {w : World} (env : Env) (s : State w) (fresh : List Name)
    (test update : Expr) (body : Stmt) (postTest : Bool) (states : Nat → State w) : Prop :=
  ∃ envs : Nat → Env, envs 0 = env ∧ states 0 = s ∧
    ∀ i, ∃ fuel, turn fuel (envs i) fresh test update body postTest (states i) =
      .ok (.inr (envs (i + 1))) (states (i + 1))

def Infinite {w : World} (env : Env) (s : State w) (fresh : List Name)
    (test update : Expr) (body : Stmt) (postTest : Bool) : Prop :=
  ∃ states, History env s fresh test update body postTest states

/-- A witnessed infinite loop really cannot finish in the evaluator. -/
theorem Infinite.exhausts {w : World} {env s fresh test update body postTest}
    (infinite : Infinite (w := w) env s fresh test update body postTest) (fuel : Nat) :
    loop fuel env fresh test update body postTest s = .fuel := by
  obtain ⟨states, envs, rfl, rfl, steps⟩ := infinite
  suffices h : ∀ i, loop fuel (envs i) fresh test update body postTest (states i) = .fuel from h 0
  induction fuel with
  | zero => intro i; rfl
  | succ n ih =>
    intro i
    obtain ⟨m, done⟩ := steps i
    have h := completedOrFuel (fun k => turn k (envs i) fresh test update body postTest)
      (fun h => turn_mono h _ _ _ _ _ _) done n
    rw [unfoldLoop, M.bind_apply]
    rcases h with stopped | next
    · rw [stopped]
    · rw [next]; exact ih (i + 1)

def freshNames (init : List Stmt) : List Name :=
  (lexDecls init).filterMap fun (name, mutable) => if mutable then some name else none

/-- Initialize the lexical environment of the actual loop statement once.
A completed entry preserves effects from its initializers. -/
def enter {w : World} (fuel : Nat) (env : Env) (init : List Stmt) : M w Env := do
  let env ← enterBlock env init
  let _ ← execStmts fuel env init
  copyBindings env (freshNames init)

theorem statement {w : World} {env s init test update body postTest env' s'}
    (entered : ∃ fuel, enter (w := w) fuel env init s = .ok env' s')
    (infinite : Infinite env' s' (freshNames init) test update body postTest) (fuel : Nat) :
    execStmt fuel env (.loop init test update body postTest) s = .fuel := by
  cases fuel with
  | zero => rfl
  | succ n =>
    obtain ⟨m, done⟩ := entered
    have monoEnter {i j : Nat} (h : i ≤ j) : (enter i env init : M w _) ⊑ enter j env init := by
      unfold enter
      have ih := CoreJS.mono (W := w) i j h
      mono ih
    have unfoldStmt :
        (execStmt (n + 1) env (.loop init test update body postTest) : M w _) =
          (enter n env init >>= fun next => loop n next (freshNames init) test update body postTest) := by
      simp only [execStmt, enter, freshNames, bind_assoc]
    rw [unfoldStmt, M.bind_apply]
    rcases completedOrFuel (fun k => enter k env init) monoEnter done n with stopped | next
    · rw [stopped]
    · rw [next]; exact infinite.exhausts n

/-- The prefix executes and the loop initializer finishes before the first
iteration. The unit runs in its own allocation region, just as in runUnit. -/
def OnSchedule {w : World} (units : List LinkedUnit) (ready : State w) (states : Nat → State w) : Prop :=
  ∃ pre suffix id env init test update body postTest before env' first,
    units = pre ++ (id, .loop init test update body postTest, env) :: suffix ∧
    (∃ n, runUnits n pre ready = .ok () before) ∧
    (∃ n, enter n env init {before with region := id + 1} = .ok env' first) ∧
    History env' first (freshNames init) test update body postTest states

theorem OnSchedule.exhausts {w : World} {units ready states} (reached : OnSchedule (w := w) units ready states)
    (fuel : Nat) : runUnits fuel units ready = .fuel := by
  obtain ⟨pre, suffix, id, env, init, test, update, body, postTest, before, env', first,
    rfl, ⟨n, prefixDone⟩, entered, infinite⟩ := reached
  have h := completedOrFuel (fun k => runUnits k pre) (fun h => runUnits_le h _) prefixDone fuel
  rw [runUnits_append, M.bind_apply]
  rcases h with stopped | next
  · rw [stopped]
  · have diverges := statement entered ⟨states, infinite⟩ fuel
    simp only [next, runUnits, runUnit, inRegion, M.bind_apply, modifyState, diverges]

open LinkedBehavior HoistedFunctionLink

/-- The witness is about a loop in the real linked program, with the prefix
and captures produced by the linker. Both sides admit the same witness. -/
theorem linked {w : World} {display : Display} {source candidate : Program}
    (same : OrderedLinks source candidate) (original : CheckedLink source w display)
    (output : CheckedLink candidate w display) (states : Nat → State w) :
    OnSchedule (executableSchedule original.linked) original.ready states ↔
    OnSchedule (executableSchedule output.linked) output.ready states := by
  obtain ⟨ready, _, units⟩ := same.linked original output
  rw [ready, units]

theorem execution {w : World} {display : Display} {p : Program} (actual : CheckedLink p w display)
    (root : actual.ready.region = 0) {states : Nat → State w}
    (reached : OnSchedule (executableSchedule actual.linked) actual.ready states)
    (fuel : Nat) : runProgram w display fuel p = .fuel := by
  have next : runProgram w display (fuel + 1) p = .fuel := by
    rw [run_after_link, runUnits_filter_inert fuel _ _ root, ← runUnits_capture]
    exact reached.exhausts (fuel + 1)
  apply Classical.byContradiction
  intro completed
  exact completed ((fuel_mono rfl completed (Nat.le_succ fuel)).symm.trans next)

/-- The effect-free body of a true loop actually reaches its next iteration. -/
theorem forever {w : World} (env : Env) (s : State w) :
    Infinite env s [] (.bool true) .undef (.expr .undef) false := by
  refine ⟨fun _ => s, fun _ => env, rfl, rfl, fun _ => ⟨4, ?_⟩⟩
  rfl

/-- An identical true guard whose body throws on the first turn has no
infinite history, even though both loops stop at very small bounds. -/
theorem firstThrow {w : World} (env : Env) (s : State w) :
    ¬ Infinite env s [] (.bool true) .undef (.throw .undef) false := by
  intro infinite
  have stopped := infinite.exhausts 4
  have thrown : loop 4 env [] (.bool true) .undef (.throw .undef) false s = .throw .undef s := rfl
  rw [thrown] at stopped
  cases stopped

/-- The two bodies perform the same host call. A successful response is
discarded by the first body and thrown by the second, with all effects in
the same post-call state. Only the first can reach the next iteration. -/
theorem afterHostReply {w : World} {env s t n name args value}
    (answered : evalExpr (W := w) n env (.call (.host name) args) s = .ok value t) :
    turn (n + 1) env [] (.bool true) .undef (.expr (.call (.host name) args)) false s =
      .ok (.inr env) t ∧
    turn (n + 1) env [] (.bool true) .undef (.throw (.call (.host name) args)) false s =
      .throw value t := by
  simp [turn, loopCondition, execStmt, evalExpr, answered,
    toBoolean, lift, copyBindings, boundCells, declare, newCells, getState, throwVal,
    pure, Except.pure, bind]

end CoreJS.LoopProgress

end
