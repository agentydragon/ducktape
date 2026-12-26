module

public import Checker.Statement.Checkpoint
public import Checker.Scope.Check
public import Checker.Ordered.GlobalRead
public import CoreJS.Machine.Expression
public import CoreJS.Modules.OrderedLinks
public import CoreJS.Value.PrimitiveLiteral
public import CoreJS.Equivalence.OrderedRows
public import CoreJS.Fuel.Suspending
public import CoreJS.Equivalence.UnitMatch

@[expose] public section

namespace Debundle.Checker.OrderedMachine

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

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

export CoreJS.Machine (literalStep)

def elements? : List Expr → Option (List Val)
  | [] => some []
  | e :: es => do return (← e.literalValue?) :: (← elements? es)

/-- Consume the head literal without evaluating the remaining elements. -/
theorem literalHead {e : Expr} {v : Val} (lit : e.literalValue? = some v)
    (env : Env) (tail : List Expr) (k : List Frame) (n : Nat) :
    (Machine.run (n+3) (.args env (e :: tail), k) : M w Ret) =
      Machine.run n (.args env tail, .argTail [v] :: k) := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;> subst v <;> rfl

/-- Literal arguments use four transitions each and one for the empty tail.
Truncated subtraction also captures exhaustion on the way to the frame. -/
private theorem arguments {es : List Expr} {vs : List Val} (hit : elements? es = some vs)
    (env : Env) (k : List Frame) (n : Nat) :
    (Machine.run n (.args env es, k) : M w Ret) =
      Machine.run (n - (4 * vs.length + 1)) (.ret (.vals vs), k) := by
  induction es generalizing vs k n with
  | nil =>
    simp only [elements?, Option.some.injEq] at hit
    subst vs
    cases n <;> rfl
  | cons e es ih =>
    simp only [elements?, bind, Option.bind_eq_some_iff, pure, Option.some.injEq] at hit
    obtain ⟨v, lit, tail, rest, rfl⟩ := hit
    match n with
    | 0 | 1 | 2 =>
      rw [List.length_cons, Nat.sub_eq_zero_of_le (by omega)]
      cases e <;> simp only [Expr.literalValue?, reduceCtorEq] at lit <;> rfl
    | n + 3 =>
      rw [literalHead lit env es k n, ih rest, List.length_cons,
        show n + 3 - (4 * (tail.length + 1) + 1) = n - (4 * tail.length + 1) - 1 by omega]
      cases n - (4 * tail.length + 1) with
      | zero => rfl
      | succ =>
        match tail with
        | [] | [_] | _ :: _ :: _ => rfl

def array? : Expr → Option (Nat × Obj)
  | .arr es => do
    let vs ← elements? es
    return (4 * vs.length + 1, arrayObject vs)
  | .prim (.sparseArray holes) es => do
    let vs ← elements? es
    return (4 * vs.length + 1, sparseArrayObject holes vs)
  | _ => none

def arrayRun (env : Env) (kind : DeclKind) (x : Name) (o : Obj) : Nat → M w Ret
  | 0 => outOfFuel
  | n+1 => do
    let a ← alloc o
    Machine.run n (.ret (.val (.obj a)), [.declStmt env kind x])

private theorem arrayStep (env : Env) (kind : DeclKind) (x : Name) (m : Nat)
    (obj : Obj) (next : M w Machine.Next)
    (eq : next = do Machine.give (.val (.obj (← alloc obj)))) :
    (Machine.Next.over [.declStmt env kind x] <$> Machine.guarded next >>= Machine.run m) =
      arrayRun env kind x obj (m+1) := by
  funext s
  simp only [eq, map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply, arrayRun, alloc]
  cases s.heap[s.region]? <;> rfl

theorem arrayDecl {e : Expr} {cost : Nat} {o : Obj} (hit : array? e = some (cost, o))
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt (n+2) env (.decl kind x e) : M w Flow) =
      (arrayRun env kind x o (n - cost) >>= Ret.flow?) := by
  unfold array? at hit
  split at hit
  all_goals try contradiction
  all_goals
    rename_i es
    simp only [bind, Option.bind_eq_some_iff, pure, Option.some.injEq, Prod.mk.injEq] at hit
    obtain ⟨vs, vals, rfl, rfl⟩ := hit
    unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    first
    | change Machine.run n (.args env es, [.arrayDone, .declStmt env kind x]) = _
    | change Machine.run n (.args env es, [.primArgs (.sparseArray _), .declStmt env kind x]) = _
    rw [arguments vals]
    cases n - (4 * vs.length + 1) with
    | zero => rfl
    | succ m =>
      have sparse (obj : Obj) :
          (do Machine.give (.val (← Val.obj <$> alloc obj)) : M w Machine.Next) =
            (do Machine.give (.val (.obj (← alloc obj)))) := by
        simp only [map_eq_pure_bind, bind_assoc, pure_bind]
      match vs with
      | [] | [_] | _ :: _ :: _ => first | exact arrayStep env kind x m _ _ rfl | exact arrayStep env kind x m _ _ (sparse _)

/-- Allocate only once all dense elements have returned. -/
theorem arrayValuesKind (kind : DeclKind) (env : Env) (x : Name) (vs : List Val) (n : Nat) :
    (Machine.run (n+1) (.ret (.vals vs), [.arrayDone, .declStmt env kind x]) : M w Ret) =
      arrayRun env kind x (arrayObject vs) (n+1) := by
  match vs with
  | [] | [_] | _ :: _ :: _ => exact arrayStep env kind x n _ _ rfl

theorem arrayValues (env : Env) (x : Name) (vs : List Val) (n : Nat) :
    (Machine.run (n+1) (.ret (.vals vs), [.arrayDone, .declStmt env .const x]) : M w Ret) =
      arrayRun env .const x (arrayObject vs) (n+1) := by
  exact arrayValuesKind .const env x vs n

/-- Equal environments permit arbitrary statements. Changed environments
use the same scope checker for ordinary statements and direct calls. It
answers for almost every statement, and scopes are long lists, so it goes first. -/
def compatible : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (MachineScope.supported u.stmt || decide (u.env = v.env)) && compatible us vs
  | _, _ => false

/-- Transfer an ordered schedule at any budget. The caller discharges the
statement obligation for each corresponding pair of active scopes. -/
theorem run_congr {us vs : List LinkedUnit} (same : SameUnits us vs) (n : Nat)
    (step : ∀ p ∈ us.zip vs, Agree p.1.stmt.free p.1.env p.2.env →
      (Machine.execStmt n p.1.env p.1.stmt : M w Flow) =
        Machine.execStmt n p.2.env p.1.stmt) :
    (Machine.runUnits n us : M w Unit) = Machine.runUnits n vs := by
  exact OrderedRows.same (Machine.runUnits n) (Machine.execStmt n) (fun _ _ => rfl) same step

theorem runTwo {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : compatible us vs = true) (n : Nat) :
    (Machine.runUnits (n+2) us : M w Unit) = Machine.runUnits (n+2) vs := by
  apply run_congr same
  clear same
  induction us generalizing vs with
  | nil => simp
  | cons u us ih =>
    cases vs with
    | nil => contradiction
    | cons v vs =>
      simp only [compatible, Bool.and_eq_true, Bool.or_eq_true, decide_eq_true_eq] at ok
      simp only [List.zip_cons_cons, List.forall_mem_cons]
      refine ⟨fun agree => ?_, ih ok.2⟩
      rcases ok.1 with shape | eq
      · exact MachineScope.statement agree shape n
      · rw [eq]

def activeRows (full : List LinkedUnit) :=
  full.filter fun u => !u.stmt.inert

def active {p : Program} {d : Display} (l : CheckedLink p w d) :=
  activeRows (unitsOf l.linked)

/-- Empty-schedule and first-tick checks see every linked row. Alignment and
scope checks share the rows left after removing inert declarations. -/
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

/-- Equality before draining suffices at the very same bound, even when
one of the queued jobs stops or schedules further work. -/
theorem run_eq_of_units {p q : Program} {d : Display} (l : CheckedLink p w d) (r : CheckedLink q w d) {n : Nat}
    (same : Machine.runUnits n (unitsOf l.linked) l.ready = Machine.runUnits n (unitsOf r.linked) r.ready) :
    Machine.runProgram w d n p = Machine.runProgram w d n q := by
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, same]

end Debundle.Checker.OrderedMachine

end
