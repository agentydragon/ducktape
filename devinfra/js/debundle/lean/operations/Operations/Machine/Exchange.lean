module

public import Operations.EffectBridge
public import Operations.Machine.Construction
public import Operations.Machine.DenseSpread
public import Operations.Machine.Reduction
public import Operations.Machine.Projection
public import Operations.Machine.LocalCall
public import Operations.Machine.Region
public import Operations.Machine.StringAppend
public import Operations.Machine.Segments
public import Operations.Machine.Writer
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.Equivalence.UnitMatch

public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World}

/-- The unit always initializes a single cell. In particular, it cannot
invoke code, enqueue a job or inspect an earlier suspended activation. -/
structure Write (u : LinkedUnit) where
  cell : Addr
  value : Val
  resolved : ∃ kind x e, u.stmt = .decl kind x e ∧ kind ≠ .var ∧
    u.env.vars.lookup x = some cell ∧ e.literalValue? = some value
  primitive : ∀ a, value ≠ .obj a
  budget : ∀ (w : World) n (s : State w),
    CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s =
      if n < 2 then .fuel else .ok .normal {s.assign cell value with region := 0}

theorem Write.step {u : LinkedUnit} (x : Write u) (w : World) (n : Nat) (s : State w) :
    CoreJS.inRegion u.id (Machine.execStmt (n+8) u.env u.stmt) s =
      .ok .normal {s.assign x.cell x.value with region := 0} := by
  rw [x.budget w (n+6), ite_eq_right (by omega)]

theorem literalPrimitive {e : Expr} {v : Val} (lit : e.literalValue? = some v) :
    ∀ obj, v ≠ .obj obj := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst v <;> simp

/-- A resolved alias still depends on the reached state. Only the
literal branch supplies an unconditional write. -/
def writeWith? : (u : LinkedUnit) → (lookup : Name → Option Addr) →
    (∀ x, lookup x = u.env.vars.lookup x) → Option (Write u)
  | (id, .decl kind x e, env), lookup, exactLookup => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let some v := e.literalValue?.attach | none
    let some dest := (lookup x).attach | none
    return ⟨dest.val, v.val, ⟨kind, x, e, rfl, lex, (exactLookup x).symm.trans dest.property, v.property⟩, literalPrimitive v.property, fun _ n s =>
      SharedPrefix.literalWrite (s := s) (id := id) lex
        ((exactLookup x).symm.trans dest.property) v.property n⟩
  | _, _, _ => none

def write? (u : LinkedUnit) : Option (Write u) :=
  writeWith? u (fun x => u.env.vars.lookup x) (fun _ => rfl)

theorem writeWith_eq (u : LinkedUnit) (lookup : Name → Option Addr)
    (correct : ∀ x, lookup x = u.env.vars.lookup x) : writeWith? u lookup correct = write? u := by
  have h : (fun x => u.env.vars.lookup x) = lookup := (funext correct).symm
  cases h
  rfl

/-- A closed scalar initializer leaves every machine state untouched, including
the continuation and pending jobs. Count its exact cost so a crossing cannot
turn fuel exhaustion into a successful write. -/
structure Scalar (w : World) (e : Expr) where
  value : Val
  cost : Nat
  run : ∀ env k n, (Machine.run (n+cost) (.expr env e, k) : M w Ret) =
    Machine.run n (.ret (.val value), k)

namespace Scalar

variable {e a : Expr}

private def literal {v : Val} (hit : e.literalValue? = some v) : Scalar w e :=
  ⟨v, 1, OrderedMachine.literalStep hit⟩

/-- Local unary operators do not use the special typeof identifier path
or inspect the heap. Only successful applications supply a value. -/
private def unary (s : State w) (op : UnOp) (safe : localUnaryOperand op a = true)
    (x : Scalar w a) {v : Val} (ok : unop s op x.value = .ok v) : Scalar w (.unary op a) :=
  ⟨v, x.cost + 2, by
    intro env k n
    have enter : (Machine.run (n + (x.cost + 2)) (.expr env (.unary op a), k) : M w Ret) =
        Machine.run (n+1+x.cost) (.expr env a, .unaryOperand op :: k) := by
      rw [show n + (x.cost + 2) = n+1+x.cost+1 by omega]
      rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> rfl
    rw [enter, x.run]
    funext t
    have result : unop t op x.value = .ok v := by
      rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> exact ok
    change ((Next.over k <$> guarded (do give (.val (← lift (unop (← getState) op x.value))))) >>=
      Machine.run n) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, getState, result]
    rfl⟩

private theorem reads (x : Scalar w e) (t : State w) (env : Env) :
    MachineProjection.Reads t env e x.cost x.value :=
  fun k n => congrFun (x.run env k n) t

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
    let ⟨v, ok⟩ ← MachineProjection.directBinary? w op x.value y.value
    return ⟨v, x.cost + y.cost + 3, by
      intro env k n
      funext t
      exact MachineProjection.Reads.binary (x.reads t env) (y.reads t env)
        (fun m => congrFun (ok (Machine.call m)) t) k n⟩
  | e => match hit : e.literalValue? with
    | some _ => some (literal hit)
    | none => none

theorem finish (x : Scalar w e) (env : Env) (kind : DeclKind) (name : Name)
    {n : Nat} (enough : x.cost ≤ n+4) :
    (Machine.execStmt (n+8) env (.decl kind name e) : M w Flow) =
      ((if kind == .var then writeVar env name x.value else initVar env name x.value) >>=
        fun _ => pure .normal) := by
  change (Machine.run (n+7) (.expr env e, [.declStmt env kind name]) >>= Ret.flow?) = _
  rw [show n+7 = n+4-x.cost+3+x.cost by omega, x.run, SharedPrefix.finish]

end Scalar

private theorem aliasStep {id : Nat} {kind : DeclKind} {x source : Name} {env : Env} {dest src : Addr}
    (destLookup : env.vars.lookup x = some dest)
    (sourceLookup : env.vars.lookup source = some src) (n : Nat) (s : State w) (v : Val)
    (initialized : (s.cellAt src).bind Binding.value = some v)
    (writable : kind = .var → ∃ old, s.cellAt dest = some ⟨some old, true⟩) :
    CoreJS.inRegion id (Machine.execStmt (n+8) env (.decl kind x (.var source))) s =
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
    simp only [BEq.rfl, ↓reduceIte, M.bind_apply, SharedPrefix.writeLive destLookup ready v]
    rfl
  | let_ | «const» =>
    simp only [initVar, destLookup]
    rfl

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
    inRegion u.id (Machine.execStmt (n+8) u.env u.stmt) t =
      .ok .normal {t.assign cell value with region := 0}

variable {a b : LinkedUnit} {n : Nat} {s : State w}

/-- A successful [PutValue](https://tc39.es/ecma262/#sec-putvalue) whose only
dependency and only effect is the live target binding. -/
structure BindingWrite (u : LinkedUnit) (n : Nat) (s : State w) where
  cell : Addr
  value : Val
  step : ∀ t : State w, t.cellAt cell = s.cellAt cell →
    inRegion u.id (Machine.execStmt (n+8) u.env u.stmt) t =
      .ok .normal {t.assign cell value with region := 0}

/-- A local allocation may *capture* the written binding. It must neither
read it nor allocate in its region. The value of the binding, heap identity
of any new closures and pending jobs then agree after both orders. -/
theorem commuteBinding (x : BindingWrite a n s)
    (away : x.cell.region ≠ b.id + 1)
    (localStep : Local (b.id+1) (fun c => c.region ≠ x.cell.region)
      (Machine.execStmt (n+8) b.env b.stmt : M w Flow))
    {f t} (ran : inRegion b.id (Machine.execStmt (n+8) b.env b.stmt) s = .ok f t) :
    Machine.runUnits (n+8) [a, b] s = Machine.runUnits (n+8) [b, a] s := by
  obtain ⟨u, ok, rfl⟩ := inRegion_ok_state ran
  have sees : Sees (b.id+1) (fun c => c.region ≠ x.cell.region)
      {s with region := b.id+1} {s.assign x.cell x.value with region := b.id+1} := by
    refine ⟨rfl, rfl, rfl, ?_, fun c hc => (State.cellAt_assign_other s _ _ c (fun h => hc (h ▸ rfl))).symm⟩
    simp only [State.assign, Array.getElem?_modify, away, ↓reduceIte]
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

private def bindingWrite? (s : State w) : (n : Nat) → (u : LinkedUnit) → Option (BindingWrite u n s)
  | n+3, (id, .ite (.bool true) (.expr (.assign (.var x) e)) _, env) => do
    match linked : env.vars.lookup x, lit : e.literalValue? with
    | some c, some v =>
      match live : s.cellAt c with
      | some ⟨some old, true⟩ =>
        return ⟨c, v, by
          intro t same
          have assign := SharedPrefix.assignBudget (s := {t with region := id+1})
            linked (same.trans live) lit (n+8)
          rw [ite_eq_right (show ¬n+8 < 8 by omega)] at assign
          -- The literal condition takes three transitions before entering the assignment.
          exact inRegion_of (id := id) (s := t)
            (u := ({t with region := id+1} : State w).assign c v) assign⟩
      | _ => none
    | _, _ => none
  | n, u => do
    let write ← MachineStringAppend.write? s u
    return ⟨write.cell, write.value, fun t same => by
      simpa only [ite_eq_right (show ¬n+8 < 8 by omega)] using write.run t same (n+8)⟩

private def bindingPair? (n : Nat) (s : State w) (a b : LinkedUnit) :
    Option (PLift (Machine.runUnits (n+8) [a, b] s =
      Machine.runUnits (n+8) [b, a] s)) := do
  let x ← bindingWrite? s n a
  if ok : x.cell.region ≠ b.id+1 ∧ x.cell.region ≠ 0 then
    let ⟨peer⟩ ← MachineRegion.local? w n (x.cell.region-1) b
    match ran : inRegion b.id (Machine.execStmt (n+8) b.env b.stmt) s with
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
    Machine.runUnits (n+8) [a, b] s = Machine.runUnits (n+8) [b, a] s := by
  obtain ⟨_, _, _⟩ := a
  obtain ⟨_, _, _⟩ := b
  exact commuteBindingWrites safe x.step y.step

def Write.effect (x : Write a) (n : Nat) (s : State w) : LocalEffect a n s :=
  ⟨[], x.cell, x.value, fun a h => (x.primitive a h).elim, fun t _ _ => x.step w n t⟩

/-- A linked identifier initializer reads its source via
[GetValue](https://tc39.es/ecma262/#sec-getvalue). For a hoisted var,
[PutValue](https://tc39.es/ecma262/#sec-putvalue) also consults the
destination binding. Require a live mutable cell and keep it in the
footprint; lexical initialization only needs the source. -/
private def aliasEffect? (n : Nat) (s : State w) : (u : LinkedUnit) → Option (LocalEffect u n s)
  | (id, .decl kind x (.var source), env) => do
    let ⟨dest, destLookup⟩ ← (env.vars.lookup x).attach
    let ⟨src, srcLookup⟩ ← (env.vars.lookup source).attach
    let ⟨v, live⟩ ← ((s.cellAt src).bind Binding.value).attach
    if lexical : kind ≠ .var then
      return ⟨[src], dest, v, fun _ eq => ⟨src, by simp, eq ▸ live⟩, fun t agree _ =>
        aliasStep destLookup srcLookup n t v (by rw [agree src (by simp), live])
          (fun h => (lexical h).elim)⟩
    else
      match ready : s.cellAt dest with
      | some ⟨some old, true⟩ =>
        return ⟨[src, dest], dest, v, fun _ eq => ⟨src, by simp, eq ▸ live⟩, fun t agree _ =>
          aliasStep destLookup srcLookup n t v (by rw [agree src (by simp), live])
            (fun _ => ⟨old, (agree dest (by simp)).trans ready⟩)⟩
      | _ => none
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
              rw [SharedPrefix.writeLive dest active scalar.value]
              rfl⟩
          | _ => none
      else none
    | none => none
  | _ => none

/-- A declaration with a stable cutoff on the whole read frame. In particular,
a peer write cannot turn exhaustion into success (or vice versa). -/
structure Framed (u : LinkedUnit) (s : State w) where
  reads : List Addr
  cell : Addr
  value : Val
  threshold : Nat
  escape : ∀ a, value = .obj a →
    ∃ src ∈ reads, (s.cellAt src).bind Binding.value = some (.obj a)
  step : ∀ fuel (t : State w), CellsAgree (· ∈ reads) t s → t.heap = s.heap →
    inRegion u.id (Machine.execStmt fuel u.env u.stmt) t =
      if fuel < threshold then .fuel else .ok .normal {t.assign cell value with region := 0}

def Framed.effect (x : Framed a s) (enough : x.threshold ≤ n+8) : LocalEffect a n s :=
  ⟨x.reads, x.cell, x.value, x.escape, fun t agree heap => by
    rw [x.step _ t agree heap, ite_eq_right (Nat.not_lt.mpr enough)]⟩

/-- The call reads its closure and the cells in the checked return expression. -/
@[expose] def Framed.constantCall {ready : State u} {env f} (c : SharedPrefix.Callee ready env f)
    {dst x} (target : env.vars.lookup x = some dst) (id : Nat) (s : State w)
    (same : MachineProjection.Preserves ready (c.src :: c.summary.cells) s) (found : s.objAt c.fn = some c.obj) :
    Framed (id, .decl .const x (.call (.var f) []), env) s :=
  ⟨c.src :: c.summary.cells, dst, c.summary.value, c.summary.cost+12, fun a h => (c.primitive a h).elim, by
    intro fuel t agree heap
    apply c.step target id fuel (fun a mem => (agree a mem).trans (same a mem))
    change (t.heap[c.fn.region]?).bind (·[c.fn.index]?) = _
    rw [heap]
    exact found⟩

/-- Assignment observes the entire destination binding. Lexical initialization
does not read its previous value. Both execute at the original machine fuel. -/
@[expose] def Framed.declaration {id dest kind env name e}
    (p : MachineProjection.Projection s env e) (linked : env.vars.lookup name = some dest)
    (live : kind = DeclKind.var → ∃ old, s.cellAt dest = some ⟨some old, true⟩)
    (escape : ∀ a, p.value = .obj a →
      ∃ src ∈ p.cells, (s.cellAt src).bind Binding.value = some (.obj a)) :
    Framed (id, .decl kind name e, env) s :=
  let reads := if kind == .var then dest :: p.cells else p.cells
  have sub : ∀ c ∈ p.cells, c ∈ reads := by
    intro c mem
    unfold reads
    split <;> simp [mem]
  ⟨reads, dest, p.value, p.cost + 3, by
    intro a h
    obtain ⟨src, mem, value⟩ := escape a h
    exact ⟨src, sub src mem, value⟩, by
    intro fuel t agree heap
    have writable : kind = .var → ∃ old, t.cellAt dest = some ⟨some old, true⟩ := by
      intro var
      obtain ⟨old, active⟩ := live var
      exact ⟨old, (agree dest (by simp [reads, var])).trans active⟩
    exact MachineProjection.Reads.declarationBudget
      (p.replay {t with region := id+1} (agree.mono sub) heap) linked writable fuel⟩

abbrev Framed.Independent (x : Framed a s) (y : Framed b s) : Prop :=
  x.cell ≠ y.cell ∧ y.cell ∉ x.reads ∧ x.cell ∉ y.reads

/-- Every row starts with the same fuel. A single short row exhausts both
orders, even when it is the second row in just one order. -/
theorem Framed.commute (x : Framed a s) (y : Framed b s)
    (safe : x.Independent y) (fuel : Nat) :
    Machine.runUnits fuel [a,b] s = Machine.runUnits fuel [b,a] s := by
  obtain ⟨_, _, _⟩ := a
  obtain ⟨_, _, _⟩ := b
  have kept (reads : List Addr) (cell : Addr) (value : Val) (free : cell ∉ reads) :
      CellsAgree (· ∈ reads) {s.assign cell value with region := 0} s :=
    fun c mem => s.cellAt_assign_other cell value c (fun h => free (h ▸ mem))
  have states :
      {({s.assign x.cell x.value with region := 0}).assign y.cell y.value with region := 0} =
        {({s.assign y.cell y.value with region := 0}).assign x.cell x.value with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State w => {t with region := 0}) (s.assign_comm x.cell y.cell x.value y.value safe.1)
  have left := x.step fuel s (.refl _ _) rfl
  have right := y.step fuel s (.refl _ _) rfl
  have last := y.step fuel _ (kept _ _ x.value safe.2.2) rfl
  have other := x.step fuel _ (kept _ _ y.value safe.2.1) rfl
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at left right last other
  by_cases low : fuel < x.threshold <;> by_cases short : fuel < y.threshold <;>
    simp only [Machine.runUnits, M.bind_apply, left, right, last, other, low, short, ↓reduceIte, states]

/-- Projections may depend on the world. Instantiate both frames at the
same reached state, without requiring their values to agree across worlds. -/
theorem commuteFramedFor {worlds : World → Prop} {ready : State World.probe}
    (rows : ∀ w, worlds w → ∀ d, ∃ (x : Framed a (linkState w d ready))
      (y : Framed b (linkState w d ready)), x.Independent y) :
    ∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel [a,b] (linkState w d ready) =
      Machine.runUnits fuel [b,a] (linkState w d ready) := by
  intro w hw d fuel
  obtain ⟨x, y, safe⟩ := rows w hw d
  exact x.commute y safe fuel

/-- Produce the complete frame before specializing it to a particular
startup budget. Check the linked destination in the reached store. -/
def framed? (contract : MachineProjection.Contract w) (s : State w) :
    (u : LinkedUnit) → Option (Framed u s)
  | (id, .decl kind x e, env) => do
    let p ← MachineProjection.project contract s env e
    let ⟨dest, linked, access⟩ ← MachineProjection.destination? s env x kind
    if primitive : (p.value matches .obj _) = false then
      return Framed.declaration p linked access.live (by
        intro a h
        rw [h] at primitive
        contradiction)
    else none
  | _ => none

/-- The fixed-fuel path keeps its established admission bound. The shared frame
supplies the actual machine step once the budget clears its threshold. -/
private def constantEffect? (n : Nat) (s : State w) : (u : LinkedUnit) → Option (LocalEffect u n s)
  | (id, .decl .const x (.call (.var f) []), env) => do
    let c ← SharedPrefix.callee? s env f
    let ⟨dest, target⟩ ← (env.vars.lookup x).attach
    guard (dest != c.src)
    guard (8 ≤ n)
    if enough : c.summary.cost+12 ≤ n+8 then
      return (Framed.constantCall c target id s (fun _ _ => rfl) c.found).effect enough
    else none
  | _ => none

theorem commuteReached {n : Nat} (x : Framed a s) (y : Write b)
    (enough : x.threshold ≤ n+8) (apart : x.cell ≠ y.cell) (kept : y.cell ∉ x.reads) :
    Machine.runUnits (n+8) [a,b] s = Machine.runUnits (n+8) [b,a] s :=
  commuteIndependent (x.effect enough) (y.effect n s) ⟨apart, kept, by simp [Write.effect]⟩

private def projectedEffect? (contract : MachineProjection.Contract w) (n : Nat) (s : State w)
    (u : LinkedUnit) : Option (LocalEffect u n s) := do
  let row ← framed? contract s u
  if enough : row.threshold ≤ n + 8 then return row.effect enough
  else none

def effect? (n : Nat) (s : State w) (u : LinkedUnit) : Option (LocalEffect u n s) :=
  scalarEffect? n s u <|> aliasEffect? n s u <|> constantEffect? n s u

/-- Lift the structural non-conflict rule to the suspending machine.
The two LocalEffects supply the actual step at the reached state. -/
theorem commuteFootprints (B : UnitSummaries) (i j : Nat)
    (x : LocalEffect a n s) (y : LocalEffect b n s)
    (left : EffectBridge.Covers B i a x.cell x.reads)
    (right : EffectBridge.Covers B j b y.cell y.reads)
    (linked : EffectBridge.Resolves a.env (B.stmt i) b.env (B.stmt j))
    (clear : B.conflict i j = false) :
    Machine.runUnits (n+8) [a, b] s = Machine.runUnits (n+8) [b, a] s :=
  commuteIndependent x y (EffectBridge.separate left right linked clear)

private def checkRows? (B : UnitSummaries) (i j : Nat)
    (x : LocalEffect a n s) (y : LocalEffect b n s) :
    Option (PLift (Machine.runUnits (n+8) [a, b] s =
      Machine.runUnits (n+8) [b, a] s)) := do
  let ⟨safe⟩ ← EffectBridge.check? B i j a b x.cell y.cell x.reads y.reads
  return ⟨commuteIndependent x y safe⟩

private def independent? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (a b : LinkedUnit) (n : Nat) (s : State w) :
    Option (PLift (Machine.runUnits (n+8) [a, b] s =
      Machine.runUnits (n+8) [b, a] s)) := do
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
    Option (PLift (Machine.runUnits (n+8) [a, b] s =
      Machine.runUnits (n+8) [b, a] s)) := do
  let reduce (peer : Nat) (u : LinkedUnit) : Option (MachineReduction.Reduction peer s n u) :=
    match MachineRegion.local? w n peer u <|> MachineLocalCall.local? w n peer u with
    | some ⟨frame⟩ => some ⟨_, frame, fun _ _ => rfl⟩
    | none => MachineDenseSpread.reduce? peer s n u <|>
        MachineConstruction.reduce? contract.constructorRead s peer n u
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
    Machine.runUnits (n+8) [a,b] s = Machine.runUnits (n+8) [b,a] s := by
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
    Option (PLift (Machine.runUnits (n+8) [a,b] s =
      Machine.runUnits (n+8) [b,a] s)) := do
  let x ← write? a
  let ⟨free⟩ ← MachineWriter.check? x.cell {s with region := b.id+1} n b.env b.stmt
  return ⟨commuteWriter x free⟩

/-- The reset is an identity only at the root, on a live mutable binding
that still holds undefined. The queue and the rest of the state are arbitrary. -/
abbrev ResetAt (cell : Addr) (t : State w) : Prop :=
  t.region = 0 ∧ t.cellAt cell = some ⟨some .undef, true⟩

theorem resetStep {env : Env} {x : Name} {cell : Addr}
    (bound : env.vars.lookup x = some cell) (ready : ResetAt cell s) (id fuel : Nat) :
    Machine.runUnits fuel [(id, .decl .var x .undef, env)] s =
      if fuel < 4 then .fuel else .ok () s := by
  match fuel with
  | 0 | 1 => rfl
  | n + 2 =>
    have step := SharedPrefix.varLiteral (id := id) (e := .undef) (v := .undef)
      bound ready.2 rfl n
    have root : {s with region := 0} = s := by rw [← ready.1]
    rw [State.assign_same ready.2 (value := .undef) rfl, root] at step
    by_cases short : n < 2 <;>
      simp only [Machine.runUnits, M.bind_apply, step, show n+2 < 4 ↔ n < 2 by omega,
        short, ↓reduceIte] <;> rfl

/-- Move a redundant reset over a whole segment at the reached state.
Below four ticks the segment must also exhaust. Otherwise only a normal
return reaches the delayed write; a throw can even change the cell. -/
theorem commuteReset {env : Env} {x : Name} {cell : Addr} (id fuel : Nat)
    (us : List LinkedUnit) (bound : env.vars.lookup x = some cell) (ready : ResetAt cell s)
    (low : fuel < 4 → Machine.runUnits fuel us s = .fuel)
    (keeps : ∀ t, Machine.runUnits fuel us s = .ok () t → ResetAt cell t) :
    Machine.runUnits fuel ([(id, .decl .var x .undef, env)] ++ us) s =
      Machine.runUnits fuel (us ++ [(id, .decl .var x .undef, env)]) s := by
  rw [append, append, M.bind_apply, M.bind_apply, resetStep bound ready]
  by_cases short : fuel < 4
  · simp only [short, ↓reduceIte, low short]
  simp only [short, ↓reduceIte]
  cases ran : Machine.runUnits fuel us s with
  | ok u t =>
    cases u
    exact ((resetStep bound (keeps t ran) id fuel).trans (ite_eq_right short)).symm
  | _ => rfl

/-- Inspect the actual call once, keeping the same linked destination
before and after dispatch. Short budgets need a matching fuel result;
diagnostics never supply a successful placement check. -/
def checkResetCall? (fuel : Nat) (s : State w) : (a b : LinkedUnit) →
    Option (PLift (Machine.runUnits fuel [a, b] s =
      Machine.runUnits fuel [b, a] s))
  | (id, .decl .var x .undef, env), b => do
    let .decl _ _ (.call (.var _) _) := b.stmt | none
    let ⟨cell, bound⟩ ← (env.vars.lookup x).attach
    let .isTrue ready := (inferInstance : Decidable (ResetAt cell s)) | none
    match ran : Machine.runUnits fuel [b] s with
    | .fuel =>
      guard (fuel < 4)
      return ⟨commuteReset id fuel [b] bound ready (fun _ => ran) (by simp [ran])⟩
    | .ok () t =>
      let .isTrue enough := (inferInstance : Decidable (¬ fuel < 4)) | none
      let .isTrue after := (inferInstance : Decidable (ResetAt cell t)) | none
      return ⟨commuteReset id fuel [b] bound ready (fun h => (enough h).elim) (by
        intro u eq
        cases ran.symm.trans eq
        exact after)⟩
    | .throw _ _ =>
      let .isTrue enough := (inferInstance : Decidable (¬ fuel < 4)) | none
      return ⟨commuteReset id fuel [b] bound ready (fun h => (enough h).elim) (by simp [ran])⟩
    | _ => none
  | _, _ => none

/-- Only the two exchanged units have to be total. The surrounding
schedule can suspend, throw, stop or leave work in the FIFO. -/
theorem commute {a b : LinkedUnit} (x : Write a) (y : Write b) (different : x.cell ≠ y.cell)
    (pre tail : List LinkedUnit) (n : Nat) :
    (Machine.runUnits (n+2) (pre ++ a :: b :: tail) : M w Unit) =
      Machine.runUnits (n+2) (pre ++ b :: a :: tail) := by
  rw [append, append]
  apply M.bind_congr rfl
  intro _
  funext s
  obtain ⟨i, stmtA, envA⟩ := a
  obtain ⟨j, stmtB, envB⟩ := b
  have left := x.budget w n
  have right := y.budget w n
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at left right
  have states :
      {({s.assign x.cell x.value with region := 0}).assign y.cell y.value with region := 0} =
        {({s.assign y.cell y.value with region := 0}).assign x.cell x.value with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm x.cell y.cell x.value y.value different)
  by_cases short : n < 2 <;>
    simp only [Machine.runUnits, M.bind_apply, left, right, short, ↓reduceIte, states]

/-- A literal exchange needs no execution of the prefix, even when
the caller only wants equality at a particular state and bound. -/
private def literalStep? (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (PLift (EqualRuns (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))) := do
  let x ← write? a
  let y ← write? b
  if different : x.cell ≠ y.cell then
    return ⟨fun _ n => commute x y different pre tail n⟩
  else none

/-- Fold precisely the supplied positions. The caller chooses what to keep
from each crossing. All callers compare the final captures and scopes. -/
def foldScript {R : List LinkedUnit → List LinkedUnit → Prop}
    {S : List LinkedUnit → List LinkedUnit → Prop}
    (done : ∀ {us vs}, Ordered us vs → R us vs)
    (next : ∀ {us mid vs}, S us mid → R mid vs → R us vs)
    (step : ∀ (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit),
      Option (PLift (S (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))))
    (us vs : List LinkedUnit) (script : List Nat) : Except ExactProjectedSwap.ExchangeRefusal (PLift (R us vs)) :=
  go us script
where
  go (current : List LinkedUnit) : List Nat → Except ExactProjectedSwap.ExchangeRefusal (PLift (R current vs))
    | [] => do
      let ⟨ordered⟩ ← (checkOrdered current vs).mapError fun reason => {reason}
      return ⟨done ordered⟩
    | index :: rest => do
      let some ⟨pre, a, b, tail, cut⟩ := ExchangeScript.position? current index |
        throw ("exchange index outside linked schedule" : ExactProjectedSwap.ExchangeRefusal)
      let some ⟨swap⟩ := step pre a b tail |
        throw { reason := s!"move changes executable source order: cannot exchange units {a.id} and {b.id}"
                units := [a.id, b.id]
                exchange := some ⟨(a.id, b.id), Thunk.mk fun _ =>
                  ExchangeScript.requestedPairs ((pre ++ b :: a :: tail).map (·.id)) rest⟩ }
      let ⟨more⟩ ← go (pre ++ b :: a :: tail) rest
      return ⟨cut ▸ next swap more⟩

private def replay.{u} {α : Type u} (observe : List LinkedUnit → α)
    (project : ∀ {us vs}, EqualRuns us vs → observe us = observe vs)
    (step : ∀ (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit),
      Option (PLift (observe (pre ++ a :: b :: tail) = observe (pre ++ b :: a :: tail))))
    (us vs : List LinkedUnit) (script : List Nat) : Except ExactProjectedSwap.ExchangeRefusal (PLift (observe us = observe vs)) :=
  foldScript (R := fun a b => observe a = observe b) (S := fun a b => observe a = observe b)
    (fun h => project h.runs) Eq.trans step us vs script

/-- Verify the pair at a certified prefix state. A caller that has already
budgeted these rows need not run them to obtain the same state again. -/
def checkAtReached? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries)
    (n : Nat) (initial : State w) (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit)
    (reached : State w) (ran : Machine.runUnits (n+8) pre initial = .ok () reached) :
    Option (PLift (Machine.runUnits (n+8) (pre ++ a :: b :: tail) initial =
      Machine.runUnits (n+8) (pre ++ b :: a :: tail) initial)) := do
  let ⟨pair⟩ ← independent? contract rows a b n reached <|> (do
    guard rows.isNone
    regions? contract n reached a b <|> bindingPair? n reached a b <|>
      ((bindingPair? n reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩) <|>
    writerPair? n reached a b <|>
      ((writerPair? n reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩) <|>
      checkResetCall? (n+8) reached a b <|>
      (checkResetCall? (n+8) reached b a).map fun ⟨swap⟩ => ⟨swap.symm⟩)
  return ⟨by
    change Machine.runUnits (n+8) (pre ++ ([a, b] ++ tail)) initial =
      Machine.runUnits (n+8) (pre ++ ([b, a] ++ tail)) initial
    rw [append, append (n+8) pre ([b, a] ++ tail)]
    simp only [M.bind_apply, ran, append (n+8) [a, b] tail,
      append (n+8) [b, a] tail, pair]⟩

/-- Conditional exchanges use the state reached by the current prefix.
Supplied rows, even an empty table, require the footprint proof at every
crossing and disable the literal, array and call shortcuts. -/
private def reachedStep? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (n : Nat) (initial : State w)
    (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (PLift (Machine.runUnits (n+8) (pre ++ a :: b :: tail) initial =
      Machine.runUnits (n+8) (pre ++ b :: a :: tail) initial)) := do
  if rows.isNone then
    if let some ⟨same⟩ := literalStep? pre a b tail then
      return ⟨congrFun (same w (n+6)) initial⟩
  match ran : Machine.runUnits (n+8) pre initial with
  | .ok () reached =>
    checkAtReached? contract rows n initial pre a b tail reached ran
  | _ => none

private def schedule? (contract : MachineProjection.Contract w) (rows : Option UnitSummaries) (us vs : List LinkedUnit) (n : Nat) (initial : State w)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Option (PLift (Machine.runUnits (n+8) us initial =
      Machine.runUnits (n+8) vs initial)) := do
  (replay (fun units => Machine.runUnits (n+8) units initial)
    (fun same => congrFun (same w (n+6)) initial) (reachedStep? contract rows n initial) us vs (← plan)).toOption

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

/-- A candidate split point based on unit identity only. The caller must
still establish full linked-unit agreement for the prefix before using it. -/
def commonPrefixLength : List LinkedUnit → List LinkedUnit → Nat
  | u :: us, v :: vs => if u.id == v.id then 1 + commonPrefixLength us vs else 0
  | _, _ => 0

/-- Compare an exactly shared linked prefix first, then check the remaining
exchange at the state that prefix actually reaches. Full scope agreement is
required at the split; a failed comparison cannot be repaired by unit IDs. -/
def checkAfterCommonPrefix? (us vs : List LinkedUnit) (n : Nat) (initial : State w)
    (contract : MachineProjection.Contract w := .empty) :
    Option (PLift (Machine.runUnits (n+8) us initial = Machine.runUnits (n+8) vs initial)) := do
  let count := commonPrefixLength us vs
  let before := us.take count
  let candidateBefore := vs.take count
  let left := us.drop count
  let right := vs.drop count
  let some ⟨orderedPrefix⟩ := (checkOrdered before candidateBefore).toOption | none
  let fuel := n + 8
  let prefixSame : Machine.runUnits fuel before initial = Machine.runUnits fuel candidateBefore initial :=
    congrFun (orderedPrefix.runs w (n+6)) initial
  let leftShape : before ++ left = us := List.take_append_drop count us
  let rightShape : candidateBefore ++ right = vs := List.take_append_drop count vs
  let appendSame (suffix : List LinkedUnit) :
      Machine.runUnits fuel (before ++ suffix) initial =
        Machine.runUnits fuel (candidateBefore ++ suffix) initial := by
    rw [append, append, M.bind_apply, M.bind_apply, prefixSame]
  let prefixRun := Machine.runUnits fuel before initial
  let afterFailure (notReached : ∀ state, prefixRun ≠ Res.ok () state) :
      PLift (Machine.runUnits fuel us initial = Machine.runUnits fuel vs initial) := by
    let combined := afterPrefix fuel initial before left right (by
      intro state hit
      exact False.elim (notReached state hit))
    exact ⟨by
      rw [← leftShape, ← rightShape]
      exact combined.trans (appendSame right)⟩
  match reached : prefixRun with
  | .ok () mid => do
    let ⟨tailSame⟩ ← checkSchedule? left right n mid (contract := contract)
    let suffixSame : ∀ state, Machine.runUnits fuel before initial = .ok () state →
        Machine.runUnits fuel left state = Machine.runUnits fuel right state := by
      intro state hit
      have equal : state = mid := (Res.ok.inj (hit.symm.trans reached)).2
      subst state
      exact tailSame
    let combined := afterPrefix fuel initial before left right suffixSame
    return ⟨by
      rw [← leftShape, ← rightShape]
      exact combined.trans (appendSame right)⟩
  | Res.throw value state =>
    return afterFailure (by
      intro mid hit
      have impossible : Res.throw value state = Res.ok () mid := reached.symm.trans hit
      cases impossible)
  | Res.unknown why state =>
    return afterFailure (by
      intro mid hit
      have impossible : Res.unknown why state = Res.ok () mid := reached.symm.trans hit
      cases impossible)
  | Res.fuel =>
    return afterFailure (by
      intro mid hit
      have impossible : Res.fuel = Res.ok () mid := reached.symm.trans hit
      cases impossible)
  | Res.violated promise =>
    return afterFailure (by
      intro mid hit
      have impossible : Res.violated promise = Res.ok () mid := reached.symm.trans hit
      cases impossible)

/-- Compare the pair at every state reached by this intermediate prefix, at
the original fuel. The caller can restrict initial states to checked links. -/
abbrev PairAt (starts : (w : World) → State w → Prop) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  ∀ w n (initial : State w), starts w initial → ∀ mid,
    Machine.runUnits (n+2) pre initial = .ok () mid →
    Machine.runUnits (n+2) [a,b] mid = Machine.runUnits (n+2) [b,a] mid

/-- Each script position has one local obligation. The terminal check still
compares the resulting rows with the actual target, including captures. -/
def checkStepsFor {starts : (w : World) → State w → Prop}
    (step : ∀ pre a b, Option (PLift (PairAt starts pre a b)))
    (us vs : List LinkedUnit) (plan : Option (List Nat)) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w n (s : State w), starts w s →
      Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s)) := do
  let some positions := plan | throw ("missing exchange plan" : ExactProjectedSwap.ExchangeRefusal)
  let observe := fun (units : List LinkedUnit) (w : World) (n : Nat) (s : {s // starts w s}) =>
    Machine.runUnits (n+2) units s.val
  let ⟨same⟩ ← replay observe (fun h => by
      funext w n s
      exact congrFun (h w n) s.val)
    (fun pre a b tail => do
      let ⟨pair⟩ ← step pre a b
      return ⟨by
        funext w n s
        apply afterPrefix
        intro mid ran
        change Machine.runUnits _ ([a,b] ++ tail) mid = Machine.runUnits _ ([b,a] ++ tail) mid
        rw [append, append, M.bind_apply, M.bind_apply, pair w n s.val s.property mid ran]⟩)
    us vs positions
  return ⟨fun w n s hs => congrFun (congrFun (congrFun same w) n) ⟨s,hs⟩⟩

def checkStepsFor? {starts : (w : World) → State w → Prop}
    (step : ∀ pre a b, Option (PLift (PairAt starts pre a b)))
    (us vs : List LinkedUnit) (plan : Option (List Nat)) :
    Option (PLift (∀ w n (s : State w), starts w s →
      Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s)) :=
  (checkStepsFor step us vs plan).toOption

/-- The standalone static checker needs no facts about the prefix. -/
def checkStatic? (us vs : List LinkedUnit) (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Option (PLift (EqualRuns us vs)) := do
  let ⟨same⟩ ← checkStepsFor? (starts := fun _ _ => True) (fun _ a b => do
    let ⟨swap⟩ ← literalStep? [] a b []
    return ⟨fun w n _ _ mid _ => congrFun (swap w n) mid⟩) us vs plan
  return ⟨fun w n => funext fun s => same w n s trivial⟩

end EsmSplit.Approaches.Operations.MachineExchange
