module

public import Operations.ArithmeticAudit
public import EsmSplit.CoreJS.BindingUpdate

public section

namespace EsmSplit.Approaches.Operations.ArithmeticFrame

open CoreJS CoreJS.LinkedBehavior ArithmeticPlacement

/-- Only a certified row gives meaning to these addresses. In particular
an unsupported expression with an empty list is not a certified closed read. -/
@[expose] def operands (env : Env) : Expr → List Addr
  | .num _ => []
  | .var x => (env.vars.lookup x).toList
  | .binary _ l r => operands env l ++ operands env r
  | .assign (.var _) rhs => operands env rhs
  | _ => []

@[expose] def inner (env : Env) : Expr → List Addr
  | .assign (.var x) _ => (env.vars.lookup x).toList
  | _ => []

@[expose] def reads : LinkedUnit → List Addr
  | (_, .decl _ _ e, env) => operands env e
  | _ => []

@[expose] def writes : LinkedUnit → List Addr
  | (_, .decl _ x e, env) => inner env e ++ (env.vars.lookup x).toList
  | _ => []

abbrev Agree (t s : State World.probe) (cells : List Addr) := ∀ c ∈ cells, t.cellAt c = s.cellAt c

private theorem moveRead {s t : State World.probe} {env e v cs k depth}
    (h : MachineProjection.Derivation [] s env e v cs k) (shape : depth? e = some depth)
    (same : Agree t s (operands env e)) : MachineProjection.Derivation [] t env e v cs k := by
  induction h generalizing depth with
  | literal lit => exact .literal lit
  | named bound live => exact .named bound ((same _ (by simp [operands, bound])).trans live)
  | direct mem _ => simp at mem
  | @binary a b x y op v l r i j left right ok ihl ihr =>
    cases ha : depth? a with
    | none => simp [depth?, ha] at shape
    | some da =>
      cases hb : depth? b with
      | none => simp [depth?, ha, hb] at shape
      | some db =>
        exact .binary
          (ihl ha (fun c hc => same c (List.mem_append_left _ hc)))
          (ihr hb (fun c hc => same c (List.mem_append_right _ hc))) ok
  | conditional => simp [depth?] at shape

private theorem noInner {e depth} (env : Env) (shape : depth? e = some depth) : inner env e = [] := by
  cases e <;> first | rfl | simp [depth?] at shape

/-- A nested assignment gives the same value to its target and to the
declaration capturing the expression. Preserve the order and any aliases. -/
@[expose] def post (s : State World.probe) (cs : List Addr) (v : Val) : State World.probe :=
  {cs.foldl (fun st c => st.assign c v) s with region := 0}

structure Replay (s t : State World.probe) (u : LinkedUnit) (last : State World.probe) where
  budget : Budget t [u]
  value : Val
  reference : last = post s (writes u) value
  result : budget.next = post t (writes u) value
  guard : Agree t s (reads u ++ writes u)

private theorem sameCell {s t : State World.probe} {c} (same : t.cellAt c = s.cellAt c)
    (xs : List Addr) (v : Val) : (post t xs v).cellAt c = (post s xs v).cellAt c := by
  induction xs generalizing s t with
  | nil => exact same
  | cons a xs ih =>
    apply ih
    by_cases eq : c = a
    · subst a; simp [State.cellAt_assign_self, same]
    · simpa only [State.cellAt_assign_other _ _ _ _ eq] using same

private theorem otherCell (s : State World.probe) (xs : List Addr) (v : Val) {c}
    (away : c ∉ xs) : (post s xs v).cellAt c = s.cellAt c := by
  induction xs generalizing s with
  | nil => rfl
  | cons a xs ih =>
    have rest := ih (s.assign a v) (fun h => away (List.mem_cons_of_mem _ h))
    exact rest.trans (s.cellAt_assign_other a v c (fun h => away (h ▸ List.mem_cons_self)))

theorem Replay.written {s t u last} (r : Replay s t u last) (c) (hit : c ∈ writes u) :
    r.budget.next.cellAt c = last.cellAt c := by
  exact (congrArg (fun st => State.cellAt st c) r.result).trans
    ((sameCell (r.guard c (List.mem_append_right _ hit)) _ _).trans
      (congrArg (fun st => State.cellAt st c) r.reference.symm))

theorem Replay.unchanged {s t u last} (r : Replay s t u last) (c) (away : c ∉ writes u) :
    r.budget.next.cellAt c = t.cellAt c := by
  rw [r.result]
  exact otherCell _ _ _ away

/-- The value, write order and both bounds are fixed before choosing a peer state. -/
structure Recipe (s : State World.probe) (u : LinkedUnit) (last : State World.probe) where
  value : Val
  depth : Nat
  threshold : Nat
  reference : last = post s (writes u) value
  atState : ∀ t, Agree t s (reads u ++ writes u) → ∃ b : Budget t [u],
    b.next = post t (writes u) value ∧ b.depth = depth ∧ b.threshold = threshold

private theorem rowRecipe {s u last depth} (h : Row s u last depth) : Nonempty (Recipe s u last) := by
  cases h with
  | @decl env e v mid cost depth id dest kind x init bound lex =>
    cases init with
    | @read e v cs cost depth src shape =>
      refine ⟨⟨v, max (depth+1) 0, max (cost+3) 0, ?_, ?_⟩⟩
      · simp [writes, noInner env shape, bound, post]
      intro t same
      have ops := fun c (hc : c ∈ operands env e) => same c (List.mem_append_left _ hc)
      let b := single (id := id) (.read (moveRead src shape ops) shape) bound lex
      refine ⟨b, ?_, rfl, rfl⟩
      change {t.assign dest v with region := 0} = _
      simp [writes, noInner env shape, bound, post]
    | @write name cell old rhs v cs cost depth linked live src shape =>
      refine ⟨⟨v, max (max 1 depth+1+1) 0, max (cost+4+3) 0, ?_, ?_⟩⟩
      · simp [writes, inner, linked, bound, post]
      intro t same
      have atCell := same cell (by simp [reads, writes, inner, linked])
      have ops := fun c (hc : c ∈ operands env rhs) => same c (List.mem_append_left _ hc)
      let b := single (id := id) (.write linked (atCell.trans live) (moveRead src shape ops) shape) bound lex
      refine ⟨b, ?_, rfl, rfl⟩
      change {(t.assign cell v).assign dest v with region := 0} = _
      simp [writes, inner, linked, bound, post]

private theorem one {s u last d} (h : Rows s [u] last d) : ∃ k, Row s u last k := by
  cases h with
  | cons row tail => cases tail; exact ⟨_,row⟩

private theorem sameBound {i j : Nat} {s t : State World.probe}
    (eq : ∀ n, (if n < i then Res.fuel else Res.ok () s) = (if n < j then .fuel else .ok () t)) :
    i = j := by
  by_cases low : i < j
  · have bad := eq i; simp [low] at bad
  by_cases high : j < i
  · have bad := eq j; simp [high] at bad
  omega

/-- Recover a fixed recipe from any checked singleton, even when the checker
that supplied it hides its numeric thresholds behind an existential. -/
theorem recipe {s u} (b : Budget s [u]) :
    ∃ f : Recipe s u b.next, f.depth = b.depth ∧ f.threshold = b.threshold := by
  obtain ⟨_,h⟩ := one b.rows
  obtain ⟨f⟩ := rowRecipe h
  obtain ⟨base,_,hd,hm⟩ := f.atState s (fun _ _ => rfl)
  refine ⟨f, hd.symm.trans ?_, hm.symm.trans ?_⟩
  all_goals apply sameBound (s := linkState World.probe [] base.next) (t := linkState World.probe [] b.next)
  · intro n
    exact (base.rows.eval World.probe [] n).symm.trans (b.rows.eval World.probe [] n)
  · intro n
    exact (base.run n World.probe trivial []).symm.trans (b.run n World.probe trivial [])

/-- Complete binding records on the actual inputs and destinations suffice. -/
theorem replay {s u} (b : Budget s [u]) (t : State World.probe)
    (same : Agree t s (reads u ++ writes u)) : Nonempty (Replay s t u b.next) := by
  obtain ⟨f,_,_⟩ := recipe b
  obtain ⟨peer,h,_,_⟩ := f.atState t same
  exact ⟨⟨peer,f.value,f.reference,h,same⟩⟩

theorem ofTrace {s u last d} (h : Rows s [u] last d) : ∃ b : Budget s [u], b.next = last := by
  obtain ⟨_,h⟩ := one h
  obtain ⟨f⟩ := rowRecipe h
  obtain ⟨b,hb,_,_⟩ := f.atState s (fun _ _ => rfl)
  exact ⟨b,hb.trans f.reference.symm⟩

def agree? (t s : State World.probe) (cells : List Addr) : Option (PLift (Agree t s cells)) :=
  if h : cells.all (fun c => decide (t.cellAt c = s.cellAt c)) then
    some ⟨fun c hc => of_decide_eq_true (List.all_eq_true.mp h c hc)⟩
  else none

end EsmSplit.Approaches.Operations.ArithmeticFrame
