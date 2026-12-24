module

public import GuaranteeAudit.Vacuity

@[expose] public section

/-! Separate the verdict strengths on linked CoreJS programs. The positive
relations hold in every world and display. No run violates a premise. -/

namespace GuaranteeAudit.Separation

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine CoreJS.Machine.Suspending
open CoreJS.LinkedBehavior.JobObservation

set_option maxRecDepth 8000
set_option maxHeartbeats 2000000

attribute [local cbv_eval] List.mergeSort_singleton String.intercalate_singleton
-- The realm heap is large, and these runs never read it.
attribute [local cbv_opaque] builtins

def request : Expr := .prim (.unresolvedImport (some "main") "../missing.mjs") []

def immediate := Program.single [.expr request]
def logged := Program.single [.expr (.seq (.prim .log [.bool true]) request)]
def spin := Program.single [.loop [] (.bool true) .undef .cont false]

def stopped (w : World) (d : Display) (out : Array String) : State w :=
  { initialState w 1 d with region := 1, out }

def reason := UnknownReason.model "unresolved dynamic import ../missing.mjs from main"

def env : Env := ⟨[], .undef, none⟩

theorem linked (p : Program) (stmt : Stmt) (w : World) (d : Display)
    (ok : link p (initialState w p.regions d) =
      .ok [(⟨"main", [], [(0, stmt)], []⟩, env)] (initialState w 1 d)) (n : Nat) :
    runProgram w d n p =
      (runUnits n [(0, stmt, env)] (initialState w 1 d)).bindM (fun _ => drainJobs n n) := by
  simp only [runProgram, M.bind_apply, ok]
  have us : unitsOf [(⟨"main", [], [(0, stmt)], []⟩, env)] = [(0, stmt, env)] := rfl
  rw [us]
  cases runUnits n [(0, stmt, env)] (initialState w 1 d) <;> rfl

theorem immediate_unknown (w : World) (d : Display) :
    runProgram w d 32 immediate = .unknown reason (stopped w d #[]) := by
  rw [linked immediate (.expr request) w d (by cbv)]
  rfl

theorem logged_unknown (w : World) (d : Display) :
    runProgram w d 32 logged = .unknown reason (stopped w d #["true"]) := by
  rw [linked logged (.expr (.seq (.prim .log [.bool true]) request)) w d (by cbv)]
  have h : " ".intercalate ["true"] = "true" := by simp
  rw [← h]
  rfl

private theorem loop_fuel {w : World} (s : State w) (n : Nat) :
    Machine.run n (.loop env [] (.bool true) .undef .cont false, []) s = .fuel := by
  match n with
  | 0 | 1 | 2 | 3 | 4 | 5 | 6 => rfl
  | k + 7 => exact loop_fuel s k

/-- The loop takes three ticks to enter, then seven per turn. -/
theorem spin_fuel (w : World) (d : Display) (n : Nat) :
    runProgram w d n spin = .fuel := by
  let stmt := Stmt.loop [] (.bool true) .undef .cont false
  rw [linked spin stmt w d (by cbv)]
  have step (s : State w) : execStmt n env stmt s = .fuel := by
    match n with
    | 0 | 1 | 2 => rfl
    | k + 3 =>
      change (Machine.run k (.loop env [] (.bool true) .undef .cont false, []) s).bindM _ = _
      rw [loop_fuel]
      rfl
  rw [runUnits]
  simp only [inRegion, M.bind_apply, modifyState, step]
  rfl

theorem noVerdict_of_unknown {w : World} {d : Display} {p : Program}
    {n : Nat} {why : UnknownReason} {s : State w} (run : runProgram w d n p = .unknown why s)
    (m : Nat) : NoVerdict (runProgram w d m p) := by
  by_cases fuel : runProgram w d m p = .fuel
  · rw [fuel]; trivial
  have done : Ends w d p (.unknown why s) := ⟨n, run, by simp⟩
  rw [← done.unique ⟨m, rfl, fuel⟩]
  trivial

private theorem immediate_stops (w : World) (d : Display) :
    Reaches w d immediate .stop (snapshot (stopped w d #[]) .undef) :=
  ⟨_, ⟨32, immediate_unknown w d, by simp⟩, rfl, rfl⟩

/-- An unknown reaches a stop; the loop never does. -/
theorem endings_without_stops :
    Equivalent .endings (fun _ => True) immediate spin ∧
    ¬ Equivalent .upToStop (fun _ => True) immediate spin := by
  refine ⟨preserves_of_noVerdict (fun w _ d => noVerdict_of_unknown (immediate_unknown w d))
    (fun w _ d n => by rw [spin_fuel]; trivial), ?_⟩
  intro h
  have obs := (h.2 .stop World.probe trivial [] _).mp (immediate_stops World.probe [])
  obtain ⟨n, impossible⟩ := reaches_iff_run.mp obs
  rw [spin_fuel] at impossible
  exact impossible

/-- A real log before the same unknown changes the stop observation. -/
theorem output_before_stop :
    Equivalent .endings (fun _ => True) immediate logged ∧
    ¬ Equivalent .upToStop (fun _ => True) immediate logged := by
  refine ⟨preserves_of_noVerdict (fun w _ d => noVerdict_of_unknown (immediate_unknown w d))
    (fun w _ d => noVerdict_of_unknown (logged_unknown w d)), ?_⟩
  intro h
  have obs := (h.2 .stop World.probe trivial [] _).mp (immediate_stops World.probe [])
  have done : Ends World.probe [] logged _ := ⟨32, logged_unknown _ _, by simp⟩
  have out := congrArg Snapshot.out ((reaches_iff done).mp obs).2
  change #["true"] = #[] at out
  contradiction

def engine := Program.single [.expr (.var "missing")]
def user := Program.single [.throw (.str "missing is not defined")]

theorem engine_error (w : World) (d : Display) :
    runProgram w d 32 engine = .throw (.error .reference "missing is not defined") (stopped w d #[]) := by
  rw [linked engine (.expr (.var "missing")) w d (by cbv)]
  rfl

theorem user_throw (w : World) (d : Display) :
    runProgram w d 32 user = .throw (.str "missing is not defined") (stopped w d #[]) := by
  rw [linked user (.throw (.str "missing is not defined")) w d (by cbv)]
  rfl

/-- Neither an engine error nor undefined contributes a heap root. Both
views still include the host's handed objects and their reachable nodes. -/
private theorem error_view {w : World} (s : State w) (k : ErrorKind) (msg : String) :
    View s (.error k msg) = View s .undef := by
  have transfer (a b : Val) (roots : a.nodes = b.nodes) {node} (h : Exposed s a node) :
      Exposed s b node := by
    induction h with
    | realm h => exact .realm h
    | handed h => exact .handed h
    | thrown h => exact .thrown (roots ▸ h)
    | edge _ edge ih => exact .edge ih edge
  funext node
  have eq : Exposed s (.error k msg) node ↔ Exposed s .undef node :=
    ⟨transfer (.error k msg) .undef rfl, transfer .undef (.error k msg) rfl⟩
  by_cases h : Exposed s .undef node
  · simp only [View, ite_eq_left h, ite_eq_left (eq.mpr h)]
  · simp only [View, ite_eq_right h, ite_eq_right (mt eq.mp h)]

private theorem engine_ends (w : World) (d : Display) :
    Ends w d engine (.throw (.error .reference "missing is not defined") (stopped w d #[])) :=
  ⟨32, engine_error w d, by simp⟩

/-- A model stop and an uncaught engine error have the same stop observation
here, even though their full results differ at the same fuel. -/
theorem stops_without_all_outcomes :
    Equivalent .upToStop (fun _ => True) immediate engine ∧
    ¬ Equivalent .allOutcomes (fun _ => True) immediate engine := by
  have done (w : World) (d : Display) : Ends w d immediate (.unknown reason (stopped w d #[])) :=
    ⟨32, immediate_unknown w d, by simp⟩
  refine ⟨⟨?_, ?_⟩, ?_⟩
  · intro w _ d final
    constructor
    · intro h; cases (done w d).unique h
    · intro h; cases (engine_ends w d).unique h
  · intro exit w _ d obs
    rw [reaches_iff (done w d), reaches_iff (engine_ends w d)]
    simp only [Observes, Val.engineError, ↓reduceIte, snapshot, error_view]
  · intro h
    have eq := h World.probe trivial [] 32
    rw [immediate_unknown, engine_error] at eq
    cases eq

/-- An explicit throw of the very same text is an observable ending. -/
theorem user_distinguished :
    ¬ Equivalent .endings (fun _ => True) engine user ∧
    ¬ SameExit (fun _ => True) engine user .stop := by
  let w := World.probe
  let msg := "missing is not defined"
  have done : Ends w [] user _ := ⟨32, user_throw w [], by simp⟩
  constructor
  · intro h
    have seen : Reaches w [] user (.user (.str msg)) (snapshot (stopped w [] #[]) (.str msg)) :=
      ⟨_, done, rfl, rfl⟩
    have obs := (reaches_iff (engine_ends w [])).mp ((h.2 _ w trivial [] _).mpr seen)
    cases obs.1
  · intro h
    have seen : Reaches w [] engine .stop
        (snapshot (stopped w [] #[]) (.error .reference msg)) :=
      ⟨_, engine_ends w [], rfl, rfl⟩
    have obs := (reaches_iff done).mp ((h w trivial [] _).mp seen)
    cases obs.1

end GuaranteeAudit.Separation

end
