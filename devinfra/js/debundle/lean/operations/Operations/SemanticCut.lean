module

public import Operations.MachineExchange
public import EsmSplit.CoreJS.IndepSwap
public import EsmSplit.CoreJS.OrderedRows

@[expose] public section

namespace EsmSplit.Approaches.Operations.SemanticCut

open CoreJS

variable {w : World} {a b : LinkedUnit} {s : State w}

/-- Only normal prefix completions owe a local diamond. The common suffix
sees the whole result, including the store on an abrupt exit. Apply this
at the prefix of the current exchange, which can differ from the source. -/
theorem exchange (run : List LinkedUnit → M w Unit)
    (append : ∀ xs ys, run (xs ++ ys) = (run xs >>= fun _ => run ys))
    (pre tail : List LinkedUnit)
    (diamond : ∀ t, run pre s = .ok () t → run [a,b] t = run [b,a] t) :
    run (pre ++ a :: b :: tail) s = run (pre ++ b :: a :: tail) s := by
  rw [append, append pre (b :: a :: tail), M.bind_apply, M.bind_apply]
  cases hit : run pre s with
  | ok u t =>
    cases u
    change run ([a,b] ++ tail) t = run ([b,a] ++ tail) t
    rw [append, append [b,a], M.bind_apply, M.bind_apply, diamond t hit]
  | _ => rfl

/-- This instantiation needs a frame for each reached cut; a frame for
the original link alone is insufficient. Nothing is assumed of the tail. -/
theorem machine (fuel : Nat) (pre tail : List LinkedUnit)
    (frames : ∀ t, Machine.runUnits fuel pre s = .ok () t →
      ∃ (x : MachineExchange.Framed a t) (y : MachineExchange.Framed b t), x.Independent y) :
    Machine.runUnits fuel (pre ++ a :: b :: tail) s =
      Machine.runUnits fuel (pre ++ b :: a :: tail) s := by
  apply exchange (Machine.runUnits fuel)
    (OrderedRows.append _ (Machine.execStmt fuel) (fun _ _ => rfl) rfl) pre tail
  intro t hit
  obtain ⟨x, y, safe⟩ := frames t hit
  exact x.commute y safe fuel

/-- The evaluator has a different fuel metric. Instantiate its own
independence certificate at the reached cut. -/
theorem evaluator (fuel : Nat) (pre tail : List LinkedUnit) (P : State w → Prop)
    (kept : ∀ t, runUnits fuel pre s = .ok () t → P t)
    (pair : IndepSwap.Indep P fuel a b) :
    runUnits fuel (pre ++ a :: b :: tail) s = runUnits fuel (pre ++ b :: a :: tail) s := by
  apply exchange (runUnits fuel)
    (OrderedRows.append _ (execStmt fuel) (fun _ _ => rfl) rfl) pre tail
  intro t hit
  exact pair.swap [] t (kept t hit)

section

variable {ι : Type} {edge : ι → ι → Prop} {D : ι → Prop} {i j : ι}

/-- Completed occurrences, not names or cells. Distinct IDs can denote
identical statements, and multiple IDs can access the same cell. -/
def add (D : ι → Prop) (i : ι) : ι → Prop := fun x => D x ∨ x = i

def Enabled (edge : ι → ι → Prop) (D : ι → Prop) (i : ι) : Prop :=
  ¬D i ∧ ∀ x, edge x i → D x

def Legal (edge : ι → ι → Prop) (D : ι → Prop) : List ι → Prop
  | [] => True
  | i :: rest => Enabled edge D i ∧ Legal edge (add D i) rest

/-- The only possible missing predecessor of the second row at the cut
is the first row itself. The suffix has the same completed set. -/
private theorem cross (pre tail : List ι) (free : ¬edge i j)
    (legal : Legal edge D (pre ++ i :: j :: tail)) :
    Legal edge D (pre ++ j :: i :: tail) ∧
      Enabled edge (pre.foldl add D) i ∧ Enabled edge (pre.foldl add D) j := by
  induction pre generalizing D with
  | nil =>
    simp only [List.nil_append, List.foldl_nil, Legal] at legal ⊢
    obtain ⟨hi, hj, rest⟩ := legal
    have distinct : i ≠ j := fun eq => hj.1 (.inr eq.symm)
    have before : Enabled edge D j := by
      refine ⟨fun mem => hj.1 (.inl mem), fun x hx => ?_⟩
      rcases hj.2 x hx with mem | rfl
      · exact mem
      · exact (free hx).elim
    have after : Enabled edge (add D j) i :=
      ⟨fun mem => mem.elim hi.1 distinct, fun x hx => .inl (hi.2 x hx)⟩
    have same : add (add D i) j = add (add D j) i := by
      funext x
      simp only [add, or_left_comm, or_comm]
    exact ⟨⟨before, after, same ▸ rest⟩, hi, before⟩
  | cons x xs ih =>
    simp only [List.cons_append, List.foldl_cons, Legal] at legal ⊢
    obtain ⟨swapped, both⟩ := ih legal.2
    exact ⟨⟨legal.1, swapped⟩, both⟩

variable (row : ι → LinkedUnit) (run : List LinkedUnit → M w Unit)
  (append : ∀ xs ys, run (xs ++ ys) = (run xs >>= fun _ => run ys))
  (I : (ι → Prop) → State w → Prop)

include append

/-- Only the executed prefix needs preservation. Barriers in it must
establish the next cut invariant whenever they return normally. -/
private theorem reached (empty : run [] = pure ()) (pre tail : List ι)
    (legal : Legal edge D (pre ++ tail)) (initial : I D s)
    (step : ∀ x ∈ pre, ∀ E t u, Enabled edge E x → I E t →
      run [row x] t = .ok () u → I (add E x) u)
    {t : State w} (hit : run (pre.map row) s = .ok () t) :
    I (pre.foldl add D) t := by
  induction pre generalizing D s with
  | nil =>
    rw [List.map_nil, empty] at hit
    cases hit
    exact initial
  | cons x xs ih =>
    change run ([row x] ++ xs.map row) s = _ at hit
    rw [append] at hit
    obtain ⟨_, mid, first, rest⟩ := bind_ok hit
    change Enabled edge D x ∧ Legal edge (add D x) (xs ++ tail) at legal
    exact ih legal.2 (step x List.mem_cons_self D s mid legal.1 initial first)
      (fun y mem => step y (List.mem_cons_of_mem _ mem)) rest

/-- Preserve legality and the reference outcome in one adjacent step.
Instantiate the schedule proof's predicate with this conjunction. The
occurrence projection is fixed across steps, as are the runner and bound. -/
theorem indexed (empty : run [] = pure ()) (pre tail : List ι)
    (initial : I D s) (free : ¬edge i j)
    (step : ∀ x ∈ pre, ∀ E t u, Enabled edge E x → I E t →
      run [row x] t = .ok () u → I (add E x) u)
    (diamond : ∀ E t, Enabled edge E i → Enabled edge E j → I E t →
      run [row i,row j] t = run [row j,row i] t)
    {reference : Res w Unit}
    (before : Legal edge D (pre ++ i :: j :: tail) ∧
      run ((pre ++ i :: j :: tail).map row) s = reference) :
    Legal edge D (pre ++ j :: i :: tail) ∧
      run ((pre ++ j :: i :: tail).map row) s = reference := by
  obtain ⟨legal, first, second⟩ := cross pre tail free before.1
  refine ⟨legal, Eq.trans ?_ before.2⟩
  simp only [List.map_append, List.map_cons]
  symm
  apply exchange run append
  intro t hit
  exact diamond _ t first second
    (reached row run append I empty pre _ before.1 initial step hit)

end

end EsmSplit.Approaches.Operations.SemanticCut

end
