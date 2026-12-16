module

public import GuaranteeAudit.Vacuity

@[expose] public section

/-! Separate the verdict strengths on linked CoreJS programs. The positive
relations hold in every world and display. No run violates a premise. -/

namespace GuaranteeAudit.Separation

open CoreJS CoreJS.LinkedBehavior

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

theorem immediate_unknown (w : World) (d : Display) :
    runProgram w d 3 immediate = .unknown reason (stopped w d #[]) := by
  cbv

theorem logged_unknown (w : World) (d : Display) :
    runProgram w d 6 logged = .unknown reason (stopped w d #["true"]) := by
  cbv

private theorem loop_fuel {w : World} (env : Env) (s : State w) (n : Nat) :
    loop n env [] (.bool true) .undef .cont false s = .fuel := by
  induction n with
  | zero => rfl
  | succ n ih =>
    cases n with
    | zero => rfl
    | succ n => exact ih

/-- Every bound runs out in the actual loop, including bounds too small
to enter its body. -/
theorem spin_fuel (w : World) (d : Display) (n : Nat) :
    runProgram w d n spin = .fuel := by
  have step (env : Env) (s : State w) :
      execStmt n env (.loop [] (.bool true) .undef .cont false) s = .fuel := by
    match n with
    | 0 | 1 => rfl
    | k + 2 => exact loop_fuel env s (k + 1)
  let env : Env := { vars := [], this := .undef }
  let u : LinkedUnit := (0, .loop [] (.bool true) .undef .cont false, env)
  let md : Module := ⟨"main", [], [(0, u.stmt)], []⟩
  have linked : link spin (initialState w spin.regions d) =
      .ok [(md, env)] (initialState w 1 d) := by cbv
  simp only [runProgram, M.bind_apply, linked]
  change runUnits n [u] (initialState w 1 d) = .fuel
  rw [runUnits_cons_apply]
  simp only [unitStep, u, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, runUnit,
    CoreJS.inRegion, M.bind_apply, modifyState, step]

/-- Once some bound reaches a non-fuel result, any stop witness must describe it. -/
theorem stops_iff {w : World} {d : Display} {p : Program} {r : Res w Unit}
    (done : Ends w d p r) {out world view} :
    StopsWith w d p out world view ↔ r.StopsWith out world view := by
  constructor
  · rintro ⟨m, obs⟩
    have nf : runProgram w d m p ≠ .fuel := by
      intro fuel
      simp [fuel, Res.StopsWith] at obs
    rw [done.unique ⟨m, rfl, nf⟩]
    exact obs
  · obtain ⟨n, run, _⟩ := done
    exact fun obs => ⟨n, by rw [run]; exact obs⟩

private theorem immediate_stops (w : World) (d : Display) :
    StopsWith w d immediate #[] (stopped w d #[]).world (View (stopped w d #[]) .undef) :=
  ⟨3, .inl ⟨_, _, immediate_unknown w d, rfl, rfl, rfl⟩⟩

theorem noVerdict_of_unknown {w : World} {d : Display} {p : Program}
    {n : Nat} {why : UnknownReason} {s : State w} (run : runProgram w d n p = .unknown why s)
    (m : Nat) : NoVerdict (runProgram w d m p) := by
  by_cases fuel : runProgram w d m p = .fuel
  · rw [fuel]; trivial
  have done : Ends w d p (.unknown why s) := ⟨n, run, by simp⟩
  rw [← done.unique ⟨m, rfl, fuel⟩]
  trivial

/-- A missing import stops immediately, while the infinite loop never
produces any non-fuel result. Only the stronger relation sees this. -/
theorem endings_without_stops :
    Strength.endings.Holds (fun _ => True) immediate spin ∧
    ¬ Strength.upToStop.Holds (fun _ => True) immediate spin := by
  refine ⟨preserves_of_noVerdict (fun w _ d => noVerdict_of_unknown (immediate_unknown w d))
    (fun w _ d n => by rw [spin_fuel]; trivial), ?_⟩
  intro h
  obtain ⟨n, impossible⟩ := (h.2 _ trivial [] _ _ _).mp (immediate_stops World.probe [])
  simp [spin_fuel, Res.StopsWith] at impossible

/-- A real log before the very same unknown changes the stop observation. -/
theorem output_before_stop :
    Strength.endings.Holds (fun _ => True) immediate logged ∧
    ¬ Strength.upToStop.Holds (fun _ => True) immediate logged := by
  refine ⟨preserves_of_noVerdict (fun w _ d => noVerdict_of_unknown (immediate_unknown w d))
    (fun w _ d => noVerdict_of_unknown (logged_unknown w d)), ?_⟩
  intro h
  have obs := (h.2 _ trivial [] _ _ _).mp (immediate_stops World.probe [])
  have done : Ends World.probe [] logged _ := ⟨6, logged_unknown _ _, by simp⟩
  rcases (stops_iff done).mp obs with ⟨_, _, eq, out, _⟩ | ⟨_, _, _, eq, _⟩ <;> cases eq
  simp [stopped] at out

def engine := Program.single [.expr (.var "missing")]
def user := Program.single [.throw (.str "missing is not defined")]

theorem engine_error (w : World) (d : Display) :
    runProgram w d 3 engine = .throw (.error .reference "missing is not defined") (stopped w d #[]) := by
  cbv

theorem user_throw (w : World) (d : Display) :
    runProgram w d 3 user = .throw (.str "missing is not defined") (stopped w d #[]) := by
  cbv

/-- These synchronous throws leave no pending jobs, as required for both
the engine stop and the observable user throw. -/
private theorem stopped_no_jobs (w : World) (d : Display) :
    (stopped w d #[]).jobs = #[] := rfl

private theorem engine_ends (w : World) (d : Display) :
    Ends w d engine (.throw (.error .reference "missing is not defined") (stopped w d #[])) :=
  ⟨3, engine_error w d, by simp⟩

private theorem engine_no_throw {w : World} {d : Display} {v out world view} :
    ¬ ThrowsWith w d engine v out world view := by
  rintro ⟨userValue, n, t, run, _⟩
  have eq := (engine_ends w d).unique ⟨n, run, by simp⟩
  cases eq
  cases userValue

/-- Neither an engine error nor undefined contributes a heap root. Both
views still include the host's handed objects and their reachable nodes. -/
private theorem error_view {w : World} (s : State w) (k : ErrorKind) (msg : String) :
    View s (.error k msg) = View s .undef := by
  have transfer (a b : Val) (roots : a.nodes = b.nodes) {node} (h : Exposed s a node) :
      Exposed s b node := by
    induction h with
    | handed h => exact .handed h
    | thrown h => exact .thrown (roots ▸ h)
    | edge _ edge ih => exact .edge ih edge
  funext node
  have eq : Exposed s (.error k msg) node ↔ Exposed s .undef node :=
    ⟨transfer (.error k msg) .undef rfl, transfer .undef (.error k msg) rfl⟩
  by_cases h : Exposed s .undef node
  · simp only [View, ite_eq_left h, ite_eq_left (eq.mpr h)]
  · simp only [View, ite_eq_right h, ite_eq_right (mt eq.mp h)]

/-- A model stop and an uncaught engine error have the same stop observation
here, even though their full results differ at the same fuel. -/
theorem stops_without_all_outcomes :
    Strength.upToStop.Holds (fun _ => True) immediate engine ∧
    ¬ Strength.allOutcomes.Holds (fun _ => True) immediate engine := by
  have done (w : World) (d : Display) : Ends w d immediate (.unknown reason (stopped w d #[])) :=
    ⟨3, immediate_unknown w d, by simp⟩
  refine ⟨⟨⟨?_, ?_⟩, ?_⟩, ?_⟩
  · intro w _ d final
    constructor
    · intro h; cases (done w d).unique h
    · intro h; cases (engine_ends w d).unique h
  · intro w _ d v out world view
    constructor
    · rintro ⟨_, n, t, run, _⟩
      cases (done w d).unique ⟨n, run, by simp⟩
    · exact fun h => (engine_no_throw h).elim
  · intro w _ d out world view
    rw [stops_iff (done w d), stops_iff (engine_ends w d)]
    constructor
    · rintro (⟨_, _, eq, ho, hw, hv⟩ | ⟨_, _, _, eq, _⟩) <;> cases eq
      exact .inr ⟨_, _, _, rfl, ho, hw, stopped_no_jobs w d, (error_view _ _ _).trans hv⟩
    · rintro (⟨_, _, eq, _⟩ | ⟨_, _, _, eq, ho, hw, _, hv⟩) <;> cases eq
      exact .inl ⟨_, _, rfl, ho, hw, (error_view _ _ _).symm.trans hv⟩
  · intro h
    have eq := h World.probe trivial [] 3
    rw [immediate_unknown, engine_error] at eq
    cases eq

/-- An explicit throw of the very same text is an observable ending. -/
theorem user_distinguished :
    ¬ Strength.endings.Holds (fun _ => True) engine user ∧
    ¬ StopEquivalent (fun _ => True) engine user := by
  let w := World.probe
  have thrown : ThrowsWith w [] user (.str "missing is not defined") _ _ _ :=
    ⟨rfl, 3, _, user_throw w [], rfl, rfl, stopped_no_jobs w [], rfl⟩
  constructor
  · intro h
    exact engine_no_throw ((h.2 w trivial [] _ _ _ _).mpr thrown)
  · intro h
    have stoppedEngine : StopsWith w [] engine _ _ _ :=
      ⟨3, .inr ⟨_, _, _, engine_error w [], rfl, rfl, stopped_no_jobs w [], rfl⟩⟩
    have done : Ends w [] user _ := ⟨3, user_throw w [], by simp⟩
    have obs := (stops_iff done).mp ((h w trivial [] _ _ _).mp stoppedEngine)
    simp [Res.StopsWith] at obs

end GuaranteeAudit.Separation

end
