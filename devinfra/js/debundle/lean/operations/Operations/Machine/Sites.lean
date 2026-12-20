module

public import Operations.Machine.Checkpoint
public import Operations.Machine.Segments
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Machine.MachineArgumentRead

@[expose] public section

/-! Reached direct initializers on the suspending machine. Operands are
evaluated in the unit's region, including effects of global resolution.
Every later unit gets the original per-statement bound. -/

namespace EsmSplit.Approaches.Operations.MachineSites

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World}

theorem read_ok {s t : State w} {m : M w Val} {v : Val} (ok : m s = .ok v t)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

theorem finish (env : Env) (x : Name) (v : Val) (n : Nat) :
    (Machine.run (n+3) (.ret (.val v), [.declStmt env .const x]) >>= Ret.flow? : M w Flow) =
      (initVar env x v >>= fun _ => pure .normal) := by
  let complete (m : M w Unit) :=
    (Next.over [] <$> guarded (do m; give (.flow .normal))) >>=
      Machine.run (n+2) >>= Ret.flow?
  change complete (initVar env x v) = _
  generalize initVar env x v = m
  funext s
  simp only [complete, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

theorem applyCall (env : Env) (x : Name) (m : M w Val) (n : Nat) :
    ((Next.over [.declStmt env .const x] <$> guarded (do give (.val (← m)))) >>=
      Machine.run (n+3) >>= Ret.flow?) =
    (m >>= fun v => initVar env x v >>= fun _ => pure .normal) := by
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s with
  | ok v t =>
    have h := congrFun (finish (w := w) env x v n) t
    simp only [M.bind_apply] at h
    exact h
  | _ => rfl

inductive Kind where
  | global
  | lexical
  | host

def Kind.callee (k : Kind) (f : Name) : Expr :=
  match k with
  | .global => .prim (.globalRef f) []
  | .lexical => .var f
  | .host => .host f

def Kind.resolve (k : Kind) (fuel : Nat) (env : Env) (f : Name) : M w Val :=
  match k with
  | .global => prim (Machine.call fuel) (.globalRef f) []
  | .lexical => readVar env f
  | .host => pure (.host f)

/-- Global resolution takes two more frames than a lexical read or a host
literal. All three spend seven ticks reaching dispatch with one argument. -/
abbrev Kind.spare (k : Kind) (n : Nat) := match k with
  | .global => n
  | .lexical | .host => n+2

abbrev Kind.dispatch (k : Kind) (n : Nat) := k.spare n + 3

def declaration (x f arg : Name) (k : Kind := .global) :=
  Stmt.decl .const x (.call (k.callee f) [.var arg])

variable {k : Kind} {n : Nat}

theorem initializer {s t u : State w} {env : Env} {x f arg : Name} {callee value : Val}
    (resolve : k.resolve (k.dispatch n + 7) env f s = .ok callee t)
    (read : readVar env arg t = .ok value u) :
    Machine.execStmt (n+15) env (declaration x f arg k) s =
      (Machine.call (k.dispatch n) callee .undef [value] >>= fun v =>
        initVar env x v >>= fun _ => pure .normal) u := by
  let frames := [Frame.declStmt env .const x]
  have enter : Machine.execStmt (n+15) env (declaration x f arg k) s =
      ((Next.over (.callCallee env [.var arg] :: frames) <$>
        guarded (do give (.val (← k.resolve (k.dispatch n + 7) env f)))) >>=
        Machine.run (k.dispatch n + 7) >>= Ret.flow?) s := by cases k <;> rfl
  simp only [enter, M.bind_apply, read_ok resolve]
  change ((Machine.run (k.dispatch n + 3 + 3)
    (.args env [.var arg], .callArgs callee .undef :: frames) >>= Ret.flow?) t) = _
  rw [M.bind_apply, Machine.captureArgument read]
  exact congrFun (applyCall env x (Machine.call (k.dispatch n) callee .undef [value]) (k.spare n)) u

/-- The kind fixes the dispatch budget. The suffix always gets n+15. -/
structure Cut (w : World) (n : Nat) (k : Kind := .global) where
  operation : Name
  callee : Val
  argument : Val
  atCall : State w
  result : Addr
  rest : List LinkedUnit

def Cut.production (c : Cut w n k) : Res w Val :=
  Machine.call (k.dispatch n) c.callee .undef [c.argument] c.atCall

def Cut.after (c : Cut w n k) (v : Val) (t : State w) : State w :=
  { t.assign c.result v with region := 0 }

def Cut.resume (c : Cut w n k) : Res w Val → Res w Unit
  | .ok v t => Machine.runUnits (n+15) c.rest (c.after v t)
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- The selected unit, prefix and reached reads are evidence, not
parameters supplied by a transcript. -/
structure Found (n : Nat) (units : List LinkedUnit) (s : State w) (k : Kind := .global) where
  cut : Cut w n k
  pre : List LinkedUnit
  id : Nat
  env : Env
  dest : Name
  arg : Name
  before : State w
  resolved : State w
  split : units = pre ++ (id, declaration dest cut.operation arg k, env) :: cut.rest
  ran : Machine.runUnits (n+15) pre s = .ok () before
  address : env.vars.lookup dest = some cut.result
  resolve : k.resolve (k.dispatch n + 7) env cut.operation {before with region := id+1} = .ok cut.callee resolved
  read : readVar env arg resolved = .ok cut.argument cut.atCall

/-- Invert the supported callee forms, retaining the syntax
equality used to justify the dispatch budget. -/
def Kind.identify (k : Kind) (e : Expr) : Except String { f : Name // e = k.callee f } :=
  match k, e with
  | .global, .prim (.globalRef f) [] => .ok ⟨f, rfl⟩
  | .lexical, .var f => .ok ⟨f, rfl⟩
  | .host, .host f => .ok ⟨f, rfl⟩
  | _, _ => .error "unexpected callee form"

def locate (n count : Nat) (units : List LinkedUnit) (s : State w) (k : Kind := .global) :
    Except String (Found n units s k) := do
  let pre := units.take count
  match shape : units.drop count with
  | (id, .decl .const dest (.call e [.var arg]), env) :: rest =>
    let ⟨f, form⟩ ← k.identify e
    match address : env.vars.lookup dest, ran : Machine.runUnits (n+15) pre s with
    | some cell, .ok () before =>
      match resolved : k.resolve (k.dispatch n + 7) env f {before with region := id+1} with
      | .ok callee t =>
        match read : readVar env arg t with
        | .ok value u =>
          return ⟨⟨f, callee, value, u, cell, rest⟩, pre, id, env, dest, arg, before, t,
            by rw [form] at shape
               exact (List.take_append_drop count units).symm.trans (congrArg (pre ++ ·) shape),
            ran, address, resolved, read⟩
        | _ => throw "argument unavailable"
      | _ => throw "callee unavailable"
    | _, _ => throw "missing result cell or incomplete prefix"
  | _ => throw "expected a direct call with one lexical argument"

/-- A completed prefix may be proved separately. Keep the actual call
and suffix, including the state in which the operands were evaluated. -/
def Found.prepend {units pre tail : List LinkedUnit} {s t : State w}
    (a : Found n tail t k) (split : units = pre ++ tail)
    (ran : Machine.runUnits (n+15) pre s = .ok () t) : Found n units s k :=
  { a with
    pre := pre ++ a.pre
    split := by rw [split, List.append_assoc]; exact congrArg (pre ++ ·) a.split
    ran := by rw [MachineExchange.append, M.bind_apply, ran]; exact a.ran }

theorem Found.run {units} {s : State w} (a : Found n units s k) :
    Machine.runUnits (n+15) units s = a.cut.resume a.cut.production := by
  conv => lhs; rw [a.split, MachineExchange.append, M.bind_apply, a.ran]
  simp only [Machine.runUnits, CoreJS.inRegion, M.bind_apply, modifyState]
  rw [initializer a.resolve a.read]
  simp only [M.bind_apply, initVar, a.address, Cut.production]
  cases Machine.call (k.dispatch n) a.cut.callee .undef [a.cut.argument] a.cut.atCall <;> rfl


variable {p : Program} {d : Display}

/-- Later cuts are reached only after the preceding call actually returns
and its assignment runs. Any intervening unit uses the same machine. -/
inductive Reached (p : Program) (d : Display) : {k : Kind} → Cut w n k → Prop where
  | first {k : Kind} (link : CheckedLink p w d) (found : Found n (unitsOf link.linked) link.ready k) :
      Reached p d found.cut
  | active {k : Kind} (link : CheckedLink p w d) (root : link.ready.region = 0)
      (found : Found n (OrderedMachine.active link) link.ready k) :
      Reached p d found.cut
  | captured {k : Kind} (link : CheckedLink p w d) (root : link.ready.region = 0)
      (ok : OrderedMachine.compatible (HoistedFunctionLink.executableUnits link) (OrderedMachine.active link) = true)
      (found : Found n (HoistedFunctionLink.executableUnits link) link.ready k) :
      Reached p d found.cut
  | next {priorKind k : Kind} {c : Cut w n priorKind} {v t} (prior : Reached p d c)
      (ok : c.production = .ok v t) (found : Found n c.rest (c.after v t) k) :
      Reached p d found.cut

structure Cursor (p : Program) (w : World) (d : Display) (n : Nat) (k : Kind := .global) where
  cut : Cut w n k
  reached : Reached p d cut

def first (link : CheckedLink p w d) (n count : Nat) (k : Kind := .global) :
    Except String (Cursor p w d n k) := do
  let a ← locate n count (unitsOf link.linked) link.ready k
  return ⟨a.cut, .first link a⟩

/-- A final lexical initializer must still have its uninitialized constant
at dispatch. Never discard a trailing unit to make the call terminal. -/
def terminal (link : CheckedLink p w d) (n count : Nat) :
    Except String {c : Cursor p w d n .lexical //
      c.cut.rest = [] ∧ c.cut.atCall.cellAt c.cut.result = some ⟨none, false⟩} := do
  let c ← first link n count .lexical
  match rest : c.cut.rest with
  | [] =>
    if fresh : c.cut.atCall.cellAt c.cut.result = some ⟨none, false⟩ then
      return ⟨c, rest, fresh⟩
    else throw "expected an uninitialized constant"
  | _ :: _ => throw "unexpected units after the call"

def Cursor.next (a : Cursor p w d n k) (count : Nat) (nextKind : Kind := .global) :
    Except String (Cursor p w d n nextKind) :=
  match ok : a.cut.production with
  | .ok v t => do
    let b ← locate n count a.cut.rest (a.cut.after v t) nextKind
    return ⟨b.cut, .next a.reached ok b⟩
  | _ => .error "prior call did not return"

theorem Reached.before {c : Cut w n k} (h : Reached p d c) :
    beforeJobs w d (n+15) p = c.resume c.production := by
  induction h with
  | first link found =>
    simp only [beforeJobs, M.bind_apply, link.equation]
    exact found.run
  | active link root found =>
    simp only [beforeJobs, M.bind_apply, link.equation]
    rw [OrderedMachine.filter_inert (n+13) _ _ root]
    exact found.run
  | captured link root ok found =>
    simp only [beforeJobs, M.bind_apply, link.equation]
    rw [OrderedMachine.filter_inert (n+13) _ _ root]
    have same := OrderedMachine.runTwo (w := w)
      (HoistedFunctionLink.captured (OrderedMachine.active link)) ok (n+13)
    exact (congrFun same link.ready).symm.trans found.run
  | next _ ok found ih =>
    rw [ih, ok]
    exact found.run

def checkpoint (fuel : Nat) (r : Res w Unit) : Res w Unit :=
  r.bindM (fun _ => Machine.drainJobs fuel fuel)

theorem Reached.program {c : Cut w n k} (h : Reached p d c) :
    Machine.runProgram w d (n+15) p = checkpoint (n+15) (c.resume c.production) := by
  rw [← h.before]
  exact MachineCheckpoint.finish w d (n+15) p

/-- Publish a normal reply in the call's region, then return to the root
for the actual suffix. Abrupt replies bypass publication and the suffix. -/
theorem Reached.withRest {c : Cut w n k} (h : Reached p d c) :
    Machine.runProgram w d (n+15) p = checkpoint (n+15) (c.production.bindM fun v => do
      setCell c.result v
      modifyState fun s => { s with region := 0 }
      Machine.runUnits (n+15) c.rest) := by
  rw [h.program]
  cases c.production <;> rfl

/-- Check the evaluated request, rather than trusting a source spelling
or a slot number in a plan. The direct-call receiver is always undefined. -/
def Cut.expect (c : Cut w n k) (callee argument : Val) :
    Except String (PLift (c.callee = callee ∧ c.argument = argument)) := do
  let .isTrue same := (inferInstance : Decidable (c.callee = callee ∧ c.argument = argument))
    | throw "different evaluated request"
  return ⟨same⟩

/-- Propagating a host throw neither resets the unit region nor executes
the suffix or drains the pending jobs. The caller may checkpoint separately. -/
theorem Reached.thrown {c : Cut w n k} {reason : Val} {t : State w} (h : Reached p d c)
    (reply : c.production = .throw reason t) :
    beforeJobs w d (n+15) p = .throw reason t ∧
    Machine.runProgram w d (n+15) p = .throw reason t := by
  rw [h.before, h.program, reply]
  exact ⟨rfl, rfl⟩

/-- A successful call initializes only its destination before entering
the remaining schedule with the entire queue and all callback effects. -/
theorem Reached.returned {c : Cut w n k} {v : Val} {t : State w} (h : Reached p d c)
    (reply : c.production = .ok v t) :
    (c.after v t).jobs = t.jobs ∧ (c.after v t).world = t.world ∧
    (c.after v t).cellAt c.result = (t.cellAt c.result).map (fun b => { b with value := some v }) ∧
    beforeJobs w d (n+15) p = Machine.runUnits (n+15) c.rest (c.after v t) := by
  rw [h.before, reply]
  exact ⟨rfl, rfl, t.cellAt_assign_self c.result v, rfl⟩

theorem Reached.exhausted {c : Cut w n k} (h : Reached p d c) (stop : c.production = .fuel) :
    beforeJobs w d (n+15) p = .fuel ∧ Machine.runProgram w d (n+15) p = .fuel := by
  rw [h.before, h.program, stop]
  exact ⟨rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineSites

end
