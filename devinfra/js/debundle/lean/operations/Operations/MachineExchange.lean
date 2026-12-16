module

public import Operations.EffectBridge
public import Operations.MachineConstruction
public import Operations.MachineDenseSpread
public import Operations.MachineReduction
public import Operations.MachineProjection
public import Operations.MachineLocalCall
public import Operations.MachineRegion
public import Operations.OrderedMachine
public import Operations.MachineWriter
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.LinkedPivotCheck

public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World}

theorem append (fuel : Nat) (pre tail : List LinkedUnit) :
    (Machine.runUnits true fuel (pre ++ tail) : M w Unit) =
      (Machine.runUnits true fuel pre >>= fun _ => Machine.runUnits true fuel tail) := by
  induction pre with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.cons_append, Machine.runUnits, ih, bind_assoc]

abbrev EqualRuns (us vs : List LinkedUnit) :=
  ∀ (w : World) n, (Machine.runUnits true (n+8) us : M w Unit) = Machine.runUnits true (n+8) vs

/-- The unchanged suffix and the result of replaying a script must both
agree with the target's captures and support its scope changes. -/
structure Ordered (us vs : List LinkedUnit) : Prop where
  same : SameUnits us vs
  scopes : OrderedMachine.compatible us vs = true

theorem Ordered.runs {us vs : List LinkedUnit} (proof : Ordered us vs) : EqualRuns us vs :=
  fun _ n => OrderedMachine.run_same proof.same proof.scopes n

def checkOrdered (us vs : List LinkedUnit) : Except String (PLift (Ordered us vs)) := do
  let some ⟨same⟩ := sameUnits? us vs | throw "changed suffix"
  if ok : OrderedMachine.compatible us vs then
    return ⟨same, ok⟩
  else throw "unsupported suffix scope"


/-- The unit always initializes a single cell. In particular, it cannot
invoke code, enqueue a job or inspect an earlier suspended activation. -/
structure Write (u : LinkedUnit) where
  cell : Addr
  value : Val
  primitive : ∀ a, value ≠ .obj a
  step : ∀ (w : World) n (s : State w),
    CoreJS.inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) s =
      .ok .normal {s.assign cell value with region := 0}

private theorem literalPrimitive {e : Expr} {v : Val} (lit : e.literalValue? = some v) :
    ∀ obj, v ≠ .obj obj := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst v <;> simp

private def write? : (u : LinkedUnit) → Option (Write u)
  | (id, .decl kind x e, env) => do
    if lexical : kind ≠ .var then
      match lit : e.literalValue?, dest : env.vars.lookup x with
      | some v, some a =>
        return ⟨a, v, literalPrimitive lit, by
          intro w n s
          simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env, OrderedMachine.literal lit]
          rw [SharedPrefix.finish env kind x v (n+3)]
          cases kind with
          | var => contradiction
          | let_ | «const» =>
            simp only [initVar, dest]
            rfl⟩
      | _, _ => none
    else none
  | _ => none

/-- A closed scalar initializer leaves every machine state untouched, including
the continuation and pending jobs. Count its exact cost so a crossing cannot
turn fuel exhaustion into a successful write. -/
structure Scalar (w : World) (e : Expr) where
  value : Val
  cost : Nat
  run : ∀ env k n, (Machine.run true (n+cost) (.expr env e, k) : M w Ret) =
    Machine.run true n (.ret (.val value), k)

namespace Scalar

variable {e a b : Expr}

private def literal {v : Val} (hit : e.literalValue? = some v) : Scalar w e :=
  ⟨v, 1, by
    intro env k n
    cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst hit <;> rfl⟩

/-- Local unary operators do not use the special typeof identifier path
or inspect the heap. Only successful applications supply a value. -/
private def unary (s : State w) (op : UnOp) (safe : localUnaryOperand op a = true)
    (x : Scalar w a) {v : Val} (ok : unop s op x.value = .ok v) : Scalar w (.unary op a) :=
  ⟨v, x.cost + 2, by
    intro env k n
    have enter : (Machine.run true (n + (x.cost + 2)) (.expr env (.unary op a), k) : M w Ret) =
        Machine.run true (n+1+x.cost) (.expr env a, .unaryOperand op :: k) := by
      rw [show n + (x.cost + 2) = n+1+x.cost+1 by omega]
      rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> rfl
    rw [enter, x.run]
    funext t
    have result : unop t op x.value = .ok v := by
      rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> exact ok
    change ((Next.over k <$> guarded (do give (.val (← lift (unop (← getState) op x.value))))) >>=
      Machine.run true n) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, getState, result]
    rfl⟩

/-- [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator):
evaluate the left then right operand. Only use the direct primitive path;
object addition can call user code in ToPrimitive. -/
private def binary (op : BinOp) (x : Scalar w a) (y : Scalar w b)
    (direct : objectAddition op x.value y.value = false) {v : Val}
    (ok : binop op x.value y.value w.hostObject = .ok v) : Scalar w (.binary op a b) :=
  ⟨v, x.cost + y.cost + 3, by
    intro env k n
    rw [show n + (x.cost + y.cost + 3) = n+1+y.cost+1+x.cost+1 by omega]
    change Machine.run true (n+1+y.cost+1+x.cost) (.expr env a, .binaryLeft env op b :: k) = _
    rw [x.run]
    change Machine.run true (n+1+y.cost) (.expr env b, .binaryRight op x.value :: k) = _
    rw [y.run]
    change (Next.over k <$> guarded (do give (.val (← applyBinary (Machine.call true n)
      op x.value y.value)))) >>= Machine.run true n = _
    simp only [applyBinary, direct, Bool.false_eq_true, ↓reduceIte, ok]
    rfl⟩

def check? (s : State w) : (e : Expr) → Option (Scalar w e)
  | .unary op a => do
    if safe : localUnaryOperand op a then
      let x ← check? s a
      match ok : unop s op x.value with
      | .ok _ => return unary s op safe x ok
      | _ => none
    else none
  | .binary op a b => do
    guard (Expr.binary op a b).literalArithmetic
    let x ← check? s a
    let y ← check? s b
    if direct : objectAddition op x.value y.value = false then
      match ok : binop op x.value y.value w.hostObject with
      | .ok _ => return binary op x y direct ok
      | _ => none
    else none
  | e => match hit : e.literalValue? with
    | some _ => some (literal hit)
    | none => none

theorem finish (x : Scalar w e) (env : Env) (kind : DeclKind) (name : Name)
    {n : Nat} (enough : x.cost ≤ n+4) :
    (Machine.execStmt true (n+8) env (.decl kind name e) : M w Flow) =
      ((if kind == .var then writeVar env name x.value else initVar env name x.value) >>=
        fun _ => pure .normal) := by
  change (Machine.run true (n+7) (.expr env e, [.declStmt env kind name]) >>= Ret.flow?) = _
  rw [show n+7 = n+4-x.cost+3+x.cost by omega, x.run, SharedPrefix.finish]

end Scalar

private theorem writeLive {env : Env} {x : Name} {dest : Addr} {s : State w} {old : Val}
    (lookup : env.vars.lookup x = some dest) (active : s.cellAt dest = some ⟨some old, true⟩) (v : Val) :
    writeVar env x v s = .ok () (s.assign dest v) := by
  simp only [writeVar, lookup, M.bind_apply, getState, active]
  rfl

private theorem aliasStep {id : Nat} {kind : DeclKind} {x source : Name} {env : Env} {dest src : Addr}
    (destLookup : env.vars.lookup x = some dest)
    (sourceLookup : env.vars.lookup source = some src) (n : Nat) (s : State w) (v : Val)
    (initialized : (s.cellAt src).bind Binding.value = some v)
    (writable : kind = .var → ∃ old, s.cellAt dest = some ⟨some old, true⟩) :
    CoreJS.inRegion id (Machine.execStmt true (n+8) env (.decl kind x (.var source))) s =
      .ok .normal {s.assign dest v with region := 0} := by
  have readLive (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      readVar env source t = .ok v t := by
    obtain ⟨⟨stored, mutable⟩, cell, valueLive⟩ := Option.bind_eq_some_iff.mp live
    cases stored with
    | none => simp at valueLive
    | some found =>
      have equal : found = v := by simpa [cell] using valueLive
      subst found
      simp [readVar, sourceLookup, M.bind_apply, getState, cell]
      rfl
  unfold CoreJS.inRegion
  simp only [M.bind_apply, modifyState]
  have live : (({s with region := id + 1} : State w).cellAt src).bind Binding.value = some v := by
    simpa [State.cellAt] using initialized
  rw [SharedPrefix.aliasInitializer (readLive _ live) kind x n]
  cases kind with
  | var =>
    obtain ⟨old, active⟩ := writable rfl
    have ready : ({s with region := id + 1} : State w).cellAt dest = some ⟨some old, true⟩ := active
    simp only [BEq.rfl, ↓reduceIte, M.bind_apply, writeLive destLookup ready v]
    rfl
  | let_ | «const» =>
    simp only [initVar, destLookup]
    rfl

/-- A constant call depends on one live binding and its closure in the reached heap. -/
structure ReachedWrite (u : LinkedUnit) (n : Nat) (s : State w) where
  cell : Addr
  source : Addr
  value : Val
  origin : ∀ a, value = .obj a → (s.cellAt source).bind Binding.value = some (.obj a)
  step : ∀ (t : State w), t.cellAt source = s.cellAt source → t.heap = s.heap →
    inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) t =
      .ok .normal {t.assign cell value with region := 0}

/-- The linked call must still target an ordinary non-proxy closure, with
no parameters or allocations, whose entire body returns a number. -/
private def reachedWrite? (n : Nat) (s : State w) : (u : LinkedUnit) → Option (ReachedWrite u n s)
  | (id, .decl .const x (.call (.var f) []), env) => do
    let some src := env.vars.lookup f | none
    let some dest := env.vars.lookup x | none
    if linked : env.vars.lookup f = some src ∧ env.vars.lookup x = some dest ∧ dest ≠ src then
      match cell : s.cellAt src with
      | some ⟨some (.obj a), mutable⟩ =>
        match found : s.objAt a with
        | some o =>
          match plain : o.proxy, code : o.code with
          | none, some (.closure (.mk _ .normal _ [] [.ret (.num value)] _) _ []) =>
            if enough : 8 ≤ n then
              return ⟨dest, src, .num value, by simp, by
                intro t same heap
                let localState := { t with region := id + 1 }
                have live : localState.cellAt src = some ⟨some (.obj a), mutable⟩ := same.trans cell
                have obj : localState.objAt a = some o := by
                  simp only [localState, State.objAt, heap]
                  exact found
                have call := SharedPrefix.constantInitializer linked.1 live obj plain code x (n-8)
                rw [show n-8+16 = n+8 by omega] at call
                unfold CoreJS.inRegion
                simp only [M.bind_apply, modifyState, LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env]
                rw [call]
                simp only [initVar, linked.2.1, M.bind_apply]
                rfl⟩
            else none
          | _, _ => none
        | none => none
      | _ => none
    else none
  | _ => none

/-- A reached initializer may read the listed live bindings and inspect
the existing heap. Its only effect is one cell assignment and the normal
region reset: no allocation, host action, new job or change to a saved
activation. An object reference can only be copied from a declared read. -/
structure LocalEffect (u : LinkedUnit) (n : Nat) (s : State w) where
  reads : List Addr
  cell : Addr
  value : Val
  escape : ∀ a, value = .obj a →
    ∃ src ∈ reads, (s.cellAt src).bind Binding.value = some (.obj a)
  step : ∀ (t : State w), CellsAgree (· ∈ reads) t s → t.heap = s.heap →
    inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) t =
      .ok .normal {t.assign cell value with region := 0}

variable {a b : LinkedUnit} {n : Nat} {s : State w}

/-- A successful [PutValue](https://tc39.es/ecma262/#sec-putvalue) whose only
dependency and only effect is the live target binding. -/
structure BindingWrite (u : LinkedUnit) (n : Nat) (s : State w) where
  cell : Addr
  value : Val
  step : ∀ t : State w, t.cellAt cell = s.cellAt cell →
    inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) t =
      .ok .normal {t.assign cell value with region := 0}

/-- A local allocation may *capture* the written binding. It must neither
read it nor allocate in its region. The value of the binding, heap identity
of any new closures and pending jobs then agree after both orders. -/
theorem commuteBinding (x : BindingWrite a n s)
    (away : x.cell.region ≠ b.id + 1)
    (localStep : Local (b.id+1) (fun c => c.region ≠ x.cell.region)
      (Machine.execStmt true (n+8) b.env b.stmt : M w Flow))
    {f t} (ran : inRegion b.id (Machine.execStmt true (n+8) b.env b.stmt) s = .ok f t) :
    Machine.runUnits true (n+8) [a, b] s = Machine.runUnits true (n+8) [b, a] s := by
  obtain ⟨u, ok, rfl⟩ := inRegion_ok_state ran
  have sees : Sees (b.id+1) (fun c => c.region ≠ x.cell.region)
      {s with region := b.id+1} {s.assign x.cell x.value with region := b.id+1} := by
    refine ⟨rfl, rfl, rfl, ?_, fun c hc => (State.cellAt_assign_other s _ _ c (fun h => hc (h ▸ rfl))).symm⟩
    simp only [State.assign, Array.getElem?_modify, Ne.symm away, away, ↓reduceIte]
  obtain ⟨H, C, rfl, moved⟩ := localStep _ _ _ _ sees ok
  have kept : (s.put (b.id+1) H C).cellAt x.cell = s.cellAt x.cell := by
    simp only [State.cellAt_put, away, ↓reduceIte]
  have first := x.step s rfl
  have last := x.step {(s.put (b.id+1) H C) with region := 0} kept
  change inRegion b.id _ s = .ok f {(s.put (b.id+1) H C) with region := 0} at ran
  have after := inRegion_of (id := b.id) (s := {s.assign x.cell x.value with region := 0}) moved
  have equal : ({(s.put (b.id+1) H C) with region := 0} : State w).assign x.cell x.value =
      {((s.assign x.cell x.value).put (b.id+1) H C) with region := 0} :=
    congrArg (fun u : State w => {u with region := 0}) (State.assign_put s _ _ away H C)
  rw [equal] at last
  obtain ⟨_, _, _⟩ := a
  obtain ⟨_, _, _⟩ := b
  simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at first last ran after
  simp only [Machine.runUnits, M.bind_apply, first, ran, after, last]
  rfl

private theorem put {env : Env} {x : Name} {c : Addr} {old : Val} (linked : env.vars.lookup x = some c)
    (live : s.cellAt c = some ⟨some old, true⟩) (v : Val) (n : Nat) :
    (Machine.run true (n+3) (.ret (.val v), [.assignPut env (.name x), .exprStmt]) >>= Ret.flow?) s =
      .ok .normal (s.assign c v) := by
  change ((Next.over [.exprStmt] <$> guarded (do writeVar env x v; give (.val v))) >>=
    Machine.run true (n+2) >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, writeLive linked live v]
  rfl

private theorem assign {env : Env} {x : Name} {c : Addr} {old : Val} {rhs : Expr} {v : Val}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some old, true⟩)
    (lit : rhs.literalValue? = some v) (n : Nat) :
    Machine.execStmt true (n+8) env (.expr (.assign (.var x) rhs)) s =
      .ok .normal (s.assign c v) := by
  cases rhs <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> exact put linked live _ n

/-- [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator)
on two primitive strings has no conversion hooks. The read must see the
same live binding that the assignment updates. -/
private theorem appendString {env : Env} {x : Name} {c : Addr} {a : String}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some (.str (.text a)), true⟩)
    (b : String) (n : Nat) :
    Machine.execStmt true (n+8) env (.expr (.assignOp (.var x) .add (.str (.text b)))) s =
      .ok .normal (s.assign c (.str (.text (a ++ b)))) := by
  have read : readVar env x s = .ok (.str (.text a)) s := by
    simp only [readVar, linked, M.bind_apply, getState, live]
    rfl
  let next (old : Val) : Next :=
    (.expr env (.str (.text b)), [.assignOpRhs env (.name x) .add old])
  change ((Next.over [.exprStmt] <$> guarded (readVar env x >>= fun old => pure (next old))) >>=
    Machine.run true (n+4) >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
  have done := put linked live (.str (.text (a ++ b))) n
  simp only [M.bind_apply] at done
  exact done

private def bindingWrite? (s : State w) : (n : Nat) → (u : LinkedUnit) → Option (BindingWrite u n s)
  | n, (id, .expr (.assignOp (.var x) .add (.str (.text b))), env) => do
    match linked : env.vars.lookup x with
    | some c =>
      match live : s.cellAt c with
      | some ⟨some (.str (.text a)), true⟩ =>
        return ⟨c, .str (.text (a ++ b)), fun t same =>
          inRegion_of (id := id) (s := t)
            (u := ({t with region := id+1} : State w).assign c (.str (.text (a ++ b))))
            (appendString (s := {t with region := id+1}) linked (same.trans live) b n)⟩
      | _ => none
    | none => none
  | n+3, (id, .ite (.bool true) (.expr (.assign (.var x) e)) _, env) => do
    match linked : env.vars.lookup x, lit : e.literalValue? with
    | some c, some v =>
      match live : s.cellAt c with
      | some ⟨some old, true⟩ =>
        return ⟨c, v, by
          intro t same
          exact inRegion_of (id := id) (s := t)
            (u := ({t with region := id+1} : State w).assign c v)
            (assign (s := {t with region := id+1}) linked (same.trans live) lit n)⟩
      | _ => none
    | _, _ => none
  | _, _ => none

private def bindingPair? (n : Nat) (s : State w) (a b : LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let x ← bindingWrite? s n a
  if ok : x.cell.region ≠ b.id+1 ∧ x.cell.region ≠ 0 then
    let ⟨peer⟩ ← MachineRegion.local? w n (x.cell.region-1) b
    match ran : inRegion b.id (Machine.execStmt true (n+8) b.env b.stmt) s with
    | .ok _ _ => return ⟨by
      rw [show x.cell.region-1+1 = x.cell.region by omega] at peer
      exact commuteBinding x ok.1 peer ran⟩
    | _ => none
  else none

/-- Read/read sharing is harmless, including two aliases of one object. -/
abbrev Independent (x : LocalEffect a n s) (y : LocalEffect b n s) : Prop :=
  x.cell ≠ y.cell ∧ y.cell ∉ x.reads ∧ x.cell ∉ y.reads

theorem commuteIndependent (x : LocalEffect a n s) (y : LocalEffect b n s)
    (safe : Independent x y) :
    Machine.runUnits true (n+8) [a, b] s = Machine.runUnits true (n+8) [b, a] s := by
  have kept (reads : List Addr) (cell : Addr) (value : Val) (free : cell ∉ reads) :
      CellsAgree (· ∈ reads) {s.assign cell value with region := 0} s := by
    intro addr member
    exact State.cellAt_assign_other s cell value addr (fun h => free (h ▸ member))
  have one := x.step s (.refl _ _) rfl
  have two := y.step s (.refl _ _) rfl
  have twoAfter := y.step _ (kept _ _ x.value safe.2.2) rfl
  have oneAfter := x.step _ (kept _ _ y.value safe.2.1) rfl
  obtain ⟨i, stmtA, envA⟩ := a
  obtain ⟨j, stmtB, envB⟩ := b
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at one two twoAfter oneAfter
  have states :
      {({s.assign x.cell x.value with region := 0}).assign y.cell y.value with region := 0} =
        {({s.assign y.cell y.value with region := 0}).assign x.cell x.value with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm x.cell y.cell x.value y.value safe.1)
  simp only [Machine.runUnits, M.bind_apply, one, two, twoAfter, oneAfter]
  rw [states]

def Write.effect (x : Write a) (n : Nat) (s : State w) : LocalEffect a n s :=
  ⟨[], x.cell, x.value, fun a h => (x.primitive a h).elim, fun t _ _ => x.step w n t⟩

def ReachedWrite.effect (x : ReachedWrite a n s) : LocalEffect a n s :=
  ⟨[x.source], x.cell, x.value, fun a h => ⟨x.source, by simp, x.origin a h⟩,
    fun t agree => x.step t (agree _ (by simp))⟩

theorem commuteReached {a b : LinkedUnit} {n : Nat} {s : State w}
    (x : ReachedWrite a n s) (y : Write b)
    (destDifferent : x.cell ≠ y.cell) (sourceDifferent : x.source ≠ y.cell) :
    (Machine.runUnits true (n+8) [a, b] : M w Unit) s =
      Machine.runUnits true (n+8) [b, a] s := by
  apply commuteIndependent x.effect (y.effect n s)
  exact ⟨destDifferent, by simp [ReachedWrite.effect, Write.effect, Ne.symm sourceDifferent],
    by simp [Write.effect]⟩

/-- A linked identifier initializer reads its source via
[GetValue](https://tc39.es/ecma262/#sec-getvalue). For a hoisted var,
[PutValue](https://tc39.es/ecma262/#sec-putvalue) also consults the
destination binding. Require a live mutable cell and keep it in the
footprint; lexical initialization only needs the source. -/
private def aliasEffect? (n : Nat) (s : State w) : (u : LinkedUnit) → Option (LocalEffect u n s)
  | (id, .decl kind x (.var source), env) => do
    let some dest := env.vars.lookup x | none
    let some src := env.vars.lookup source | none
    let some v := (s.cellAt src).bind Binding.value | none
    if linked : env.vars.lookup x = some dest ∧ env.vars.lookup source = some src ∧
        (s.cellAt src).bind Binding.value = some v then
      if lexical : kind ≠ .var then
        return ⟨[src], dest, v, fun _ eq => ⟨src, by simp, eq ▸ linked.2.2⟩, fun t agree _ =>
          aliasStep linked.1 linked.2.1 n t v (by rw [agree src (by simp), linked.2.2])
            (fun h => (lexical h).elim)⟩
      else
        match ready : s.cellAt dest with
        | some ⟨some old, true⟩ =>
          return ⟨[src, dest], dest, v, fun _ eq => ⟨src, by simp, eq ▸ linked.2.2⟩, fun t agree _ =>
            aliasStep linked.1 linked.2.1 n t v (by rw [agree src (by simp), linked.2.2])
              (fun _ => ⟨old, (agree dest (by simp)).trans ready⟩)⟩
        | _ => none
    else none
  | _ => none

/-- A scalar has no input bindings. [PutValue](https://tc39.es/ecma262/#sec-putvalue)
on a hoisted var still requires a live, mutable destination, so keep that
binding in the reads. Lexical initialization needs no such read. -/
private def scalarEffect? (n : Nat) (s : State w) : (u : LinkedUnit) → Option (LocalEffect u n s)
  | (id, .decl kind name e, env) => do
    let scalar ← Scalar.check? s e
    match dest : env.vars.lookup name with
    | some cell =>
      if ok : scalar.cost ≤ n+4 ∧ (scalar.value matches .obj _) = false then
        have primitive (a : Addr) (h : scalar.value = .obj a) : False := by
          have := ok.2
          simp [h] at this
        have finish := scalar.finish env kind name ok.1
        if lexical : kind ≠ .var then
          return ⟨[], cell, scalar.value, fun a h => (primitive a h).elim, by
            intro t _ _
            simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, finish]
            cases kind with
            | var => contradiction
            | let_ | «const» =>
              simp only [initVar, dest]
              rfl⟩
        else
          match live : s.cellAt cell with
          | some ⟨some old, true⟩ =>
            return ⟨[cell], cell, scalar.value, fun a h => (primitive a h).elim, by
              intro t same _
              have active : ({t with region := id+1} : State w).cellAt cell = some ⟨some old, true⟩ :=
                (same cell (by simp)).trans live
              simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, finish]
              have varKind : kind = .var := by cases kind <;> simp_all
              simp only [varKind, BEq.rfl, ↓reduceIte, CoreJS.inRegion, M.bind_apply, modifyState]
              rw [writeLive dest active]
              rfl⟩
          | _ => none
      else none
    | none => none
  | _ => none

/-- A projected value may be stored only when its evaluation fits the
actual remaining fuel. The var write itself observes the destination. -/
private def projectedEffect? (contract : MachineProjection.Contract w) (n : Nat) (s : State w) :
    (u : LinkedUnit) → Option (LocalEffect u n s)
  | (id, .decl kind x e, env) => do
    let p ← MachineProjection.project contract s env e
    let some dest := env.vars.lookup x | none
    if linked : env.vars.lookup x = some dest then
      if enough : p.cost ≤ n + 4 then
        if primitive : (p.value matches .obj _) = false then
          let reads := if kind == .var then dest :: p.cells else p.cells
          let ⟨live⟩ ← (show Option (PLift (kind = .var → ∃ old, s.cellAt dest = some ⟨some old, true⟩)) from
            if var : kind = .var then
              match s.cellAt dest with
              | some ⟨some old, true⟩ => some ⟨fun _ => ⟨old, rfl⟩⟩
              | _ => none
            else some ⟨fun h => (var h).elim⟩)
          return ⟨reads, dest, p.value, fun a h => by rw [h] at primitive; contradiction, by
            intro t agree heap
            let u := {t with region := id + 1}
            have keep : CellsAgree (· ∈ p.cells) u s := by
              intro c mem
              apply agree c
              unfold reads
              split <;> simp [mem]
            have projected := (p.replay u keep heap).declaration kind x (n + 4 - p.cost)
            rw [show n + 4 - p.cost + 3 + p.cost + 1 = n + 8 by omega] at projected
            simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion, M.bind_apply, modifyState]
            erw [projected]
            cases kind with
            | var =>
              obtain ⟨old, active⟩ := live rfl
              have writable : u.cellAt dest = some ⟨some old, true⟩ :=
                (agree dest (by simp [reads])).trans active
              simp only [BEq.rfl, ↓reduceIte, M.bind_apply, writeLive linked writable p.value]
              rfl
            | let_ | «const» =>
              simp only [initVar, linked]
              rfl⟩
        else none
      else none
    else none
  | _ => none

def effect? (n : Nat) (s : State w) (u : LinkedUnit) : Option (LocalEffect u n s) :=
  scalarEffect? n s u <|> aliasEffect? n s u <|> ((reachedWrite? n s u).map (·.effect))

/-- Lift the structural non-conflict rule to the suspending machine.
The two LocalEffects supply the actual step at the reached state. -/
theorem commuteFootprints (B : UnitSummaries) (i j : Nat)
    (x : LocalEffect a n s) (y : LocalEffect b n s)
    (left : EffectBridge.Covers B i a x.cell x.reads)
    (right : EffectBridge.Covers B j b y.cell y.reads)
    (linked : EffectBridge.Resolves a.env (B.stmt i) b.env (B.stmt j))
    (clear : B.conflict i j = false) :
    Machine.runUnits true (n+8) [a, b] s = Machine.runUnits true (n+8) [b, a] s :=
  commuteIndependent x y (EffectBridge.separate left right linked clear)

private def checkRows? (B : UnitSummaries) (i j : Nat)
    (x : LocalEffect a n s) (y : LocalEffect b n s) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let ⟨safe⟩ ← EffectBridge.check? B i j a b x.cell y.cell x.reads y.reads
  return ⟨commuteIndependent x y safe⟩

private def independent? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (a b : LinkedUnit) (n : Nat) (s : State w) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let x ← effect? n s a <|> projectedEffect? contract n s a
  let y ← effect? n s b <|> projectedEffect? contract n s b
  if let some B := rows then
    checkRows? B a.id b.id x y
  else
    if a.env.vars == b.env.vars then
      if let (some left, some right) := (EffectBridge.derive? a.stmt, EffectBridge.derive? b.stmt) then
        return ← checkRows? [left, right] 0 1 x y
    if safe : Independent x y then return ⟨commuteIndependent x y safe⟩ else none

/-- Check one successful pair at the reached state. Region commutation
supplies the opposite order, including the same heap and pending jobs. -/
private def regions? (contract : MachineProjection.Contract w) (n : Nat) (s : State w) (a b : LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let reduce (peer : Nat) (u : LinkedUnit) : Option (MachineReduction.Reduction peer s n u) :=
    match MachineRegion.local? w n peer u <|> MachineLocalCall.local? w n peer u with
    | some ⟨frame⟩ => some ⟨_, frame, fun _ _ => rfl⟩
    | none => MachineDenseSpread.reduce? peer s n u <|> do
      let ⟨read⟩ ← contract.constructorRead
      MachineConstruction.reduce? read s peer n u
  let left ← reduce b.id a
  let right ← reduce a.id b
  if diff : a.id ≠ b.id then
    match first : CoreJS.inRegion a.id left.action s with
    | .ok _ t =>
      match second : CoreJS.inRegion b.id right.action t with
      | .ok _ _ => return ⟨MachineReduction.commute left right diff first second⟩
      | _ => none
    | _ => none
  else none

/-- The call executes once in the proof of independence; its complete
post-state, including the activation's bindings, commutes with the write. -/
theorem commuteWriter (x : Write a)
    (free : MachineWriter.Independent x.cell {s with region := b.id+1} n b.env b.stmt) :
    Machine.runUnits true (n+8) [a,b] s = Machine.runUnits true (n+8) [b,a] s := by
  obtain ⟨t, before, after⟩ := free x.value
  have one := x.step w n s
  have two := inRegion_of (s := s) (id := b.id) before
  have left := inRegion_of (s := {s.assign x.cell x.value with region := 0}) (id := b.id) after
  have right := x.step w n {t with region := 0}
  obtain ⟨_, _, _⟩ := a
  obtain ⟨_, _, _⟩ := b
  simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at one two left right
  simp only [Machine.runUnits, M.bind_apply, one, two, left, right]
  rfl

private def writerPair? (n : Nat) (s : State w) (a b : LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) [a,b] s =
      Machine.runUnits true (n+8) [b,a] s)) := do
  let x ← write? a
  let ⟨free⟩ ← MachineWriter.check? x.cell {s with region := b.id+1} n b.env b.stmt
  return ⟨commuteWriter x free⟩

/-- At the reached state even the region reset must be a no-op. -/
private def skipUndefined? (n : Nat) (s : State w) (u : LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) [u] s = .ok () s)) := do
  let .decl .var _ .undef := u.stmt | none
  let x ← effect? n s u
  if ok : s.region = 0 ∧ x.value = .undef ∧ s.cellAt x.cell = some ⟨some .undef, true⟩ then
    return ⟨by
      have step := x.step s (.refl _ _) rfl
      rw [ok.2.1, State.assign_same ok.2.2 (value := .undef) rfl] at step
      have reset : {s with region := 0} = s := by rw [← ok.1]
      rw [reset] at step
      obtain ⟨id, stmt, env⟩ := u
      simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at step
      simp only [Machine.runUnits, M.bind_apply, step]
      rfl⟩
  else none

/-- Run the call once. The second identity check uses its actual returned state,
including any queued continuation. The layout proof checks isolation separately. -/
private def skipAcrossCall? (n : Nat) (s : State w) (a b : LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let .decl _ _ (.call (.var _) _) := b.stmt | none
  let ⟨before⟩ ← skipUndefined? n s a
  match ran : Machine.runUnits true (n+8) [b] s with
  | .ok () t =>
    let ⟨after⟩ ← skipUndefined? n t a
    return ⟨by
      change Machine.runUnits true (n+8) ([a] ++ [b]) s = Machine.runUnits true (n+8) ([b] ++ [a]) s
      rw [append, append]
      simp only [M.bind_apply, before, ran, after]⟩
  | _ => none

/-- Only the two exchanged units have to be total. The surrounding
schedule can suspend, throw, stop or leave work in the FIFO. -/
theorem commute {a b : LinkedUnit} (x : Write a) (y : Write b) (different : x.cell ≠ y.cell)
    (pre tail : List LinkedUnit) (n : Nat) :
    (Machine.runUnits true (n+8) (pre ++ a :: b :: tail) : M w Unit) =
      Machine.runUnits true (n+8) (pre ++ b :: a :: tail) := by
  rw [append, append]
  apply M.bind_congr rfl
  intro _
  funext s
  change Machine.runUnits true (n+8) ([a, b] ++ tail) s =
    Machine.runUnits true (n+8) ([b, a] ++ tail) s
  have same := commuteIndependent (x.effect n s) (y.effect n s)
    ⟨different, by simp [Write.effect], by simp [Write.effect]⟩
  simp only [append, M.bind_apply, same]

/-- A literal exchange needs no execution of the prefix, even when
the caller only wants equality at a particular state and bound. -/
private def literalStep? (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (PLift (EqualRuns (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))) := do
  let x ← write? a
  let y ← write? b
  if different : x.cell ≠ y.cell then
    return ⟨fun _ n => commute x y different pre tail n⟩
  else none

/-- Replay the same adjacent exchanges whether we observe the whole
machine function or its result at one state and bound. After the last
swap, check the actual target's captures and scope compatibility. -/
private def replay.{u} {α : Type u} (observe : List LinkedUnit → α)
    (project : ∀ {us vs}, EqualRuns us vs → observe us = observe vs)
    (step : ∀ (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit),
      Option (PLift (observe (pre ++ a :: b :: tail) = observe (pre ++ b :: a :: tail))))
    (us vs : List LinkedUnit) (script : List Nat) : Option (PLift (observe us = observe vs)) :=
  go us script
where
  go (current : List LinkedUnit) : List Nat → Option (PLift (observe current = observe vs))
    | [] => do
      let ⟨ordered⟩ ← (checkOrdered current vs).toOption
      return ⟨project ordered.runs⟩
    | index :: rest => do
      let ⟨pre, a, b, tail, cut⟩ ← ExchangeScript.position? current index
      let ⟨swap⟩ ← step pre a b tail
      let ⟨more⟩ ← go (pre ++ b :: a :: tail) rest
      return ⟨(congrArg observe cut).trans (swap.trans more)⟩

/-- Conditional exchanges use the state reached by the current prefix.
Supplied rows, even an empty table, require the footprint proof at every
crossing and disable the literal, array and call shortcuts. -/
private def reachedStep? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (n : Nat) (initial : State w)
    (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (PLift (Machine.runUnits true (n+8) (pre ++ a :: b :: tail) initial =
      Machine.runUnits true (n+8) (pre ++ b :: a :: tail) initial)) := do
  if rows.isNone then
    if let some ⟨same⟩ := literalStep? pre a b tail then
      return ⟨congrFun (same w n) initial⟩
  match ran : Machine.runUnits true (n+8) pre initial with
  | .ok () reached =>
    let ⟨pair⟩ ← independent? contract rows a b n reached <|> (do
      guard rows.isNone
      regions? contract n reached a b <|> bindingPair? n reached a b <|>
        ((bindingPair? n reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩) <|>
      writerPair? n reached a b <|>
        ((writerPair? n reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩) <|>
        skipAcrossCall? n reached a b <|>
        (skipAcrossCall? n reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩)
    return ⟨by
      change Machine.runUnits true (n+8) (pre ++ ([a, b] ++ tail)) initial =
        Machine.runUnits true (n+8) (pre ++ ([b, a] ++ tail)) initial
      rw [append, append (n+8) pre ([b, a] ++ tail)]
      simp only [M.bind_apply, ran, append (n+8) [a, b] tail,
        append (n+8) [b, a] tail, pair]⟩
  | _ => none

private def schedule? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (us vs : List LinkedUnit) (n : Nat) (initial : State w)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Option (PLift (Machine.runUnits true (n+8) us initial =
      Machine.runUnits true (n+8) vs initial)) := do
  replay (fun units => Machine.runUnits true (n+8) units initial)
    (fun same => congrFun (same w n) initial) (reachedStep? contract rows n initial) us vs (← plan)

/-- Check every crossing against the supplied rows, indexed by source
unit id. Even a literal pair must pass the summary and conflict checks.
Unchanged units are not certified. The result is equality of the complete
machine executions at this initial state and bound. -/
def checkFootprintSchedule? (rows : UnitSummaries) (us vs : List LinkedUnit)
    (n : Nat) (initial : State w) :=
  schedule? .empty (some rows) us vs n initial

/-- Infer summaries for reached lexical exchanges within a common scope.
Retain the universal literal fast path and concrete cross-scope/call proofs. -/
def checkSchedule? (us vs : List LinkedUnit) (n : Nat) (initial : State w)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs)
    (contract : MachineProjection.Contract w := .empty) :=
  schedule? contract none us vs n initial plan

/-- Universal literal exchange script, checked against final captures and
suffix scopes. Conditional reads use `checkSchedule?` instead. -/
def checkStatic? (us vs : List LinkedUnit) (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Option (PLift (EqualRuns us vs)) := do
  let run := fun (units : List LinkedUnit) (w : World) (n : Nat) =>
    (Machine.runUnits true (n+8) units : M w Unit)
  let ⟨same⟩ ← replay run (fun h => funext fun w => funext (h w))
    (fun pre a b tail => do
      let ⟨step⟩ ← literalStep? pre a b tail
      return ⟨funext fun w => funext (step w)⟩) us vs (← plan)
  return ⟨fun w n => congrFun (congrFun same w) n⟩

end EsmSplit.Approaches.Operations.MachineExchange
