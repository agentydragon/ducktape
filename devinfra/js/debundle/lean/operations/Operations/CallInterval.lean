module

public import Operations.EarlierMove
public import Operations.ProjectedSchedule

public section

namespace EsmSplit.Approaches.Operations.CallInterval

open CoreJS SemanticCut ProjectedSchedule ScheduleFrontier

/-- Source slots are dense. Every ascending source pair inverted by this plan
moves the same call across a peer inside the supplied interval. -/
structure Shape (p : Plan) (lo call : Nat) : Prop where
  callIn : call ∈ p.source
  earlier : ∀ k < call, k ∈ p.source
  inversion : ∀ i ∈ p.source, ∀ j ∈ p.source, i < j → p.rank j < p.rank i → j = call ∧ lo ≤ i
  ordered : ∀ i ∈ p.source, ∀ j ∈ p.source, i < j → p.rank i ≤ p.rank j → p.edge i j

/-- Adapter for an already checked one-call rank certificate. No rank
vector, interval search or effect scan is part of this proof. -/
theorem ofDense {p : Plan} {lo c n : Nat} (src : p.source = List.range n) (bound : c < n)
    (move : ∀ {i j}, i < j → j < n → p.rank j < p.rank i → j = c ∧ lo ≤ i)
    (ordered : ∀ i j, i < j → p.rank i ≤ p.rank j → p.edge i j) : Shape p lo c where
  callIn := by simpa only [src, List.mem_range] using bound
  earlier := fun k lt => by simpa only [src, List.mem_range] using Nat.lt_trans lt bound
  inversion := fun _ _ _ hj lt inv => move lt (List.mem_range.mp (src ▸ hj)) inv
  ordered := fun i _ j _ => ordered i j

/-- Use the ranks of this plan, and check that the row for which the
caller saved prefix and pair evidence is the one that moved. -/
theorem ofMove {p : Plan} {c n : Nat} (move : EarlierMove.Shape p.rank n)
    (src : p.source = List.range n) (moved : move.moved = c)
    (ordered : ∀ i j, i < j → p.rank i ≤ p.rank j → p.edge i j) : Shape p move.lo c := by
  subst c
  exact ofDense src move.bound (fun lt hj => (move.inversion lt hj).mp) ordered

private theorem Shape.peers {p lo c} (h : Shape p lo c) {k x}
    (kIn : k ∈ p.source) (xIn : x ∈ p.source) (lt : k < x) (peer : x ≠ c) : p.edge k x := by
  apply h.ordered k kIn x xIn lt
  exact Nat.le_of_not_gt fun inv => peer (h.inversion k kIn x xIn lt inv).1

abbrev before (k : Nat) : Nat → Prop := fun i => i < k

variable {w : World} {p : Plan} {lo c : Nat} {row : Nat → LinkedUnit}
  {run : List LinkedUnit → M w Unit} {s : State w}

/-- R k describes only a successful source prefix of length k. The caller
does not supply the result of the call, the last peer, or a tail budget. -/
structure Steps (p : Plan) (lo c : Nat) (row : Nat → LinkedUnit)
    (run : List LinkedUnit → M w Unit) (s : State w) where
  R : Nat → State w → Prop
  start : lo < c → R 0 s
  advance : ∀ k, lo < c → k+1 < c → Enabled p.edge (before k) k →
    ∀ t u, R k t → run [row k] t = .ok () u → R (k+1) u
  pair : ∀ k, lo ≤ k → k < c → p.rank c < p.rank k → Independent (p.effect k) (p.effect c) →
    Enabled p.edge (before k) k → Enabled p.edge (before k) c →
    ∀ t, R k t → run [row k,row c] t = run [row c,row k] t

private inductive Live (R : Nat → State w → Prop) (lo c : Nat) (E : Nat → Prop) (t : State w) : Prop where
  | empty (h : ¬lo < c)
  | called (h : E c)
  | exhausted (h : ∀ i < c, E i)
  | waiting (k : Nat) (nonempty : lo < c) (next : k < c) (set : E = before k) (reached : R k t)

private theorem nextPeer (h : Shape p lo c) {k x} (next : k < c)
    (xIn : x ∈ p.source) (peer : x ≠ c) (en : Enabled p.edge (before k) x) : x = k := by
  have lower : ¬x < k := en.1
  have upper : ¬k < x := fun lt => Nat.lt_irrefl k (en.2 k (h.peers (h.earlier k next) xIn lt peer))
  omega

def cuts (h : Shape p lo c) (steps : Steps p lo c row run s) : Cuts p row run s where
  I := Live steps.R lo c
  initial := by
    by_cases active : lo < c
    · exact .waiting 0 active (by omega) (funext fun _ => propext (by simp [before])) (steps.start active)
    · exact .empty active
  step := by
    intro x hx E t u en live hit
    cases live with
    | empty no => exact .empty no
    | called done => exact .called (.inl done)
    | exhausted done => exact .exhausted fun i lt => .inl (done i lt)
    | waiting k active next set reached =>
      subst E
      by_cases call : x = c
      · exact .called (.inr call.symm)
      · have eq := nextPeer h next hx call en
        subst x
        have set : add (before k) k = before (k+1) := by
          funext i
          apply propext
          change (i < k ∨ i = k) ↔ i < k+1
          omega
        by_cases more : k+1 < c
        · exact .waiting (k+1) active more set (steps.advance k active more en t u reached hit)
        · exact .exhausted fun i lt => by rw [set]; change i < k+1; omega
  pair := by
    intro i hi j hj inv ind E t ei ej live
    by_cases lt : i < j
    · obtain ⟨rfl, low⟩ := h.inversion i hi j hj lt inv
      cases live with
      | empty no => exact False.elim (no (Nat.lt_of_le_of_lt low lt))
      | called done => exact (ej.1 done).elim
      | exhausted done => exact (ei.1 (done _ lt)).elim
      | waiting k _ next set reached =>
        subst E
        have eq := nextPeer h next hi (Nat.ne_of_lt lt) ei
        subst i
        exact steps.pair k low lt inv ind ei ej t reached
    · have ne : i ≠ j := fun eq => Nat.lt_irrefl _ (eq ▸ inv)
      exact (ej.1 (ei.2 _ (h.ordered j hj i hi (by omega) (Nat.le_of_lt inv)))).elim

theorem both (h : Shape p lo c) (n : Nat)
    (eval : Steps p lo c row (runUnits n) s)
    (machine : Steps p lo c row (Machine.runUnits n) s) :
    runUnits n (p.source.map row) s = runUnits n (p.target.map row) s ∧
    Machine.runUnits n (p.source.map row) s = Machine.runUnits n (p.target.map row) s :=
  ⟨ProjectedSchedule.eval n (cuts h eval), ProjectedSchedule.machine n (cuts h machine)⟩

end EsmSplit.Approaches.Operations.CallInterval

end
