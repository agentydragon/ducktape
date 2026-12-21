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

def scan {α : Type} (effect : α → Effect) (rank : α → Nat) (f : Frontier) : List α → Bool
  | [] => true
  | i :: ids =>
    allowed f (rank i) (effect i) && scan effect rank (advance f (rank i) (effect i)) ids

/-- The resource test that first refused the current source row. -/
inductive Hazard where
  | currentOpaque | priorOpaque
  | writeRead (key : Nat)
  | readWrite (key : Nat)
  | writeWrite (key : Nat)
  deriving Repr, BEq

structure Hit where
  slot : Nat
  rank : Nat
  priorRank : Nat
  hazard : Hazard
  deriving Repr, BEq

private def firstBound (t : Table) (r : Nat) (cs : List Nat) : Option (Nat × Nat) :=
  match cs with
  | [] => none
  | c :: rest => let b := bound t c; if b < r then firstBound t r rest else some (c,b)

private theorem firstBound_none (t : Table) (r : Nat) (cs : List Nat) :
    (firstBound t r cs).isNone = below t r cs := by
  induction cs with
  | nil => rfl
  | cons c cs ih =>
    by_cases ok : bound t c < r <;> simp [firstBound, below, ok, ih, below] at *

private def firstHit (f : Frontier) (i r : Nat) : Effect → Option Hit
  | none => if f.allRanks < r then none else some ⟨i,r,f.allRanks,.currentOpaque⟩
  | some a =>
    if f.barriers < r then
      match firstBound f.writers r a.reads with
      | some (key,prev) => some ⟨i,r,prev,.writeRead key⟩
      | none =>
        match firstBound f.touches r a.writes with
        | some (key,prev) => some ⟨i,r,prev,
            if bound f.writers key = prev then .writeWrite key else .readWrite key⟩
        | none => none
    else some ⟨i,r,f.barriers,.priorOpaque⟩

private theorem firstHit_none (f : Frontier) (i r : Nat) (e : Effect) :
    (firstHit f i r e).isNone = allowed f r e := by
  cases e with
  | none => by_cases h : f.allRanks < r <;> simp [firstHit, allowed, h]
  | some a =>
    rw [allowed, ← firstBound_none, ← firstBound_none]
    by_cases h : f.barriers < r <;> simp only [firstHit, h, ↓reduceIte, decide_true, decide_false,
      Bool.true_and, Bool.false_and]
    · cases firstBound f.writers r a.reads with
      | some v => cases v; rfl
      | none => cases firstBound f.touches r a.writes with
                | some v => cases v; rfl
                | none => rfl
    · rfl

/-- Keep the failing maximum from the actual scan. Successful rows use the
same frontier update; no list of prior rows is retained or searched. -/
def scanHit (effect : Nat → Effect) (rank : Nat → Nat) (f : Frontier) : List Nat → Option Hit
  | [] => none
  | i :: ids =>
    let e := effect i
    let r := rank i
    match firstHit f i r e with
    | some hit => some hit
    | none => scanHit effect rank (advance f r e) ids

theorem scanHit_erase (effect : Nat → Effect) (rank : Nat → Nat) (f : Frontier) (ids : List Nat) :
    (scanHit effect rank f ids).isNone = scan effect rank f ids := by
  induction ids generalizing f with
  | nil => rfl
  | cons i rest ih =>
    rw [scan, ← firstHit_none f i]
    cases h : firstHit f i (rank i) (effect i) <;> simp [scanHit, h, ih]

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

/-- What the diagnostic claims about the two summaries. An opaque summary
is a conservative scheduling barrier, with no claim about actual effects. -/
def Hazard.matches : Hazard → Effect → Effect → Prop
  | .currentOpaque, _, b => b = none
  | .priorOpaque, a, _ => a = none
  | .writeRead k, some a, some b => k ∈ a.writes ∧ k ∈ b.reads
  | .readWrite k, some a, some b => k ∈ a.reads ∧ k ∈ b.writes
  | .writeWrite k, some a, some b => k ∈ a.writes ∧ k ∈ b.writes
  | _, _, _ => False

private theorem raisedFrom (r : Nat) (t : Table) (cs : List Nat) (k : Nat) :
    bound (raiseAll r t cs) k = bound t k ∨
      bound (raiseAll r t cs) k = r ∧ k ∈ cs := by
  induction cs generalizing t with
  | nil => exact .inl rfl
  | cons c cs ih =>
    let t' := t.insert c (max (bound t c) r)
    change bound (raiseAll r t' cs) k = _ ∨ _
    rcases ih t' with old | ⟨eq, mem⟩
    · by_cases same : k = c
      · subst k
        have v : bound t' c = max (bound t c) r := by simp [t', bound]
        by_cases le : r ≤ bound t c
        · exact .inl (old.trans (v.trans (Nat.max_eq_left le)))
        · exact .inr ⟨old.trans (v.trans (Nat.max_eq_right (by omega))), by simp⟩
      · exact .inl (old.trans (by simp [t', bound, Std.HashMap.getElem?_insert, Ne.symm same]))
    · exact .inr ⟨eq, List.mem_cons_of_mem _ mem⟩

private def Origin (seen : Nat → Prop) (rank : Nat → Nat) (r : Nat) (P : Nat → Prop) :=
  r = 0 ∨ ∃ j, seen j ∧ rank j = r ∧ P j

private def Wrote (fx : Nat → Effect) (k j : Nat) := ∃ a, fx j = some a ∧ k ∈ a.writes
private def Touched (fx : Nat → Effect) (k j : Nat) :=
  ∃ a, fx j = some a ∧ (k ∈ a.reads ∨ k ∈ a.writes)

private structure History (seen : Nat → Prop) (rank : Nat → Nat) (fx : Nat → Effect) (f : Frontier) : Prop where
  allR : Origin seen rank f.allRanks fun _ => True
  bar : Origin seen rank f.barriers fun j => fx j = none
  wr : ∀ k, Origin seen rank (bound f.writers k) (Wrote fx k)
  touch : ∀ k, Origin seen rank (bound f.touches k) (Touched fx k)
  covered : ∀ j, seen j → Covered f (rank j) (fx j)

private theorem Origin.old (h : Origin seen rank r P) (i : Nat) :
    Origin (fun j => seen j ∨ j = i) rank r P := by
  rcases h with h | ⟨j,s,e,p⟩
  · exact .inl h
  · exact .inr ⟨j,.inl s,e,p⟩

private theorem Origin.addMax (h : Origin seen rank r P) (hi : P i) :
    Origin (fun j => seen j ∨ j = i) rank (max r (rank i)) P := by
  by_cases le : rank i ≤ r
  · rw [Nat.max_eq_left le]; exact h.old i
  · exact .inr ⟨i,.inr rfl,(Nat.max_eq_right (by omega)).symm,hi⟩

private theorem History.step (h : History seen rank fx f) (i : Nat) :
    History (fun j => seen j ∨ j = i) rank fx (advance f (rank i) (fx i)) := by
  have cov : ∀ j, seen j ∨ j = i → Covered (advance f (rank i) (fx i)) (rank j) (fx j) := by
    rintro j (old | rfl)
    · exact (h.covered j old).keep _ _
    · exact covered_here ..
  cases he : fx i with
  | none =>
    rw [he] at cov
    exact ⟨h.allR.addMax trivial, h.bar.addMax he, fun k => (h.wr k).old i,
      fun k => (h.touch k).old i, cov⟩
  | some a =>
    rw [he] at cov
    refine ⟨h.allR.addMax trivial, h.bar.old i, ?_, ?_, cov⟩
    · intro k
      change Origin _ _ (bound (raiseAll (rank i) f.writers a.writes) k) _
      rcases raisedFrom (rank i) f.writers a.writes k with old | ⟨eq,mem⟩
      · rw [old]; exact (h.wr k).old i
      · exact .inr ⟨i,.inr rfl,eq.symm,a,he,mem⟩
    · intro k
      let t := raiseAll (rank i) f.touches a.reads
      change Origin _ _ (bound (raiseAll (rank i) t a.writes) k) _
      rcases raisedFrom (rank i) t a.writes k with old | ⟨eq,mem⟩
      · rw [old]
        rcases raisedFrom (rank i) f.touches a.reads k with prior | ⟨eq,mem⟩
        · change Origin _ _ (bound (raiseAll _ _ _) _) _; rw [prior]; exact (h.touch k).old i
        · exact .inr ⟨i,.inr rfl,eq.symm,a,he,.inl mem⟩
      · exact .inr ⟨i,.inr rfl,eq.symm,a,he,.inr mem⟩

private theorem Origin.get (h : Origin seen rank r P) (pos : 0 < r) :
    ∃ j, seen j ∧ rank j = r ∧ P j := h.resolve_left (by omega)

private theorem firstBound_spec {t r cs k b} (hit : firstBound t r cs = some (k,b)) :
    k ∈ cs ∧ bound t k = b ∧ r ≤ b := by
  induction cs with
  | nil => contradiction
  | cons c cs ih =>
    simp only [firstBound] at hit
    split at hit
    · obtain ⟨m,h⟩ := ih hit
      exact ⟨List.mem_cons_of_mem _ m,h⟩
    · cases hit
      exact ⟨List.mem_cons_self,rfl,by omega⟩

private theorem History.hit (h : History seen rank fx f) (pos : 0 < rank i)
    (got : firstHit f i (rank i) (fx i) = some b) :
    b.slot = i ∧ b.rank = rank i ∧ b.rank ≤ b.priorRank ∧
    ∃ j, seen j ∧ rank j = b.priorRank ∧ b.hazard.matches (fx j) (fx i) := by
  cases he : fx i with
  | none =>
    rw [he] at got
    simp only [firstHit] at got
    split at got <;> cases got
    obtain ⟨j,s,r,_⟩ := h.allR.get (by omega)
    exact ⟨rfl,rfl,by dsimp; omega,j,s,r,rfl⟩
  | some a =>
    rw [he] at got
    simp only [firstHit] at got
    split at got
    · cases rd : firstBound f.writers (rank i) a.reads with
      | some v =>
        obtain ⟨k,p⟩ := v
        simp only [rd, Option.some.injEq] at got
        subst b
        obtain ⟨mem,eq,le⟩ := firstBound_spec rd
        obtain ⟨j,s,r,v,ev,w⟩ := (h.wr k).get (by omega)
        exact ⟨rfl,rfl,le,j,s,r.trans eq,by simpa [ev,Hazard.matches] using And.intro w mem⟩
      | none =>
        cases wr : firstBound f.touches (rank i) a.writes with
        | none => simp [rd, wr] at got
        | some v =>
          obtain ⟨k,p⟩ := v
          simp only [rd, wr, Option.some.injEq] at got
          subst b
          obtain ⟨mem,eq,le⟩ := firstBound_spec wr
          by_cases isWr : bound f.writers k = p
          · obtain ⟨j,s,r,v,ev,w⟩ := (h.wr k).get (by omega)
            exact ⟨rfl,rfl,le,j,s,r.trans isWr,by simpa [ev,isWr,Hazard.matches] using And.intro w mem⟩
          · obtain ⟨j,s,r,v,ev,t⟩ := (h.touch k).get (by omega)
            have rdMem : k ∈ v.reads := by
              apply t.resolve_right
              intro wrote
              have cov := h.covered j s
              unfold Covered at cov
              rw [ev] at cov
              have lower := cov.2.1 k wrote
              obtain ⟨w,sw,rw',a',ew,mem'⟩ := (h.wr k).get (by omega)
              have cw := h.covered w sw
              unfold Covered at cw
              rw [ew] at cw
              have upper := cw.2.2 k (.inr mem')
              omega
            exact ⟨rfl,rfl,le,j,s,r.trans eq,by simpa [ev,isWr,Hazard.matches] using And.intro rdMem mem⟩
    · cases got
      obtain ⟨j,s,r,e⟩ := h.bar.get (by omega)
      exact ⟨rfl,rfl,by dsimp; omega,j,s,r,e⟩

/-- The maximum used by the first failed test is attained by a strictly earlier
source slot. A checked index below upgrades the rank bound to a strict inversion. -/
theorem scanHit_origin (fx : Nat → Effect) (rank : Nat → Nat) (n : Nat)
    (positive : ∀ i, 0 < rank i) {b} (got : scanHit fx rank {} (List.range n) = some b) :
    b.slot < n ∧ b.rank = rank b.slot ∧ b.rank ≤ b.priorRank ∧
    ∃ j, j < b.slot ∧ rank j = b.priorRank ∧ b.hazard.matches (fx j) (fx b.slot) := by
  have go (xs : List Nat) (ordered : xs.Pairwise (· < ·)) (small : ∀ i ∈ xs, i < n)
      {seen f} (h : History seen rank fx f) (earlier : ∀ j, seen j → ∀ i ∈ xs, j < i)
      (hit : scanHit fx rank f xs = some b) :
      b.slot < n ∧ b.rank = rank b.slot ∧ b.rank ≤ b.priorRank ∧
      ∃ j, j < b.slot ∧ rank j = b.priorRank ∧ b.hazard.matches (fx j) (fx b.slot) := by
    induction xs generalizing f seen with
    | nil => contradiction
    | cons i xs ih =>
      have parts := List.pairwise_cons.mp ordered
      cases atI : firstHit f i (rank i) (fx i) with
      | some v =>
        simp only [scanHit, atI, Option.some.injEq] at hit
        subst v
        obtain ⟨slot,r,le,j,s,prev,cause⟩ := h.hit (positive i) atI
        exact ⟨slot ▸ small i List.mem_cons_self,slot ▸ r,le,j,
          slot ▸ earlier j s i List.mem_cons_self,prev,slot ▸ cause⟩
      | none =>
        simp only [scanHit, atI] at hit
        apply ih parts.2 (fun k m => small k (.tail _ m)) (h.step i) _ hit
        rintro j (s | rfl) k m
        · exact earlier j s k (.tail _ m)
        · exact parts.1 k m
  exact go _ List.pairwise_lt_range (fun _ => List.mem_range.mp)
    (seen := fun _ => False) ⟨.inl rfl,.inl rfl,fun _ => .inl (by simp [bound]),
      fun _ => .inl (by simp [bound]),fun _ h => h.elim⟩ (by intros; contradiction) got

/-- Directed to match source order. In particular both footprints must be known. -/
@[expose] def Independent (e d : Effect) : Prop :=
  ∃ a b, e = some a ∧ d = some b ∧
    (∀ c ∈ b.reads, c ∉ a.writes) ∧
    (∀ c ∈ b.writes, c ∉ a.reads ∧ c ∉ a.writes)

theorem Covered.inversion {f : Frontier} {r s : Nat} {e d : Effect}
    (h : Covered f r e) (ok : allowed f s d = true) (inv : s ≤ r) : Independent e d := by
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
        exact (Nat.not_le_of_gt (Nat.lt_of_lt_of_le (ok.1.2 c hc) inv)) (prior.1 c hw)
      · intro c hc
        have separated := Nat.not_le_of_gt (Nat.lt_of_lt_of_le (ok.2 c hc) inv)
        exact ⟨fun hr => separated (prior.2 c (.inl hr)), fun hw => separated (prior.2 c (.inr hw))⟩

theorem Covered.later {α : Type} {effect : α → Effect} {rank : α → Nat} {f : Frontier}
    {e : Effect} {r : Nat} {ids : List α} (h : Covered f r e)
    (ok : scan effect rank f ids = true) :
    ∀ j ∈ ids, rank j ≤ r → Independent e (effect j) := by
  induction ids generalizing f with
  | nil => simp
  | cons i ids ih =>
    simp only [scan, Bool.and_eq_true] at ok
    intro j hj inv
    rcases List.mem_cons.mp hj with eq | mem
    · subst j
      exact h.inversion ok.1 inv
    · exact ih (h.keep (rank i) (effect i)) ok.2 j mem inv

theorem scan_order {α : Type} {effect : α → Effect} {rank : α → Nat} {f : Frontier}
    {source : List α} (ok : scan effect rank f source = true) :
    source.Pairwise (fun i j => rank j ≤ rank i → Independent (effect i) (effect j)) := by
  induction source generalizing f with
  | nil => exact .nil
  | cons i ids ih =>
    simp only [scan, Bool.and_eq_true] at ok
    exact .cons ((covered_here f (rank i) (effect i)).later ok.2) (ih ok.2)

theorem scan_sound {effect : Nat → Effect} {rank : Nat → Nat} {f : Frontier}
    {source : List Nat} (ok : scan effect rank f source = true) :
    source.Pairwise (fun i j => rank j < rank i → Independent (effect i) (effect j)) :=
  (scan_order ok).imp fun h inv => h (Nat.le_of_lt inv)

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
