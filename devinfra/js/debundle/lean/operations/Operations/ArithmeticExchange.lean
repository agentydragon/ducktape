module

public import Operations.ArithmeticFrame
public import Operations.ScalarSchedule

@[expose] public section

namespace EsmSplit.Approaches.Operations.ArithmeticExchange

open CoreJS CoreJS.LinkedBehavior ArithmeticPlacement ArithmeticFrame ScheduleFrontier

private abbrev applyWrites (s : State World.probe) (xs : List Addr) (v : Val) :=
  xs.foldl (fun t a => t.assign a v) s

private theorem assignPast (s : State World.probe) (a : Addr) (v : Val) (ys : List Addr) (z : Val)
    (sep : ∀ y ∈ ys, a ≠ y) :
    applyWrites (s.assign a v) ys z = (applyWrites s ys z).assign a v := by
  induction ys generalizing s with
  | nil => rfl
  | cons b ys ih =>
    change applyWrites ((s.assign a v).assign b z) ys z = (applyWrites (s.assign b z) ys z).assign a v
    rw [s.assign_comm a b v z (sep _ List.mem_cons_self)]
    exact ih _ (fun c hc => sep c (List.mem_cons_of_mem _ hc))

private theorem applyComm (s : State World.probe) (xs ys : List Addr) (v z : Val)
    (sep : ∀ x ∈ xs, ∀ y ∈ ys, x ≠ y) :
    applyWrites (applyWrites s xs v) ys z = applyWrites (applyWrites s ys z) xs v := by
  induction xs generalizing s with
  | nil => rfl
  | cons a xs ih =>
    change applyWrites (applyWrites (s.assign a v) xs v) ys z =
      applyWrites ((applyWrites s ys z).assign a v) xs v
    rw [ih _ (fun c hc => sep c (List.mem_cons_of_mem _ hc)), assignPast _ _ _ _ _ (sep _ List.mem_cons_self)]

private theorem reset (s : State World.probe) (xs : List Addr) (v : Val) :
    applyWrites {s with region := 0} xs v = {applyWrites s xs v with region := 0} := by
  induction xs generalizing s with
  | nil => rfl
  | cons a xs ih => exact ih (s.assign a v)

/-- Only writes from different rows must be disjoint. Keep the order within each row. -/
theorem postComm (s : State World.probe) (xs ys : List Addr) (v z : Val)
    (sep : ∀ x ∈ xs, ∀ y ∈ ys, x ≠ y) :
    post (post s xs v) ys z = post (post s ys z) xs v := by
  change {applyWrites {applyWrites s xs v with region := 0} ys z with region := 0} =
    {applyWrites {applyWrites s ys z with region := 0} xs v with region := 0}
  rw [reset, reset, applyComm s xs ys v z sep]

private theorem one {s u} (b : Budget s [u]) : Row s u b.next b.depth := by
  obtain ⟨_,depth,rs⟩ := b
  cases rs with
  | cons h tail => cases tail; simpa using h

private theorem two {s u v} (a : Budget s [u]) (b : Budget a.next [v]) :
    Rows s [u,v] b.next (max a.depth b.depth) := by
  simpa using Rows.cons (one a) (.cons (one b) .nil)

private theorem machinePair {s u v} (a : Budget s [u]) (b : Budget a.next [v]) (w d n) :
    Machine.runUnits n [u,v] (linkState w d s) =
      if n < max a.threshold b.threshold then .fuel else .ok () (linkState w d b.next) := by
  rw [show [u,v] = [u] ++ [v] from rfl,
    OrderedRows.append (Machine.runUnits n) (Machine.execStmt n) (fun _ _ => rfl) rfl,
    M.bind_apply, a.toPrefixBudget.run n w trivial d]
  by_cases low : n < a.threshold
  · rw [ite_eq_left low, ite_eq_left (show n < max a.threshold b.threshold by omega)]
  · rw [ite_eq_right low]
    change Machine.runUnits n [v] (linkState w d a.next) = _
    rw [b.toPrefixBudget.run n w trivial d]
    simp only [show (n < max a.threshold b.threshold) ↔ n < b.threshold by omega]

/-- The frontier may conservatively include extra keys. -/
abbrev Covers (u : LinkedUnit) (a : Access) : Prop :=
  (∀ c ∈ reads u, ScalarSchedule.key c ∈ a.reads) ∧
  (∀ c ∈ writes u, ScalarSchedule.key c ∈ a.writes)

private theorem unchanged {s u} (b : Budget s [u]) (f : Recipe s u b.next) (c)
    (away : c ∉ writes u) : b.next.cellAt c = s.cellAt c :=
  Replay.unchanged (s := s) (last := b.next)
    ⟨b, f.value, f.reference, f.reference, fun _ _ => rfl⟩ c away

/-- Both rows must already be enabled at this state. Independence alone
does not rule out an abrupt completion before the other row writes. -/
theorem comparison {s u v la ra} (l : Budget s [u]) (r : Budget s [v])
    (lf : Covers u la) (rf : Covers v ra) (ind : Independent (some la) (some ra)) :
    Comparison s [u,v] [v,u] := by
  obtain ⟨_,_,eq₁,eq₂,readSafe,writeSafe⟩ := ind
  cases eq₁; cases eq₂
  obtain ⟨x,xd,xt⟩ := recipe l
  obtain ⟨y,yd,yt⟩ := recipe r
  obtain ⟨r',postR,depthR,costR⟩ := y.atState l.next (by
    intro a ha
    apply unchanged l x
    intro hit
    rcases List.mem_append.mp ha with h | h
    · exact readSafe _ (rf.1 _ h) (lf.2 _ hit)
    · exact (writeSafe _ (rf.2 _ h)).2 (lf.2 _ hit))
  obtain ⟨l',postL,depthL,costL⟩ := x.atState r.next (by
    intro a ha
    apply unchanged r y
    intro hit
    have safe := writeSafe _ (rf.2 _ hit)
    rcases List.mem_append.mp ha with h | h
    · exact safe.1 (lf.1 _ h)
    · exact safe.2 (lf.2 _ h))
  have same : r'.next = l'.next := by
    rw [postR, postL]
    refine (congrArg (fun t => post t (writes v) y.value) x.reference).trans
      ((postComm s _ _ _ _ ?_).trans (congrArg (fun t => post t (writes u) x.value) y.reference.symm))
    intro a ha b hb eq
    subst b
    exact (writeSafe _ (rf.2 _ hb)).2 (lf.2 _ ha)
  refine ⟨⟨_,_,two l r', ?_⟩, ?_⟩
  · rw [same, depthR, yd, Nat.max_comm]
    simpa only [depthL, xd] using two r l'
  · intro w d n
    rw [machinePair l r', machinePair r l', costR, costL, xt, yt, Nat.max_comm l.threshold, same]

/-- Fill Guards.exchange from any enabled-singleton provider, e.g. the two
budgets already supplied by Guards.advance. Access coverage is a row fact,
independent of the candidate rank and the dynamic state. -/
theorem forPlan {p : ProjectedSchedule.Plan} {row : Nat → LinkedUnit}
    {P : (Nat → Prop) → State World.probe → Prop}
    (ready : ∀ i ∈ p.source, ∀ E s, SemanticCut.Enabled p.edge E i → P E s → Nonempty (Budget s [row i]))
    (covered : ∀ i ∈ p.source, ∀ acc, p.effect i = some acc →
      Covers (row i) acc)
    (i) (hi : i ∈ p.source) (j) (hj : j ∈ p.source) (_inv : p.rank j < p.rank i)
    (ind : Independent (p.effect i) (p.effect j)) (E s)
    (ei : SemanticCut.Enabled p.edge E i) (ej : SemanticCut.Enabled p.edge E j) (live : P E s) :
    Comparison s [row i,row j] [row j,row i] := by
  obtain ⟨l⟩ := ready i hi E s ei live
  obtain ⟨r⟩ := ready j hj E s ej live
  obtain ⟨la,ra,hl,hr,hrd,hwr⟩ := ind
  exact comparison l r (covered i hi la hl) (covered j hj ra hr) ⟨_,_,rfl,rfl,hrd,hwr⟩

end EsmSplit.Approaches.Operations.ArithmeticExchange

end
