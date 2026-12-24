module

public import Checker.Machine.Declaration
public import Checker.Machine.Projection
-- CLEANUP(added 2026-12-24): Drop this import once Checker.Machine.Footprint.Known
--   imports Checker.Machine.Region itself. Nothing here uses it.
public import Checker.Machine.Region
public import Checker.Machine.Segments
public import Checker.SharedPrefix
public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.Equivalence.UnitMatch
public import EsmSplit.CoreJS.BindingUpdate

public section

namespace Debundle.Checker.MachineExchange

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

theorem literalPrimitive {e : Expr} {v : Val} (lit : e.literalValue? = some v) :
    ∀ obj, v ≠ .obj obj := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst v <;> simp

/-- A resolved alias still depends on the reached state. Only the
literal branch supplies an unconditional write. -/
def write? : (u : LinkedUnit) → Option (Write u)
  | (id, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let some v := e.literalValue?.attach | none
    let some dest := (env.vars.lookup x).attach | none
    return ⟨dest.val, v.val, ⟨kind, x, e, rfl, lex, dest.property, v.property⟩, literalPrimitive v.property, fun _ n s =>
      SharedPrefix.literalWrite (s := s) (id := id) lex dest.property v.property n⟩
  | _ => none

variable {a b : LinkedUnit} {n : Nat} {s : State w}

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

/-- The call reads its closure and the cells in the checked return expression. -/
@[expose] def Framed.constantCall {ready : State u} {env f} (c : SharedPrefix.Callee ready env f)
    {dst x} (target : env.vars.lookup x = some dst) (id : Nat) (s : State w)
    (same : MachineProjection.Preserves ready (c.src :: c.summary.cells) s) (found : s.objAt c.fn = some c.obj) :
    Framed (id, .decl .const x (.call (.var f) []), env) s :=
  ⟨c.src :: c.summary.cells, dst, c.summary.value, c.summary.cost+12, fun a h => (c.primitive a h).elim, by
    intro fuel t agree heap
    apply (MachineDeclaration.Update.call c target id).replay t
      (fun a mem => (agree a mem).trans (same a mem)) _ fuel
    rintro _ rfl
    change (t.heap[c.fn.region]?).bind (·[c.fn.index]?) = _
    rw [heap]
    exact found.trans c.found.symm⟩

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

/-- Fold precisely the supplied positions. The caller chooses what to keep
from each crossing. All callers compare the final captures and scopes. -/
def foldPositions {R : List LinkedUnit → List LinkedUnit → Type}
    {S : List LinkedUnit → List LinkedUnit → Type}
    (done : ∀ {us vs}, Ordered us vs → R us vs)
    (next : ∀ {us mid vs}, S us mid → R mid vs → R us vs)
    (step : ∀ (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit),
      Option (S (pre ++ a :: b :: tail) (pre ++ b :: a :: tail)))
    (us vs : List LinkedUnit) (script : ExchangeScript.Plan) : Except ExactProjectedSwap.ExchangeRefusal (R us vs) :=
  go us script
where
  go (current : List LinkedUnit) (plan : ExchangeScript.Plan) :
      Except ExactProjectedSwap.ExchangeRefusal (R current vs) :=
    match hit : plan.uncons with
    | none => do
      let ⟨ordered⟩ ← (checkOrdered current vs).mapError fun reason => {reason}
      return done ordered
    | some (index,rest) => do
      let some ⟨pre, a, b, tail, cut⟩ := ExchangeScript.position? current index |
        throw ("exchange index outside linked schedule" : ExactProjectedSwap.ExchangeRefusal)
      let some swap := step pre a b tail |
        throw { reason := s!"move changes executable source order: cannot exchange units {a.id} and {b.id}"
                units := [a.id, b.id]
                exchange := some ⟨(a.id, b.id), Thunk.mk fun _ =>
                  ExchangeScript.requestedPairs ((pre ++ b :: a :: tail).map (·.id)) rest.toList⟩ }
      let more ← go (pre ++ b :: a :: tail) rest
      return cut ▸ next swap more
  termination_by plan.length
  decreasing_by
    have := ExchangeScript.Plan.uncons_length hit
    omega

/-- A candidate split point based on unit identity only. The caller must
still establish full linked-unit agreement for the prefix before using it. -/
def commonPrefixLength : List LinkedUnit → List LinkedUnit → Nat
  | u :: us, v :: vs => if u.id == v.id then 1 + commonPrefixLength us vs else 0
  | _, _ => 0

/-- Compare the pair at every state reached by this intermediate prefix, at
the original fuel. The caller can restrict initial states to checked links. -/
abbrev PairAt (starts : (w : World) → State w → Prop) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  ∀ w n (initial : State w), starts w initial → ∀ mid,
    Machine.runUnits (n+2) pre initial = .ok () mid →
    Machine.runUnits (n+2) [a,b] mid = Machine.runUnits (n+2) [b,a] mid

end Debundle.Checker.MachineExchange
