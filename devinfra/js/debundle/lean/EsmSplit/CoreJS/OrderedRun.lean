module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.LinkedRun
public import EsmSplit.CoreJS.OrderedLinks
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.ScheduleLaws

public section

namespace CoreJS.HoistedFunctionLink

variable {w : World}

/-- A function declaration's execution step is inert even at a zero fuel
bound: at zero both sides of any nonempty schedule return `.fuel`; with
positive fuel the step returns normally and resets the region to zero. -/
theorem runUnit_inert_succ {u : LinkedUnit} (h : u.stmt.inert = true) (fuel : Nat) :
    (unitStep (W := w) (fuel + 1) u : M w Flow) =
      (fun s : State w => .ok .normal { s with region := 0 }) := by
  obtain ⟨id, stmt, env⟩ := u
  change runUnit (fuel + 1) env id stmt = _
  cases stmt with
  | varDecl _ => rfl
  | funDecl _ => rfl
  | «opaque» code decls funs free run =>
    simp only [Stmt.inert] at h
    cases decls with
    | nil =>
      cases run with
      | closures fns =>
        cases fns with
        | nil => rfl
        | cons _ _ => simp at h
      | world => simp at h
    | cons _ _ => simp at h
  | _ => simp [Stmt.inert] at h

/-- At a positive evaluator budget, dropping inert rows preserves the result
of a schedule that starts at the root. -/
theorem runUnits_filter_inert (fuel : Nat) (units : List LinkedUnit) (s : State w)
    (root : s.region = 0) :
    runUnits (fuel + 1) units s =
      runUnits (fuel + 1) (units.filter fun u => !u.stmt.inert) s := by
  refine ScheduleLaws.filterIdle (runUnits (fuel+1)) (unitStep (fuel+1)) (fun _ _ => rfl)
    (fun u => u.stmt.inert) ?_ ?_ units s root
  · intro u idle t root
    rw [runUnit_inert_succ idle]
    cases t
    simp_all
  · intro u t flow next _ ran
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

private theorem runUnits_nonempty_region (fuel : Nat) (unit : LinkedUnit) (suffix : List LinkedUnit)
    (s : State w) (region : Nat) :
    runUnits fuel (unit :: suffix) { s with region } = runUnits fuel (unit :: suffix) s := by
  obtain ⟨id, stmt, env⟩ := unit
  rfl

/-- Two nonempty schedules with the same active units have identical bounded
runs. The first unit selects its own region; at zero fuel both schedules stop
before any unit executes. -/
theorem runUnits_same_active (fuel : Nat) {a b : List LinkedUnit} (s : State w)
    (ha : a ≠ []) (hb : b ≠ [])
    (same : a.filter (fun u => !u.stmt.inert) = b.filter (fun u => !u.stmt.inert)) :
    runUnits fuel a s = runUnits fuel b s := by
  cases a with
  | nil => contradiction
  | cons u us =>
    cases b with
    | nil => contradiction
    | cons v vs =>
      cases fuel with
      | zero => rfl
      | succ n =>
        rw [← runUnits_nonempty_region (n + 1) u us s 0, ← runUnits_nonempty_region (n + 1) v vs s 0]
        rw [runUnits_filter_inert n (u :: us) _ rfl, runUnits_filter_inert n (v :: vs) _ rfl, same]

/-- The ordinary evaluator preserves the complete bounded result of ordered
links, including the distinction between empty and inert-only schedules. -/
theorem OrderedLinks.equalRuns {source candidate : Program} (proof : OrderedLinks source candidate)
    (w : World) (display : Display) (fuel : Nat) :
    runProgram w display fuel source = runProgram w display fuel candidate := by
  obtain ⟨pair, ready, root, empty, same, _⟩ := proof
  refine pair.run_of_active ready root empty w display runUnits ?_ runUnits_filter_inert fuel ?_
  · intro units s
    cases units with
    | nil => rfl
    | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl
  · intro n
    exact congrFun (runUnits_same (n+1) same) _

end CoreJS.HoistedFunctionLink

end
