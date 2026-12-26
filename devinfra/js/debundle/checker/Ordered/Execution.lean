module

public import CoreJS.Equivalence.OrderedRows
public import CoreJS.Equivalence.UnitMatch
public import CoreJS.Machine.Basic
public import CoreJS.Modules.LinkWorld

@[expose] public section

namespace Debundle.Checker.OrderedMachine

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

private theorem inert_step {stmt : Stmt} (idle : stmt.inert = true) (env : Env) (n : Nat) :
    (Machine.execStmt (n+1) env stmt : M w Flow) =
      Machine.run n (.ret (.flow .normal), []) >>= Machine.Ret.flow? := by
  apply Stmt.inertCases (P := fun row => (Machine.execStmt (n+1) env row : M w Flow) =
    (Machine.run n (.ret (.flow .normal), []) >>= Machine.Ret.flow?)) idle <;>
    intros <;> rfl

/-- Inert statements cost two machine ticks (enter and return). -/
theorem filter_inert (n : Nat) (us : List LinkedUnit) (s : State w) (root : s.region = 0) :
    Machine.runUnits (n + 2) us s =
      Machine.runUnits (n + 2) (us.filter fun u => !u.stmt.inert) s := by
  refine OrderedRows.filterInert (Machine.runUnits (n+2)) (Machine.execStmt (n+2)) (fun _ _ => rfl) ?_ us s root
  intro u idle
  rw [inert_step idle u.env (n+1)]
  rfl

open Machine

def activeRows (full : List LinkedUnit) :=
  full.filter fun u => !u.stmt.inert

def active {p : Program} {d : Display} (l : CheckedLink p w d) :=
  activeRows (unitsOf l.linked)

/-- Empty-schedule and first-tick checks see every linked row. The comparison
sees the rows left after removing inert declarations. -/
structure Rows {p : Program} {d : Display} (link : CheckedLink p w d) where
  full : List LinkedUnit
  units : List LinkedUnit
  all_eq : unitsOf link.linked = full
  active_eq : active link = units

def rows {p : Program} {d : Display} (link : CheckedLink p w d) : Rows link :=
  let full := unitsOf link.linked
  ⟨full, activeRows full, rfl, rfl⟩

structure ScheduleRows {p q : Program} (pair : CheckedProbePair p q) where
  before : Rows pair.before
  after : Rows pair.after

def scheduleRows {p q : Program} (pair : CheckedProbePair p q) : ScheduleRows pair :=
  ⟨rows pair.before, rows pair.after⟩

/-- [BlockDeclarationInstantiation](https://tc39.es/ecma262/#sec-blockdeclarationinstantiation)
has no work without lexical bindings. A function declaration would
itself contribute a lexical name. -/
private theorem enter_empty {ss : List Stmt} (empty : (lexDecls ss).isEmpty = true) (env : Env) :
    (enterBlock env ss : M w Env) = pure env := by
  have none : lexDecls ss = [] := List.isEmpty_iff.mp empty
  have functions : funDecls ss = [] := by
    unfold funDecls
    refine List.filterMap_eq_nil_iff.mpr fun stmt mem => ?_
    cases stmt <;> try rfl
    rename_i f
    have name : (f.name, true) ∈ lexDecls ss := List.mem_flatMap.mpr ⟨_, mem, by simp⟩
    simp [none] at name
  unfold enterBlock
  rw [none, functions]
  cases env
  rfl

/-- An await statement can pause before entering its expression. -/
def enters : Expr → Bool
  | .prim (.await _) _ => false
  | _ => true

private theorem enterExpr (a : Expr) (h : enters a = true) (env : Env) (k : List Frame) (n : Nat) :
    (Machine.run (n+1) (.stmt env (.expr a), k) : M w Ret) =
      Machine.run n (.expr env a, .exprStmt :: k) := by
  cases a <;> try rfl
  case prim p es => cases p <;> first | rfl | contradiction

/-- At one tick a statement may already have inspected the world. Require
a pure first transition before claiming equality below the inert-row bound.
Inspect the original schedules: a filtered-out function still costs a tick.
Entering a body or saving a handler does not run it. Block entry may
allocate cells. A world action with the module receiver (undefined)
exhausts its zero-tick conversation before contacting the host. Converting
other receivers can stop earlier (e.g. symbols), and a direct
[Await](https://tc39.es/ecma262/#sec-await) statement can instead pause. -/
def pureStart : List LinkedUnit → Bool
  | [] => true
  | (_, stmt, env) :: _ => match stmt with
    | .expr e => enters e
    | .block ss | .loop ss .. => (lexDecls ss).isEmpty
    | .forOf kind pattern .. => (lexDecls [.bind kind pattern .undef]).isEmpty
    | .opaque _ _ _ _ .world => decide (env.this = .undef)
    | .opaque .. => stmt.inert
    | _ => true

theorem runUnits_lowFuel {us : List LinkedUnit} (n : Nat) (small : n < 2)
    (safe : n = 1 → pureStart us = true) (s : State w) :
    Machine.runUnits n us s = if us.isEmpty then .ok () s else .fuel := by
  match us with
  | [] => rfl
  | (_, stmt, env) :: _ =>
    match n with
    | 0 => rfl
    | 1 =>
      specialize safe rfl
      cases stmt
      case expr e =>
        rw [Machine.runUnits, Machine.execStmt, enterExpr e safe]
        rfl
      case «opaque» code decls funs free act =>
        cases act with
        | world =>
          obtain ⟨vars, this, home⟩ := env
          have receiver : this = .undef := of_decide_eq_true safe
          subst this
          rfl
        | closures fns =>
          rw [Machine.runUnits, inert_step (stmt := .opaque code decls funs free (.closures fns)) safe env 0]
          rfl
      all_goals try rfl
      all_goals
        simp only [pureStart] at safe
        simp only [Machine.runUnits, Machine.execStmt, Machine.run, Config.stop?, Config.finished?,
          Config.pause?, Machine.step, Machine.enter, enter_empty safe]
        rfl
    | _ + 2 => omega

/-- No statement can finish normally in one tick. A modeled
[Await](https://tc39.es/ecma262/#sec-await) may read its operand and stop
immediately; either way the rest of the schedule is never entered. -/
theorem runUnits_one (u : LinkedUnit) (us vs : List LinkedUnit) :
    (Machine.runUnits 1 (u :: us) : M w Unit) = Machine.runUnits 1 (u :: vs) := by
  obtain ⟨id, stmt, env⟩ := u
  funext s
  simp only [Machine.runUnits, M.bind_apply]
  cases hit : inRegion id (Machine.execStmt 1 env stmt) s with
  | ok flow t =>
    obtain ⟨_, done, _⟩ := inRegion_ok_state hit
    unfold Machine.execStmt at done
    obtain ⟨r, _, ran, finish⟩ := bind_ok done
    rw [Machine.run] at ran
    simp only [Config.stop?, Config.finished?] at ran
    cases pause : Config.pause? (W := w) (.stmt env stmt, []) with
    | none =>
      rw [pause] at ran
      obtain ⟨_, _, _, impossible⟩ := bind_ok ran
      cases impossible
    | some action =>
      obtain ⟨read, frames⟩ := action
      simp only [pause, map_eq_pure_bind] at ran
      obtain ⟨_, _, _, paused⟩ := bind_ok ran
      cases paused
      cases finish
  | _ => rfl

/-- Test the full rows, including inert declarations before the first
active statement. Identical actions need not be independently pure. -/
def sameStart (us vs : List LinkedUnit) : Bool :=
  (pureStart us && pureStart vs) || match us, vs with
    | u :: _, v :: _ => (sameUnits? [u] [v]).isSome
    | _, _ => false

theorem runUnits_small {us vs : List LinkedUnit} (n : Nat) (small : n < 2)
    (empty : us.isEmpty = vs.isEmpty) (safe : n = 1 → sameStart us vs = true) (s : State w) :
    Machine.runUnits n us s = Machine.runUnits n vs s := by
  by_cases pure : (pureStart us && pureStart vs) = true
  · obtain ⟨a, b⟩ := Bool.and_eq_true_iff.mp pure
    rw [runUnits_lowFuel n small (fun _ => a), runUnits_lowFuel n small (fun _ => b), empty]
  match n with
  | 0 => rw [runUnits_lowFuel 0 small (by simp), runUnits_lowFuel 0 small (by simp), empty]
  | 1 =>
    have hit := (Bool.or_eq_true_iff.mp (safe rfl)).resolve_left pure
    match us, vs with
    | u :: us, v :: vs =>
      obtain ⟨⟨same⟩, _⟩ := Option.isSome_iff_exists.mp (show (sameUnits? [u] [v]).isSome = true from hit)
      rw [runUnits_one u us [], runUnits_one v vs [], same]
    | [], _ | _ :: _, [] => contradiction
  | _ + 2 => omega

/-- Lift a transfer at two ticks and above to the requested fuel. At zero
only emptiness matters; at one compare the original, unfiltered starts. -/
theorem runUnits_from_two {us vs : List LinkedUnit} {s : State w}
    (empty : us.isEmpty = vs.isEmpty)
    (higher : ∀ k, Machine.runUnits (k+2) us s = Machine.runUnits (k+2) vs s)
    (n : Nat) (start : n = 1 → sameStart us vs = true) :
    Machine.runUnits n us s = Machine.runUnits n vs s := by
  by_cases small : n < 2
  · exact runUnits_small n small empty start s
  · obtain ⟨k, rfl⟩ : ∃ k, n = k + 2 := ⟨n-2, by omega⟩
    exact higher k

/-- Equality before draining suffices at the very same bound, even when
one of the queued jobs stops or schedules further work. -/
theorem run_eq_of_units {p q : Program} {d : Display} (l : CheckedLink p w d) (r : CheckedLink q w d) {n : Nat}
    (same : Machine.runUnits n (unitsOf l.linked) l.ready = Machine.runUnits n (unitsOf r.linked) r.ready) :
    Machine.runProgram w d n p = Machine.runProgram w d n q := by
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, same]

private theorem blockEntry_from_probe (w : World) (d : Display) (env : Env) (ss : List Stmt) :
    WorldIndependent w d (enterBlock env ss) (enterBlock env ss) := by
  have cells (bs : List (CoreJS.Name × CoreJS.Binding)) : WorldIndependent w d (newCells bs) (newCells bs) := by
    induction bs with
    | nil => exact wi_pure _ _
    | cons b _ ih =>
      exact (wi_newCell w b.2).bind fun a => ih.bind fun frame => wi_pure _ ((b.1, a) :: frame)
  have declared (bs : List (CoreJS.Name × CoreJS.Binding)) :
      WorldIndependent w d (declare env bs) (declare env bs) := by
    unfold declare
    exact (cells bs).bind fun frame => wi_pure w { env with vars := frame ++ env.vars }
  have functions (inner : Env) (fs : List Func) : WorldIndependent w d
      (fs.forM fun f => do initVar inner f.name (← makeFunc inner f))
      (fs.forM fun f => do initVar inner f.name (← makeFunc inner f)) := by
    induction fs with
    | nil => exact wi_pure _ _
    | cons f fs ih =>
      exact ((wi_makeFunc w inner f).bind fun v => wi_initSelf w inner true f.name v).bind fun _ => ih
  unfold enterBlock
  exact (declared _).bind fun inner => (functions inner (funDecls ss)).bind fun _ => wi_pure w inner

/-- The scope passed to `enterBlock` on the first step of `Machine.enter`.
For-of enters the binding scope for its source, not an iteration body. -/
def entryScope? : Stmt → Option (List Stmt)
  | .block body | .loop body .. => some body
  | .forOf kind pattern .. => some [.bind kind pattern .undef]
  | _ => none

/-- A successful scope entry leaves a continuation with no fuel to run it.
Transport just that entry from the linked probe, in the statement's region. -/
theorem scopeOne_from_probe (ready : State World.probe) (id : Nat) (stmt : Stmt) (env : Env)
    {ss : List Stmt} (scope : entryScope? stmt = some ss)
    {inner next} (entered : enterBlock env ss { ready with region := id + 1 } = .ok inner next)
    (rest : List LinkedUnit) (w : World) (d : Display) :
    Machine.runUnits 1 ((id, stmt, env) :: rest) (linkState w d ready) = .fuel := by
  let start := { linkState w d ready with region := id + 1 }
  have enter : enterBlock env ss start = .ok inner (linkState w d next) := by
    change enterBlock env ss (linkState w d { ready with region := id + 1 }) = _
    rw [blockEntry_from_probe w d env ss _, entered]
    rfl
  rw [Machine.runUnits, M.bind_apply, inRegion_result]
  have stopped : Machine.execStmt 1 env stmt start = .fuel := by
    cases stmt <;> simp [entryScope?] at scope
    all_goals
      subst ss
      simp only [Machine.execStmt, Machine.run, Machine.Config.stop?, Machine.Config.finished?,
        Machine.Config.pause?, Machine.step, Machine.guarded, attempt, Machine.enter,
        Functor.map, bind, pure, enter]
      rfl
  rw [stopped]

/-- Check the full head at its own linked start. A failed scope entry
cannot certify fuel exhaustion. -/
def exhaustsOne? (rows : List LinkedUnit) (ready : State World.probe) :
    Option (PLift (∀ w d, Machine.runUnits 1 rows (linkState w d ready) = .fuel)) :=
  match rows with
  | [] => none
  | u :: rest =>
    if pureHead : pureStart (u :: rest) then
      some ⟨fun w d => runUnits_lowFuel 1 (by decide) (fun _ => pureHead) (linkState w d ready)⟩
    else match scope : entryScope? u.stmt with
      | some body =>
        match entered : enterBlock u.env body { ready with region := u.id + 1 } with
        | .ok _ _ => some ⟨scopeOne_from_probe ready u.id u.stmt u.env scope entered rest⟩
        | _ => none
      | none => none

/-- Preserve matching first actions (including a common pause); otherwise
each full head must independently exhaust fuel at its own linked state. -/
def linkedStart (pair : CheckedProbePair p q) : Bool :=
  let us := unitsOf pair.before.linked
  let vs := unitsOf pair.after.linked
  sameStart us vs || ((exhaustsOne? us pair.before.ready).isSome &&
    (exhaustsOne? vs pair.after.ready).isSome)

end Debundle.Checker.OrderedMachine

end
