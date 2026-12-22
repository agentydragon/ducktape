module

public import Checker.Machine.Checkpoint
public import Checker.Machine.Scope.Check
public import Checker.Ordered.GlobalRead
public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.Modules.OrderedLinks
public import EsmSplit.CoreJS.PrimitiveLiteral
public import EsmSplit.CoreJS.OrderedRows
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence
public import EsmSplit.CoreJS.Equivalence.UnitMatch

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

theorem direct_same {env env' : Env} {x f : Name} (h : env.vars.lookup x = env'.vars.lookup x)
    (read : env.vars.lookup f = env'.vars.lookup f) (n : Nat) :
    (Machine.execStmt (n + 8) env (.decl .const x (.call (.var f) [])) : M w Flow) =
      Machine.execStmt (n + 8) env' (.decl .const x (.call (.var f) [])) := by
  apply OrderedGlobalRead.initializeDecl h .const (n+6)
  have callee : MachineScope.SameExpr w env env' (.var f) :=
    fun ret => OrderedGlobalRead.Immediate.eval (.named read) ret
  exact callee.call MachineScope.SameArgs.nil

export CoreJS.Machine (literalStep)

/-- A primitive literal puts its value directly on the declaration frame. -/
theorem literalTwo {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt (n+2) env (.decl kind x e) : M w Flow) =
      (Machine.run n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) :=
  congrArg (fun action : M w Ret => action >>= Ret.flow?) (literalStep hit env [.declStmt env kind x] n)

theorem literal {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt (n+8) env (.decl kind x e) : M w Flow) =
      (Machine.run (n+6) (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) :=
  literalTwo hit env kind x (n+6)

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

theorem sparseValues (env : Env) (x : Name) (hs : List Nat) (vs : List Val) (n : Nat) :
    (Machine.run (n+1) (.ret (.vals vs), [.primArgs (.sparseArray hs), .declStmt env .const x]) : M w Ret) =
      arrayRun env .const x (sparseArrayObject hs vs) (n+1) := by
  have sparse (obj : Obj) :
      (do Machine.give (.val (← Val.obj <$> alloc obj)) : M w Machine.Next) =
        (do Machine.give (.val (.obj (← alloc obj)))) := by
    simp only [map_eq_pure_bind, bind_assoc, pure_bind]
  match vs with
  | [] | [_] | _ :: _ :: _ => exact arrayStep env .const x n _ _ (sparse _)

/-- Equal environments permit arbitrary statements. Changed environments
use the same scope checker for ordinary statements and direct calls. -/
def compatible : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (decide (u.env = v.env) || MachineScope.supported u.stmt) && compatible us vs
  | _, _ => false

/-- Adjacent rows of a module share their environment within each schedule.
Across schedules the environments can be separately allocated but equal, so
save the full comparison, not just the environments. -/
structure ScopePair where
  left : Env
  right : Env
  same : Decidable (left = right)

def envEq (a b : Env) : Decidable (a = b) :=
  withPtrEqDecEq withPtrEq (fun _ _ _ _ => rfl) a b (fun _ => inferInstance)

def ScopePair.compare (a b : Env) : Option ScopePair → Decidable (a = b)
  | none => envEq a b
  | some prev =>
    match envEq prev.left a, envEq prev.right b with
    | .isTrue ha, .isTrue hb => ha ▸ hb ▸ prev.same
    | _, _ => envEq a b

def compatibleFrom (prev : Option ScopePair) : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs =>
    let same := ScopePair.compare u.env v.env prev
    (@decide _ same || MachineScope.supported u.stmt) &&
      compatibleFrom (some ⟨u.env, v.env, same⟩) us vs
  | _, _ => false

private theorem compatibleFrom_eq (prev : Option ScopePair) :
    ∀ us vs, compatibleFrom prev us vs = compatible us vs
  | [], [] | [], _ :: _ | _ :: _, [] => rfl
  | u :: us, v :: vs => by
    rw [compatibleFrom, compatible, compatibleFrom_eq _ us vs,
      Subsingleton.elim (ScopePair.compare u.env v.env prev) (inferInstance : Decidable (u.env = v.env))]

def compatibleCached := compatibleFrom none

@[csimp] theorem compatible_eq_cached : compatible = compatibleCached :=
  funext fun us => funext fun vs => (compatibleFrom_eq none us vs).symm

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
      rcases ok.1 with eq | shape
      · rw [eq]
      · exact MachineScope.statement agree shape n

theorem run_same {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : compatible us vs = true) (n : Nat) :
    (Machine.runUnits (n+8) us : M w Unit) = Machine.runUnits (n+8) vs :=
  runTwo same ok (n+6)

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

theorem unique {p : Program} {d : Display} (l r : CheckedLink p w d) : l = r := by
  obtain ⟨a, s, hl⟩ := l
  obtain ⟨b, t, hr⟩ := r
  obtain ⟨rfl, rfl⟩ := Res.ok.inj (hl.symm.trans hr)
  rfl

/-- [BlockDeclarationInstantiation](https://tc39.es/ecma262/#sec-blockdeclarationinstantiation)
has no work without lexical bindings. A function declaration would
itself contribute a lexical name. -/
private theorem enter_empty {ss : List Stmt} (empty : (lexDecls ss).isEmpty = true) (env : Env) :
    (enterBlock env ss : M w Env) = pure env := by
  have none : lexDecls ss = [] := List.isEmpty_iff.mp empty
  have functions : funDecls ss = [] := by
    cases found : funDecls ss with
    | nil => rfl
    | cons f fs =>
      have mem : f ∈ funDecls ss := by simp [found]
      have name := funDecl_name_lex (funDecl_of_mem mem)
      simp [lexNames, none] at name
  unfold enterBlock
  rw [none, functions]
  cases env
  rfl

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
    | .expr e => MachineScope.enters e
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
        rw [Machine.runUnits, Machine.execStmt, MachineScope.enterExpr e safe]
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

/-- Compare the actual first statement, including its allocation region.
For a change of environment, use the statement's continuation proof at
one tick with agreement on its free names. -/
def firstTick? (u v : LinkedUnit) :
    Option (PLift (∀ w : World, (Machine.runUnits 1 [u] : M w Unit) = Machine.runUnits 1 [v])) := do
  let ⟨same⟩ ← sameUnits? [u] [v]
  let proof : Option (PLift (u.env = v.env ∨ MachineScope.ScopedStmt u.stmt)) :=
    if scope : u.env = v.env then some ⟨.inl scope⟩
    else (MachineScope.checkStmt u.stmt).map fun h => ⟨.inr h.down⟩
  let ⟨step⟩ ← proof
  return ⟨fun _ => run_congr same 1 (by
    intro p mem agree
    have hp : p = (u, v) := by simpa using mem
    subst p
    rcases step with eq | body
    · exact congrArg (fun e => Machine.execStmt 1 e u.stmt) eq
    · exact body.exec agree 1)⟩

/-- Test the full rows, including inert declarations before the first
active statement. Identical actions need not be independently pure. -/
def sameStart (us vs : List LinkedUnit) : Bool :=
  (pureStart us && pureStart vs) || match us, vs with
    | u :: _, v :: _ => (firstTick? u v).isSome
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
      obtain ⟨⟨step⟩, _⟩ := Option.isSome_iff_exists.mp (show (firstTick? u v).isSome = true from hit)
      rw [runUnits_one u us [], runUnits_one v vs [], step w]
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

/-- The ordered proof covers all checkpoints except a potentially
different first transition at one tick. -/
structure Evidence (p q : Program) : Prop where
  units : ∀ {world : World} {display : Display} (left : CheckedLink p world display)
    (right : CheckedLink q world display) (n : Nat),
    (n = 1 → sameStart (unitsOf left.linked) (unitsOf right.linked) = true) →
    Machine.runUnits n (unitsOf left.linked) left.ready =
      Machine.runUnits n (unitsOf right.linked) right.ready

/-- The probe fixes the actual linked scopes and hoisted captures for all
worlds and displays. Only the two smallest bounds need a separate check. -/
theorem evidence {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) : Evidence p q := by
  obtain ⟨pair, ready, root, empty, same, _⟩ := proof
  rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)] at ok
  have units (world : World) (display : Display) (n : Nat) :
      Machine.runUnits (n+2) (unitsOf pair.before.linked) (linkState world display pair.before.ready) =
      Machine.runUnits (n+2) (unitsOf pair.after.linked) (linkState world display pair.before.ready) := by
    rw [filter_inert n (unitsOf pair.before.linked) (linkState world display pair.before.ready) root,
      filter_inert n (unitsOf pair.after.linked) (linkState world display pair.before.ready) root, runTwo (w := world) same ok n]
  constructor
  intro world display left right n bound
  rw [unique left (pair.before.forWorld world display), unique right (pair.after.forWorld world display)] at bound ⊢
  simp only [CheckedLink.forWorld, ← ready] at bound ⊢
  exact runUnits_from_two empty (units world display) n bound

/-- Refuse an unsupported scope change before certifying the schedule.
The structural link proof already checks active order and captured cells. -/
def certify {p q : Program} {pair : CheckedProbePair p q} (proof : OrderedLinks p q)
    (rows : ScheduleRows pair) : Option (PLift (Evidence p q)) :=
  if ok : compatible rows.before.units rows.after.units = true then
    some ⟨evidence proof pair.before pair.after (by rwa [rows.before.active_eq, rows.after.active_eq])⟩
  else none

theorem beforeDrain {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runUnits (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits (n+8) (unitsOf r.linked) r.ready :=
  (evidence proof l r ok).units l r (n+8) (by omega)

theorem Evidence.run {p q : Program} {d : Display} (ev : Evidence p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat)
    (bound : n = 1 → sameStart (unitsOf l.linked) (unitsOf r.linked) = true) :
    Machine.runProgram w d n p = Machine.runProgram w d n q :=
  Machine.Suspending.run_eq_of_units l r (ev.units l r n bound)

/-- Only one tick requires matching first actions on the full rows. -/
theorem Evidence.before {p q : Program} (ev : Evidence p q) (pair : CheckedProbePair p q)
    (fuel : Nat) (start : fuel = 1 →
      sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true) :
    ∀ w d, beforeJobs w d fuel p = beforeJobs w d fuel q := by
  intro world display
  have same := ev.units (pair.before.forWorld world display) (pair.after.forWorld world display)
    fuel start
  simpa only [beforeJobs, M.bind_apply, link_from_probe pair.before world display,
    link_from_probe pair.after world display, CheckedLink.forWorld] using same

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

theorem Evidence.beforeLinked {p q : Program} (ev : Evidence p q) (pair : CheckedProbePair p q)
    (fuel : Nat) (safe : fuel = 1 → linkedStart pair = true) :
    ∀ w d, beforeJobs w d fuel p = beforeJobs w d fuel q := by
  by_cases one : fuel = 1
  · subst fuel
    rcases Bool.or_eq_true_iff.mp (safe rfl) with old | fresh
    · exact ev.before pair 1 (fun _ => old)
    · obtain ⟨l, r⟩ := Bool.and_eq_true_iff.mp fresh
      obtain ⟨⟨left⟩, _⟩ := Option.isSome_iff_exists.mp l
      obtain ⟨⟨right⟩, _⟩ := Option.isSome_iff_exists.mp r
      intro w d
      simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d]
      exact (left w d).trans (right w d).symm
  · exact ev.before pair fuel (fun h => (one h).elim)

/-- The saved ordered proof compares checkpoints from two ticks on.
On full rows with matching first actions it covers every budget. -/
theorem Evidence.schedule {p q : Program} (ev : Evidence p q) (pair : CheckedProbePair p q)
    (cutoff : Nat) (bound : 2 ≤ cutoff ∨
      sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true) :
    SameScheduleFrom cutoff p q := by
  intro world display n
  exact ev.before pair (n + cutoff) (fun one => bound.resolve_left (by omega)) world display

/-- Even when the first tick differs, the complete result (including
any abrupt outcome) is the same in every world and display. -/
theorem Evidence.ends {p q : Program} (ev : Evidence p q) (pair : CheckedProbePair p q)
    (world : World) (display : Display) (result : Res world Unit) :
    Machine.Suspending.Ends world display p result ↔ Machine.Suspending.Ends world display q result :=
  Machine.Suspending.ends_of_offset (worlds := fun _ => True) (k := 2)
    (fun w _ d n => ev.run (pair.before.forWorld w d) (pair.after.forWorld w d) (n+2) (by omega))
    world trivial display result

theorem ordered {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runProgram w d (n+8) p = Machine.runProgram w d (n+8) q :=
  (evidence proof l r ok).run l r (n+8) (by omega)

end Debundle.Checker.OrderedMachine

end
