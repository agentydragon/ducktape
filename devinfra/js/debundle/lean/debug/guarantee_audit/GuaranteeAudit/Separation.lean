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
    inRegion, M.bind_apply, modifyState, step]

/-- Once some bound reaches a non-fuel result, any stop witness must describe it. -/
private theorem stops_iff {w : World} {d : Display} {p : Program} {r : Res w Unit}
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

private theorem noVerdict_of_unknown {w : World} {d : Display} {p : Program}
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

end GuaranteeAudit.Separation

end
