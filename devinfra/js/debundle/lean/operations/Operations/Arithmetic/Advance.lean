module

public import Operations.Arithmetic.Cuts
public import Operations.Arithmetic.Prefix
public import Operations.Arithmetic.Exchange

public section

namespace EsmSplit.Approaches.Operations.ArithmeticAdvance

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier SemanticCut ArithmeticCuts ArithmeticPlacement

abbrev Probe := State World.probe

/-- Source-order facts only. Slot i starts at before i and returns normally
at before (i+1). Keep actual linked addresses until projecting scan keys. -/
structure Trace where
  before : Nat → Probe
  row : Nat → LinkedUnit

abbrev Trace.reads (a : Trace) (i : Nat) := ArithmeticFrame.reads (a.row i)
abbrev Trace.writes (a : Trace) (i : Nat) := ArithmeticFrame.writes (a.row i)

abbrev Trace.touch (a : Trace) (i : Nat) := a.reads i ++ a.writes i

/-- The evidence is erased. No per-cut reconstruction of the store is run. -/
def Record (a : Trace) (E : Nat → Prop) (c : Addr) (v : Option CoreJS.Binding) : Prop :=
  ((∀ i, E i → c ∉ a.writes i) ∧ v = (a.before 0).cellAt c) ∨
  ∃ i, E i ∧ c ∈ a.writes i ∧ (∀ j, E j → c ∈ a.writes j → j ≤ i) ∧
    v = (a.before (i+1)).cellAt c

def Store (a : Trace) (E : Nat → Prop) (s : Probe) := ∀ c, Record a E c (s.cellAt c)

theorem agree (atCut : Record a E c v) (atSource : Record a D c u)
    (same : ∀ j, c ∈ a.writes j → (E j ↔ D j)) : v = u := by
  rcases atCut with ⟨none,h⟩ | ⟨i,hi,wi,last,h⟩ <;>
    rcases atSource with ⟨empty,k⟩ | ⟨j,hj,wj,latest,k⟩
  · exact h.trans k.symm
  · exact False.elim (none j ((same j wj).mpr hj) wj)
  · exact False.elim (empty i ((same i wi).mp hi) wi)
  · have eq := Nat.le_antisymm (latest i ((same i wi).mp hi) wi) (last j ((same j wj).mpr hj) wj)
    subst j
    exact h.trans k.symm

theorem seed (a : Trace) : Store a (fun _ => False) (a.before 0) :=
  fun _ => .inl ⟨fun _ h => h.elim, rfl⟩

theorem update {t : Probe} (old : Store a E s)
    (latest : ∀ c ∈ a.writes x, ∀ j, E j → c ∈ a.writes j → j ≤ x)
    (written : ∀ c ∈ a.writes x, t.cellAt c = (a.before (x+1)).cellAt c)
    (frame : ∀ c, c ∉ a.writes x → t.cellAt c = s.cellAt c) : Store a (add E x) t := by
  intro c
  by_cases w : c ∈ a.writes x
  · refine .inr ⟨x,.inr rfl,w,?_,written c w⟩
    rintro j (prior | rfl) mem
    · exact latest c w j prior mem
    · exact Nat.le_refl _
  · rw [frame c w]
    rcases old c with ⟨empty, eq⟩ | ⟨i,hi,wi,last,eq⟩
    · exact .inl ⟨fun j hj => hj.elim (empty j) (fun e => e ▸ w), eq⟩
    · exact .inr ⟨i,.inl hi,wi,fun j hj mem =>
        hj.elim (fun prev => last j prev mem) (fun e => False.elim (w (e ▸ mem))),eq⟩

/-- The same invariant for the original linear prefix. -/
theorem source (a : Trace) (n : Nat)
    (frame : ∀ i < n, ∀ c, c ∉ a.writes i → (a.before (i+1)).cellAt c = (a.before i).cellAt c) :
    Store a (fun j => j < n) (a.before n) := by
  induction n with
  | zero => simpa using seed a
  | succ n ih =>
    have prev := ih (fun i hi => frame i (by omega))
    have next := update prev (x := n) (t := a.before (n+1))
      (fun _ _ j h _ => Nat.le_of_lt h) (fun _ _ => rfl) (frame n (by omega))
    have eq : add (fun j => j < n) n = (fun j => j < n+1) := by
      funext j; apply propext; change (j < n ∨ j = n) ↔ _; omega
    exact eq ▸ next

/-- If the scan calls a footprint known, it must cover the replay
derivation's actual addresses. A barrier needs no such claim. -/
@[expose] def Covers (a : Trace) (f : Nat → Effect) := ∀ i b, f i = some b →
  ArithmeticExchange.Covers (a.row i) b

theorem writerWindow (cov : Covers a f) (closed : ClosedSet (edge r f) E)
    (en : Enabled (edge r f) E x) (touch : c ∈ a.touch x) (w : c ∈ a.writes j) :
    E j ↔ j < x := by
  obtain ⟨earlier,later⟩ := guardWindow closed en
  rcases List.mem_append.mp touch with rd | wr
  · constructor
    · intro done
      by_cases eq : j = x
      · subst j; exact False.elim (en.1 done)
      · by_cases lt : j < x
        · exact lt
        · apply False.elim (later j (by omega) _ done)
          rintro ⟨b,d,hb,hd,_,safe⟩
          exact (safe _ ((cov j d hd).2 c w)).1 ((cov x b hb).1 c rd)
    · intro lt
      apply earlier j lt
      rintro ⟨b,d,hb,hd,safe,_⟩
      exact safe _ ((cov x d hd).1 c rd) ((cov j b hb).2 c w)
  · constructor
    · intro done
      by_cases eq : j = x
      · subst j; exact False.elim (en.1 done)
      · by_cases lt : j < x
        · exact lt
        · apply False.elim (later j (by omega) _ done)
          rintro ⟨b,d,hb,hd,_,safe⟩
          exact (safe _ ((cov j d hd).2 c w)).2 ((cov x b hb).2 c wr)
    · intro lt
      apply earlier j lt
      rintro ⟨b,d,hb,hd,_,safe⟩
      exact (safe _ ((cov x d hd).2 c wr)).2 ((cov j b hb).2 c w)

def Invariant (a : Trace) (r f) (E : Nat → Prop) (s : Probe) :=
  ClosedSet (edge r f) E ∧ Store a E s

theorem initial (a : Trace) (r f) : Invariant a r f (fun _ => False) (a.before 0) :=
  ⟨fun _ h => h.elim, seed a⟩

theorem advance {a : Trace} (cov : Covers a f) (en : Enabled (edge r f) E x)
    (ref : Store a (fun j => j < x) (a.before x))
    (replay : ∀ s : Probe, (∀ c ∈ a.touch x, s.cellAt c = (a.before x).cellAt c) →
      ∃ b : Budget s [row], (∀ c ∈ a.writes x, b.next.cellAt c = (a.before (x+1)).cellAt c) ∧
        (∀ c, c ∉ a.writes x → b.next.cellAt c = s.cellAt c)) :
    ArithmeticPrefix.Step (Invariant a r f) E x row := by
  intro s h
  obtain ⟨b,written,frame⟩ := replay s (fun c t => agree (h.2 c) (ref c) (fun _ w =>
    writerWindow cov h.1 en t w))
  refine ⟨b,closedStep h.1 en,update h.2 ?_ written frame⟩
  intro c w j done other
  exact Nat.le_of_lt ((writerWindow cov h.1 en (List.mem_append_right _ w) other).mp done)

end EsmSplit.Approaches.Operations.ArithmeticAdvance
end
