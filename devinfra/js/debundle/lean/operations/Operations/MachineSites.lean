module

public import Operations.Reference

@[expose] public section

/-! Reached direct initializers on the suspending machine. Operands are
evaluated in the unit's region, including effects of global resolution.
Every later unit gets the original per-statement bound. -/

namespace EsmSplit.Approaches.Operations.MachineSites

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World}

private theorem read_ok {s t : State w} {m : M w Val} {v : Val} (ok : m s = .ok v t)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

private theorem finish (env : Env) (x : Name) (v : Val) (n : Nat) :
    (Machine.run true (n+3) (.ret (.val v), [.declStmt env .const x]) >>= Ret.flow? : M w Flow) =
      (initVar env x v >>= fun _ => pure .normal) := by
  let complete (m : M w Unit) :=
    (Next.over [] <$> guarded (do m; give (.flow .normal))) >>=
      Machine.run true (n+2) >>= Ret.flow?
  change complete (initVar env x v) = _
  generalize initVar env x v = m
  funext s
  simp only [complete, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

private theorem applyCall (env : Env) (x : Name) (m : M w Val) (n : Nat) :
    ((Next.over [.declStmt env .const x] <$> guarded (do give (.val (← m)))) >>=
      Machine.run true (n+3) >>= Ret.flow?) =
    (m >>= fun v => initVar env x v >>= fun _ => pure .normal) := by
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s with
  | ok v t =>
    have h := congrFun (finish (w := w) env x v n) t
    simp only [M.bind_apply] at h
    exact h
  | _ => rfl

def global (n : Nat) (f : Name) : M w Val :=
  prim (Machine.call true (n+10)) (.globalRef f) []

def declaration (x f arg : Name) :=
  Stmt.decl .const x (.call (.prim (.globalRef f) []) [.var arg])

theorem initializer {s t u : State w} {env : Env} {x f arg : Name} {callee value : Val}
    {n : Nat} (resolve : global n f s = .ok callee t)
    (read : readVar env arg t = .ok value u) :
    Machine.execStmt true (n+15) env (declaration x f arg) s =
      (Machine.call true (n+3) callee .undef [value] >>= fun v =>
        initVar env x v >>= fun _ => pure .normal) u := by
  let k := [Frame.declStmt env .const x]
  change ((Next.over (.callCallee env [.var arg] :: k) <$> guarded (do give (.val (← global n f)))) >>=
    Machine.run true (n+10) >>= Ret.flow?) s = _
  simp only [M.bind_apply, read_ok resolve]
  change ((Next.over (.argHead env false [] :: .callArgs callee .undef :: k) <$>
    guarded (do give (.val (← readVar env arg)))) >>= Machine.run true (n+7) >>= Ret.flow?) t = _
  simp only [M.bind_apply, read_ok read]
  exact congrFun (applyCall env x (Machine.call true (n+3) callee .undef [value]) n) u


/-- The index is the spare fuel above the 15-tick shape checked here.
Two operand reads and the argument and declaration frames consume 12
ticks through dispatch, leaving the call itself n+3 ticks. -/
structure Cut (w : World) (n : Nat) where
  operation : Name
  callee : Val
  argument : Val
  atCall : State w
  result : Addr
  rest : List LinkedUnit

variable {n : Nat}

def Cut.production (c : Cut w n) : Res w Val :=
  Machine.call true (n+3) c.callee .undef [c.argument] c.atCall

def Cut.after (c : Cut w n) (v : Val) (t : State w) : State w :=
  { t.assign c.result v with region := 0 }

def Cut.resume (c : Cut w n) : Res w Val → Res w Unit
  | .ok v t => Machine.runUnits true (n+15) c.rest (c.after v t)
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- The selected unit, prefix and reached reads are evidence, not
parameters supplied by a transcript. -/
structure Found (n : Nat) (units : List LinkedUnit) (s : State w) where
  cut : Cut w n
  pre : List LinkedUnit
  id : Nat
  env : Env
  dest : Name
  arg : Name
  before : State w
  resolved : State w
  split : units = pre ++ (id, declaration dest cut.operation arg, env) :: cut.rest
  ran : Machine.runUnits true (n+15) pre s = .ok () before
  address : env.vars.lookup dest = some cut.result
  resolve : global n cut.operation {before with region := id+1} = .ok cut.callee resolved
  read : readVar env arg resolved = .ok cut.argument cut.atCall

def locate (n count : Nat) (units : List LinkedUnit) (s : State w) :
    Except String (Found n units s) := do
  let pre := units.take count
  match shape : units.drop count with
  | (id, .decl .const dest (.call (.prim (.globalRef f) []) [.var arg]), env) :: rest =>
    match address : env.vars.lookup dest, ran : Machine.runUnits true (n+15) pre s with
    | some cell, .ok () before =>
      match resolved : global n f {before with region := id+1} with
      | .ok callee t =>
        match read : readVar env arg t with
        | .ok value u =>
          return ⟨⟨f, callee, value, u, cell, rest⟩, pre, id, env, dest, arg, before, t,
            (List.take_append_drop count units).symm.trans (congrArg (pre ++ ·) shape),
            ran, address, resolved, read⟩
        | _ => throw "argument unavailable"
      | _ => throw "callee unavailable"
    | _, _ => throw "missing result cell or incomplete prefix"
  | _ => throw "expected a direct global call with one lexical argument"

private theorem append (fuel : Nat) (pre rest : List LinkedUnit) :
    (Machine.runUnits true fuel (pre ++ rest) : M w Unit) =
    (Machine.runUnits true fuel pre >>= fun _ => Machine.runUnits true fuel rest) := by
  induction pre with
  | nil => rfl
  | cons unit _ ih =>
    obtain ⟨_, _, _⟩ := unit
    simp only [List.cons_append, Machine.runUnits, ih, bind_assoc]

theorem Found.run {units} {s : State w} (a : Found n units s) :
    Machine.runUnits true (n+15) units s = a.cut.resume a.cut.production := by
  conv => lhs; rw [a.split, append, M.bind_apply, a.ran]
  simp only [Machine.runUnits, inRegion, M.bind_apply, modifyState]
  rw [initializer a.resolve a.read]
  simp only [M.bind_apply, initVar, a.address, Cut.production]
  cases Machine.call true (n+3) a.cut.callee .undef [a.cut.argument] a.cut.atCall <;> rfl


variable {p : Program} {d : Display}

/-- Later cuts are reached only after the preceding call actually returns
and its assignment runs. Any intervening unit uses the same machine. -/
inductive Reached (p : Program) (d : Display) : Cut w n → Prop where
  | first (link : CheckedLink p w d) (found : Found n (unitsOf link.linked) link.ready) :
      Reached p d found.cut
  | next {c : Cut w n} {v t} (prior : Reached p d c)
      (ok : c.production = .ok v t) (found : Found n c.rest (c.after v t)) :
      Reached p d found.cut

structure Cursor (p : Program) (w : World) (d : Display) (n : Nat) where
  cut : Cut w n
  reached : Reached p d cut

def first (link : CheckedLink p w d) (n count : Nat) : Except String (Cursor p w d n) := do
  let a ← locate n count (unitsOf link.linked) link.ready
  return ⟨a.cut, .first link a⟩

def Cursor.next (a : Cursor p w d n) (count : Nat) : Except String (Cursor p w d n) :=
  match ok : a.cut.production with
  | .ok v t => do
    let b ← locate n count a.cut.rest (a.cut.after v t)
    return ⟨b.cut, .next a.reached ok b⟩
  | _ => .error "prior call did not return"

theorem Reached.before {c : Cut w n} (h : Reached p d c) :
    beforeJobs w d (n+15) p = c.resume c.production := by
  induction h with
  | first link found =>
    simp only [beforeJobs, M.bind_apply, link.equation]
    exact found.run
  | next _ ok found ih =>
    rw [ih, ok]
    exact found.run

def checkpoint (fuel : Nat) : Res w Unit → Res w Unit
  | .ok () t => Machine.drainJobs fuel fuel t
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated promise => .violated promise

theorem Reached.program {c : Cut w n} (h : Reached p d c) :
    Machine.runProgram true w d (n+15) p = checkpoint (n+15) (c.resume c.production) := by
  rw [← h.before]
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) with
  | ok linked s =>
    simp only []
    cases Machine.runUnits true (n+15) (unitsOf linked) s <;> rfl
  | _ => rfl

/-- Check the evaluated request, rather than trusting a source spelling
or a slot number in a plan. The direct-call receiver is always undefined. -/
def Cut.expect (c : Cut w n) (callee argument : Val) :
    Except String (PLift (c.callee = callee ∧ c.argument = argument)) := do
  let .isTrue same := (inferInstance : Decidable (c.callee = callee ∧ c.argument = argument))
    | throw "different evaluated request"
  return ⟨same⟩

/-- Propagating a host throw neither resets the unit region nor executes
the suffix or drains the pending jobs. The caller may checkpoint separately. -/
theorem Reached.thrown {c : Cut w n} {reason : Val} {t : State w} (h : Reached p d c)
    (reply : c.production = .throw reason t) :
    beforeJobs w d (n+15) p = .throw reason t ∧
    Machine.runProgram true w d (n+15) p = .throw reason t := by
  rw [h.before, h.program, reply]
  exact ⟨rfl, rfl⟩

/-- A successful call initializes only its destination before entering
the remaining schedule with the entire queue and all callback effects. -/
theorem Reached.returned {c : Cut w n} {v : Val} {t : State w} (h : Reached p d c)
    (reply : c.production = .ok v t) :
    (c.after v t).jobs = t.jobs ∧ (c.after v t).world = t.world ∧
    (c.after v t).cellAt c.result = (t.cellAt c.result).map (fun b => { b with value := some v }) ∧
    beforeJobs w d (n+15) p = Machine.runUnits true (n+15) c.rest (c.after v t) := by
  rw [h.before, reply]
  exact ⟨rfl, rfl, t.cellAt_assign_self c.result v, rfl⟩

theorem Reached.exhausted {c : Cut w n} (h : Reached p d c) (stop : c.production = .fuel) :
    beforeJobs w d (n+15) p = .fuel ∧ Machine.runProgram true w d (n+15) p = .fuel := by
  rw [h.before, h.program, stop]
  exact ⟨rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineSites

end
