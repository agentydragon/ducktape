module

public import EsmSplit.Bundle
public import EsmSplit.CoreJS.PrimitiveLiteral
public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

/-!
# From declaration summaries to linked cells

Use the structural checker's UnitSummary (the interchange after conversion
of Effects.footprints). Only the two exchanged rows need semantic evidence.
Other rows can add edges through the transitive read closure, never remove
an immediate read. This does not certify the producer or source text.
-/

namespace EsmSplit.Approaches.Operations.EffectBridge

open CoreJS

/-- The minimal active row. A lexical alias reads its RHS even when the
source currently holds an object; no property of that object is accessed. -/
def derive? : Stmt → Option UnitSummary
  | .decl kind x rhs =>
    if kind == .var then none
    else if rhs.literalValue?.isSome || (rhs matches .var _) then
      some { src := "", defs := [x], eager := rhs.free }
    else none
  | _ => none

/-- Keep source names as well as physical addresses: an alias under a
different spelling is not evidence that the identifier in the text was listed. -/
def matchesSyntax (u : LinkedUnit) (row : UnitSummary) : Bool :=
  match derive? u.stmt with
  | none => false
  | some required => decide (row.defs = required.defs ∧ ∀ x ∈ required.eager, x ∈ row.eager)

/-- The checked row must cover the actual destination and every read of
the machine step. Keep additional eager reads, indirect dependencies,
writes and world effects: the conflict test uses the supplied full rows. -/
def Covers (B : UnitSummaries) (i : Nat) (u : LinkedUnit) (cell : Addr) (reads : List Addr) : Prop :=
  matchesSyntax u (B.stmt i) ∧ i < B.length ∧ (B.stmt i).hoisted = false ∧
  (B.readsSet B.index i).isSome = true ∧
  (∃ x ∈ (B.stmt i).defs, u.env.vars.lookup x = some cell) ∧
  ∀ a ∈ reads, ∃ x ∈ (B.stmt i).eager, u.env.vars.lookup x = some a

instance (B : UnitSummaries) (i : Nat) (u : LinkedUnit) (cell : Addr) (reads : List Addr) :
    Decidable (Covers B i u cell reads) := by unfold Covers; infer_instance

/-- Do not infer distinct cells from distinct names across linked scopes.
Check only names involved in this exchange, including imported aliases. -/
def Resolves (env : Env) (row : UnitSummary) (other : Env) (peer : UnitSummary) : Prop :=
  ∀ x ∈ row.defs ++ row.eager, ∀ y ∈ peer.defs ++ peer.eager,
    env.vars.lookup x = other.vars.lookup y → x = y

instance (env : Env) (row : UnitSummary) (other : Env) (peer : UnitSummary) :
    Decidable (Resolves env row other peer) := by unfold Resolves; infer_instance

variable {B : UnitSummaries} {i j : Nat} {a b : LinkedUnit} {x y : Addr} {xs ys : List Addr}

/-- A structural non-conflict implies physical separation for the checked
accesses. No semantic independence or successful replay is a premise. -/
theorem separate (left : Covers B i a x xs) (right : Covers B j b y ys)
    (linked : Resolves a.env (B.stmt i) b.env (B.stmt j))
    (clear : B.conflict i j = false) :
    x ≠ y ∧ y ∉ xs ∧ x ∉ ys := by
  obtain ⟨_, _, active, closed, ⟨p, hp, px⟩, read⟩ := left
  obtain ⟨_, _, active', closed', ⟨q, hq, qy⟩, read'⟩ := right
  simp [UnitSummaries.conflict, active, active', List.any_eq_false] at clear
  obtain ⟨⟨⟨_, wr⟩, rw⟩, ww⟩ := clear
  have wp : p ∈ (B.stmt i).binds := List.mem_append_left _ hp
  have wq : q ∈ (B.stmt j).binds := List.mem_append_left _ hq
  refine ⟨?_, ?_, ?_⟩
  · rintro rfl
    have eq := linked p (List.mem_append_left _ hp) q (List.mem_append_left _ hq) (px.trans qy.symm)
    exact ww p wp (eq.symm ▸ wq)
  · intro member
    obtain ⟨r, hr, ry⟩ := read y member
    have eq := linked r (List.mem_append_right _ hr) q (List.mem_append_left _ hq) (ry.trans qy.symm)
    exact wr q wq ((B.mem_reads i q).1
      (UnitSummaries.reads_super closed active q (List.mem_append_left _ (eq ▸ hr))))
  · intro member
    obtain ⟨r, hr, rx⟩ := read' x member
    have eq := linked p (List.mem_append_left _ hp) r (List.mem_append_right _ hr) (px.trans rx.symm)
    exact rw p wp ((B.mem_reads j p).1
      (UnitSummaries.reads_super closed' active' p (List.mem_append_left _ (eq.symm ▸ hr))))

/-- One decision for both the universal evaluator rule and the reached
machine rule. Each supplies the cells of its proved initializer steps. -/
def check? (rows : UnitSummaries) (i j : Nat) (a b : LinkedUnit)
    (x y : Addr) (xs ys : List Addr) :
    Option (PLift (x ≠ y ∧ y ∉ xs ∧ x ∉ ys)) := do
  if ok : Covers rows i a x xs ∧ Covers rows j b y ys ∧
      Resolves a.env (rows.stmt i) b.env (rows.stmt j) ∧ rows.conflict i j = false then
    return ⟨separate ok.1 ok.2.1 ok.2.2.1 ok.2.2.2⟩
  else none

end EsmSplit.Approaches.Operations.EffectBridge

end
