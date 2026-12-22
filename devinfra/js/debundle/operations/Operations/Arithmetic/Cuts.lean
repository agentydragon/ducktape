module

public import Operations.Arithmetic.Scan

@[expose] public section

namespace EsmSplit.Approaches.Operations.ArithmeticCuts

open CoreJS ScheduleFrontier SemanticCut

/-- Proof-only predecessors. Keep pairs ordered in both traces and every
source-ordered conflict. No edge list is constructed by the scanner. -/
def edge (rank : Nat → Nat) (effect : Nat → Effect) (i j : Nat) : Prop :=
  i < j ∧ (rank i ≤ rank j ∨ ¬Independent (effect i) (effect j))

private theorem snoc {e : Nat → Nat → Prop} {xs : List Nat} {x : Nat}
    (h : Legal e D xs) (fresh : ¬D x) (absent : x ∉ xs)
    (pred : ∀ j, e j x → D j ∨ j ∈ xs) : Legal e D (xs ++ [x]) := by
  induction xs generalizing D with
  | nil => exact ⟨⟨fresh, fun j hj => (pred j hj).resolve_right (by simp)⟩, trivial⟩
  | cons y ys ih =>
    refine ⟨h.1, ih h.2 (fun hx => hx.elim fresh (fun eq => absent (by simp [eq]))) ?_ ?_⟩
    · exact fun hx => absent (List.mem_cons_of_mem _ hx)
    · intro j hj
      rcases pred j hj with done | mem
      · exact .inl (.inl done)
      · rcases List.mem_cons.mp mem with eq | rest
        · exact .inl (.inr eq)
        · exact .inr rest

theorem legal (r f) (n : Nat) : Legal (edge r f) (fun _ => False) (List.range n) := by
  induction n with
  | zero => trivial
  | succ n ih =>
    rw [List.range_succ]
    exact snoc ih (fun h => h) (by simp) (fun _ h => .inr (List.mem_range.mpr h.1))

def plan {x : ScheduleIndex} {f : Nat → Effect} (ok : x.validate f = true) : ProjectedSchedule.Plan where
  source := x.source
  target := x.target
  rank := x.rank
  effect := f
  edge := edge x.rank f
  accepted := ScheduleIndex.accepted ok
  legal := legal _ _ _
  free := fun _ _ _ _ inv ind h => h.2.elim (Nat.not_le_of_gt inv) (fun bad => bad ind)

def ClosedSet (e : Nat → Nat → Prop) (E : Nat → Prop) : Prop :=
  ∀ i, E i → ∀ j, e j i → E j

theorem closedStep (closed : ClosedSet e E) (en : Enabled e E x) :
    ClosedSet e (add E x) := by
  intro i hi j hj
  rcases hi with old | rfl
  · exact .inl (closed i old j hj)
  · exact .inl (en.2 j hj)

/-- When this read is enabled, conflicting earlier writers have finished,
and conflicting later writers cannot yet have run. This also covers aliases. -/
theorem guardWindow (closed : ClosedSet (edge r f) E) (en : Enabled (edge r f) E i) :
    (∀ j, j < i → ¬Independent (f j) (f i) → E j) ∧
    (∀ j, i < j → ¬Independent (f i) (f j) → ¬E j) :=
  ⟨fun j lt conflict => en.2 j ⟨lt, .inr conflict⟩,
   fun j lt conflict done => en.1 (closed j done i ⟨lt, .inr conflict⟩)⟩

/-- Specialize the cut window to a linked cell key. Earlier writers to
that key have run and later writers have not. Thus a numeric or writable
fact still needs a semantic producer/frame, but never a second rank scan. -/
theorem readWindow (closed : ClosedSet (edge r f) E) (en : Enabled (edge r f) E i)
    (reader : f i = some a) (readsKey : k ∈ a.reads)
    (writer : f j = some b) (writesKey : k ∈ b.writes) :
    (j < i → E j) ∧ (i < j → ¬E j) := by
  obtain ⟨earlier, later⟩ := guardWindow closed en
  constructor
  · intro lt
    apply earlier j lt
    rw [reader, writer]
    simp only [Independent, Option.some.injEq]
    rintro ⟨_, _, rfl, rfl, safe, _⟩
    exact safe k readsKey writesKey
  · intro lt
    apply later j lt
    rw [reader, writer]
    simp only [Independent, Option.some.injEq]
    rintro ⟨_, _, rfl, rfl, _, safe⟩
    exact (safe k writesKey).1 readsKey

/-- The caller only owes a diamond for a real inversion (i before j in
the source). The other orientation is impossible at a jointly enabled cut. -/
def cuts {x : ScheduleIndex} {f : Nat → Effect} (ok : x.validate f = true)
    (row : Nat → LinkedUnit) (run : List LinkedUnit → M w Unit) (s : State w)
    (G : (Nat → Prop) → State w → Prop) (initial : G (fun _ => False) s)
    (step : ∀ i ∈ x.source, ∀ E t u, ClosedSet (edge x.rank f) E →
      Enabled (edge x.rank f) E i → G E t → run [row i] t = .ok () u → G (add E i) u)
    (swap : ∀ i ∈ x.source, ∀ j ∈ x.source, i < j → x.rank j < x.rank i →
      Independent (f i) (f j) → ∀ E t, ClosedSet (edge x.rank f) E →
      Enabled (edge x.rank f) E i → Enabled (edge x.rank f) E j → G E t →
      run [row i, row j] t = run [row j, row i] t) :
    ProjectedSchedule.Cuts (plan ok) row run s where
  I := fun E t => ClosedSet (edge x.rank f) E ∧ G E t
  initial := ⟨fun _ h => h.elim, initial⟩
  step := fun i hi E t u en h hit => ⟨closedStep h.1 en, step i hi E t u h.1 en h.2 hit⟩
  pair := by
    intro i hi j hj inv ind E t ei ej h
    have ranked : x.rank j < x.rank i := inv
    have lt : i < j := by
      by_cases ordered : i < j
      · exact ordered
      · have different : j ≠ i := by rintro rfl; exact (Nat.lt_irrefl _) ranked
        have ji : j < i := by omega
        exact False.elim (ej.1 (ei.2 j ⟨ji, .inl (Nat.le_of_lt ranked)⟩))
    exact swap i hi j hj lt ranked ind E t h.1 ei ej h.2

end EsmSplit.Approaches.Operations.ArithmeticCuts
end
