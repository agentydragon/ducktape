module

public import Std.Data.HashMap.Lemmas

/-! A fixed permutation of occurrence IDs. A footprint is supplied only for
total actions whose effects (including implicit resources) are covered at
every relevant prefix. Unknown actions are barriers, even against empty sets. -/

public section

namespace ScheduleFrontier

structure Access where
  reads : List Nat
  writes : List Nat

abbrev Effect := Option Access
abbrev Table := Std.HashMap Nat Nat

def bound (t : Table) (c : Nat) := t[c]?.getD 0

/-- Raise a set of per-cell bounds, preserving earlier larger ranks. -/
def raiseAll (r : Nat) (t : Table) : List Nat → Table
  | [] => t
  | c :: cs => raiseAll r (t.insert c (max (bound t c) r)) cs

theorem raised (r : Nat) (t : Table) (cs : List Nat) (k : Nat) :
    bound t k ≤ bound (raiseAll r t cs) k ∧
      (k ∈ cs → r ≤ bound (raiseAll r t cs) k) := by
  induction cs generalizing t with
  | nil => simp [raiseAll]
  | cons c cs ih =>
    let t' := t.insert c (max (bound t c) r)
    obtain ⟨old, new⟩ := ih t'
    change bound t k ≤ bound (raiseAll r t' cs) k ∧ _
    by_cases h : k = c
    · subst k
      have here : bound t' c = max (bound t c) r := by simp [t', bound]
      rw [here] at old
      exact ⟨Nat.le_trans (Nat.le_max_left ..) old, fun _ => Nat.le_trans (Nat.le_max_right ..) old⟩
    · have other : bound t' k = bound t k := by simp [t', bound, Std.HashMap.getElem?_insert, Ne.symm h]
      rw [other] at old
      exact ⟨old, fun hk => new ((List.mem_cons.mp hk).resolve_left h)⟩

structure Frontier where
  allRanks : Nat := 0
  barriers : Nat := 0
  writers : Table := {}
  touches : Table := {}

def below (t : Table) (r : Nat) (cs : List Nat) :=
  cs.all fun c => decide (bound t c < r)

/-- Check both sides of a read-modify-write against the old frontier. -/
def allowed (f : Frontier) (r : Nat) : Effect → Bool
  | none => decide (f.allRanks < r)
  | some a => decide (f.barriers < r) && below f.writers r a.reads && below f.touches r a.writes

def advance (f : Frontier) (r : Nat) : Effect → Frontier
  | none => { f with allRanks := max f.allRanks r, barriers := max f.barriers r }
  | some a => { f with
      allRanks := max f.allRanks r
      writers := raiseAll r f.writers a.writes
      touches := raiseAll r (raiseAll r f.touches a.reads) a.writes }

def scan (effect : Nat → Effect) (rank : Nat → Nat) (f : Frontier) : List Nat → Bool
  | [] => true
  | i :: ids =>
    allowed f (rank i) (effect i) && scan effect rank (advance f (rank i) (effect i)) ids

/-- Every earlier action keeps a bound, even after intervening actions. -/
def Covered (f : Frontier) (r : Nat) (e : Effect) : Prop :=
  r ≤ f.allRanks ∧ match e with
    | none => r ≤ f.barriers
    | some a =>
      (∀ c ∈ a.writes, r ≤ bound f.writers c) ∧
      (∀ c, c ∈ a.reads ∨ c ∈ a.writes → r ≤ bound f.touches c)

theorem covered_here (f : Frontier) (r : Nat) (e : Effect) :
    Covered (advance f r e) r e := by
  cases e with
  | none => exact ⟨Nat.le_max_right .., Nat.le_max_right ..⟩
  | some a =>
    refine ⟨Nat.le_max_right .., fun c h => (raised r f.writers a.writes c).2 h, ?_⟩
    intro c h
    have hw := raised r (raiseAll r f.touches a.reads) a.writes c
    exact h.elim (fun hc => Nat.le_trans ((raised r f.touches a.reads c).2 hc) hw.1) hw.2

theorem Covered.keep {f : Frontier} {r : Nat} {e : Effect} (h : Covered f r e)
    (s : Nat) (d : Effect) : Covered (advance f s d) r e := by
  obtain ⟨all, prior⟩ := h
  cases d with
  | none =>
    refine ⟨Nat.le_trans all (Nat.le_max_left ..), ?_⟩
    cases e with
    | none => exact Nat.le_trans prior (Nat.le_max_left ..)
    | some _ => exact prior
  | some b =>
    refine ⟨Nat.le_trans all (Nat.le_max_left ..), ?_⟩
    cases e with
    | none => exact prior
    | some a =>
      refine ⟨fun c hc => Nat.le_trans (prior.1 c hc) (raised s f.writers b.writes c).1, ?_⟩
      intro c hc
      exact Nat.le_trans (prior.2 c hc) (Nat.le_trans (raised s f.touches b.reads c).1
        (raised s (raiseAll s f.touches b.reads) b.writes c).1)

/-- Directed to match source order. In particular both footprints must be known. -/
@[expose] def Independent (e d : Effect) : Prop :=
  ∃ a b, e = some a ∧ d = some b ∧
    (∀ c ∈ b.reads, c ∉ a.writes) ∧
    (∀ c ∈ b.writes, c ∉ a.reads ∧ c ∉ a.writes)

theorem Covered.inversion {f : Frontier} {r s : Nat} {e d : Effect}
    (h : Covered f r e) (ok : allowed f s d = true) (inv : s < r) : Independent e d := by
  obtain ⟨all, prior⟩ := h
  cases d with
  | none =>
    have lt : f.allRanks < s := of_decide_eq_true ok
    omega
  | some b =>
    simp only [allowed, Bool.and_eq_true, decide_eq_true_eq, below, List.all_eq_true] at ok
    cases e with
    | none =>
      have bar : r ≤ f.barriers := prior
      have lt := ok.1.1
      omega
    | some a =>
      refine ⟨a, b, rfl, rfl, ?_, ?_⟩
      · intro c hc hw
        exact (Nat.not_le_of_gt (Nat.lt_trans (ok.1.2 c hc) inv)) (prior.1 c hw)
      · intro c hc
        have separated := Nat.not_le_of_gt (Nat.lt_trans (ok.2 c hc) inv)
        exact ⟨fun hr => separated (prior.2 c (.inl hr)), fun hw => separated (prior.2 c (.inr hw))⟩

theorem Covered.later {effect : Nat → Effect} {rank : Nat → Nat} {f : Frontier}
    {e : Effect} {r : Nat} {ids : List Nat} (h : Covered f r e)
    (ok : scan effect rank f ids = true) :
    ∀ j ∈ ids, rank j < r → Independent e (effect j) := by
  induction ids generalizing f with
  | nil => simp
  | cons i ids ih =>
    simp only [scan, Bool.and_eq_true] at ok
    intro j hj inv
    rcases List.mem_cons.mp hj with eq | mem
    · subst j
      exact h.inversion ok.1 inv
    · exact ih (h.keep (rank i) (effect i)) ok.2 j mem inv

theorem scan_sound {effect : Nat → Effect} {rank : Nat → Nat} {f : Frontier}
    {source : List Nat} (ok : scan effect rank f source = true) :
    source.Pairwise (fun i j => rank j < rank i → Independent (effect i) (effect j)) := by
  induction source generalizing f with
  | nil => exact .nil
  | cons i ids ih =>
    simp only [scan, Bool.and_eq_true] at ok
    exact .cons ((covered_here f (rank i) (effect i)).later ok.2) (ih ok.2)

/-- Rank certificates are checked against actual target order. The list
permutation check here is a reference wrapper, separate from the scan. -/
def validate (effect : Nat → Effect) (rank : Nat → Nat) (source target : List Nat) :=
  decide (source.Nodup ∧ source.Perm target ∧ target.Pairwise (fun i j => rank i < rank j)) &&
    scan effect rank {} source

/-- Both validators supply the same erased evidence to a schedule consumer. -/
structure Accepted (effect : Nat → Effect) (rank : Nat → Nat) (source target : List Nat) : Prop where
  nodup : source.Nodup
  perm : source.Perm target
  ordered : target.Pairwise (fun i j => rank i < rank j)
  scanned : scan effect rank {} source = true

theorem validate_iff {effect : Nat → Effect} {rank : Nat → Nat} {source target : List Nat} :
    validate effect rank source target = true ↔ Accepted effect rank source target := by
  simp only [validate, Bool.and_eq_true, decide_eq_true_eq]
  exact ⟨fun ⟨⟨nd, perm, ord⟩, ok⟩ => ⟨nd, perm, ord, ok⟩,
    fun h => ⟨⟨h.nodup, h.perm, h.ordered⟩, h.scanned⟩⟩

theorem validate_accepted {effect : Nat → Effect} {rank : Nat → Nat}
    {source target : List Nat} (ok : validate effect rank source target = true) :
    Accepted effect rank source target := validate_iff.mp ok

theorem validate_sound {effect : Nat → Effect} {rank : Nat → Nat}
    {source target : List Nat} (ok : validate effect rank source target = true) :
    source.Nodup ∧ source.Perm target ∧ target.Pairwise (fun i j => rank i < rank j) ∧
      source.Pairwise (fun i j => rank j < rank i → Independent (effect i) (effect j)) := by
  obtain ⟨nd, perm, ordered, scanned⟩ := validate_accepted ok
  exact ⟨nd, perm, ordered, scan_sound scanned⟩

private def exampleEffect : Nat → Effect
  | 0 | 1 => some ⟨[0], []⟩
  | 2 => some ⟨[], [0]⟩
  | 3 => some ⟨[0], [0]⟩
  | 4 => some ⟨[], []⟩
  | 5 => some ⟨[], [1]⟩
  | _ => none

private def test (source target : List Nat) : Bool :=
  validate exampleEffect (fun i => target.idxOf i + 1) source target

-- Two readers can cross, but the second source reader can hide the first's rank.
#guard test [0, 1, 2] [1, 0, 2]
#guard !test [0, 1, 2] [1, 2, 0]
#guard !test [2, 0] [0, 2]
-- A read-modify-write tests old bounds, then blocks both later reads and writes.
#guard test [2, 3, 5] [2, 5, 3]
#guard !test [0, 3] [3, 0]
#guard !test [3, 0] [0, 3]
#guard !test [3, 2] [2, 3]
-- Unknowns block even empty footprints in either direction.
#guard test [0, 1, 6, 4, 5] [1, 0, 6, 5, 4]
#guard !test [6, 4] [4, 6]
#guard !test [4, 6] [6, 4]
#guard !test [0, 0] [0, 0]
#guard !test [0, 1] [0, 0]
#guard !test [0, 1] [0, 4]
#guard !validate exampleEffect (· + 1) [0, 2] [2, 0]

section Exchange

variable {effect : Nat → Effect} {rank : Nat → Nat} {P : List Nat → Prop}

/-- The local semantic obligation is indexed by the *current* prefix.
P can retain invariants of all reached cuts along with the original observation. -/
@[expose] def Closed (effect : Nat → Effect) (rank : Nat → Nat) (P : List Nat → Prop) : Prop :=
  ∀ pre i j tail, rank j < rank i → Independent (effect i) (effect j) →
    P (pre ++ i :: j :: tail) → P (pre ++ j :: i :: tail)

private theorem pull (step : Closed effect rank P) (pre left : List Nat) (j : Nat) (right : List Nat)
    (cross : ∀ i ∈ left, rank j < rank i ∧ Independent (effect i) (effect j))
    (start : P (pre ++ (left ++ j :: right))) : P (pre ++ j :: (left ++ right)) := by
  induction left generalizing pre with
  | nil => exact start
  | cons i left ih =>
    have mid := ih (pre ++ [i]) (fun k hk => cross k (List.mem_cons_of_mem _ hk))
      (by simpa using start)
    obtain ⟨lt, comm⟩ := cross i (by simp)
    exact step pre i j (left ++ right) lt comm (by simpa using mid)

private theorem reorder (step : Closed effect rank P) (pre source target : List Nat)
    (perm : source.Perm target) (ordered : target.Pairwise (fun i j => rank i < rank j))
    (inv : source.Pairwise (fun i j => rank j < rank i → Independent (effect i) (effect j)))
    (start : P (pre ++ source)) : P (pre ++ target) := by
  induction target generalizing source pre with
  | nil =>
    have hempty : source = [] := List.eq_nil_of_length_eq_zero perm.length_eq
    rwa [hempty] at start
  | cons j ids ih =>
    have here : j ∈ source := perm.mem_iff.mpr List.mem_cons_self
    obtain ⟨left, right, rfl⟩ := List.append_of_mem here
    have rest : (left ++ right).Perm ids :=
      List.Perm.cons_inv ((List.perm_middle.symm).trans perm)
    obtain ⟨first, ordered'⟩ := List.pairwise_cons.mp ordered
    obtain ⟨l, tail, between⟩ := List.pairwise_append.mp inv
    have mid := pull step pre left j right (by
      intro i hi
      have lt := first i (rest.mem_iff.mp (List.mem_append_left _ hi))
      exact ⟨lt, between i hi j (by simp) lt⟩) start
    have remaining := List.pairwise_append.mpr
      ⟨l, (List.pairwise_cons.mp tail).2, fun i hi k hk => between i hi k (List.mem_cons_of_mem _ hk)⟩
    simpa using ih (pre ++ [j]) (left ++ right) rest ordered' remaining (by simpa using mid)

/-- The order evidence can come from any checked representation. These
premises are proofs; no list permutation decision runs here. -/
theorem transferOfScan {source target : List Nat} (perm : source.Perm target)
    (ordered : target.Pairwise (fun i j => rank i < rank j))
    (ok : scan effect rank {} source = true)
    (step : Closed effect rank P) (start : P source) : P target :=
  reorder step [] source target perm ordered (scan_sound ok) start

/-- Any schedule property preserved by each actual adjacent exchange
is preserved by the whole accepted permutation. -/
theorem transfer {source target : List Nat} (ok : validate effect rank source target = true)
    (step : Closed effect rank P) (start : P source) : P target := by
  obtain ⟨_, perm, ordered, inv⟩ := validate_sound ok
  exact reorder step [] source target perm ordered inv start

end Exchange

end ScheduleFrontier

end
