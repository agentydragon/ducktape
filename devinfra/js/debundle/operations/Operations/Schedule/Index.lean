module

public import Operations.Schedule.Frontier

/-! The caller supplies occurrence keys in both actual schedules, plus a
proposed slot bijection. Only dense slots index arrays. Keys do not
certify which linked rows or footprints the caller attached to them. -/

public section

namespace ScheduleFrontier

structure ScheduleIndex where
  sourceKeys : Array Nat
  targetKeys : Array Nat
  forward : Array Nat
  inverse : Array Nat

namespace ScheduleIndex

/-- Derive witnesses from occurrence IDs. Missing entries map out of
bounds. The tables are untrusted: check sizes, keys and both directions. -/
@[expose] def ofKeys (src dst : List Nat) : ScheduleIndex :=
  let s := Std.HashMap.ofList src.zipIdx
  let t := Std.HashMap.ofList dst.zipIdx
  let n := src.length
  ⟨src.toArray, dst.toArray, (src.map fun i => t[i]?.getD n).toArray,
    (dst.map fun i => s[i]?.getD n).toArray⟩

abbrev source (x : ScheduleIndex) := List.range x.sourceKeys.size
abbrev target (x : ScheduleIndex) := x.inverse.toList

/-- The default is irrelevant: both directions require in-bounds slots. -/
@[expose] def slot (xs : Array Nat) (i : Nat) := xs[i]?.getD xs.size

@[expose] def rank (x : ScheduleIndex) (i : Nat) := slot x.forward i + 1

private def fresh (seen : Std.HashMap Nat Unit) : List Nat → Bool
  | [] => true
  | k :: ks => !(seen.contains k) && fresh (seen.insert k ()) ks

private theorem fresh_sound {seen : Std.HashMap Nat Unit} {ks : List Nat}
    (ok : fresh seen ks = true) : ks.Nodup ∧ ∀ k ∈ ks, k ∉ seen := by
  induction ks generalizing seen with
  | nil => simp
  | cons k ks ih =>
    simp only [fresh, Bool.and_eq_true] at ok
    obtain ⟨nd, away⟩ := ih ok.2
    constructor
    · exact List.nodup_cons.mpr ⟨fun h => away k h (by simp), nd⟩
    · intro v hv
      rcases List.mem_cons.mp hv with rfl | h
      · simpa using ok.1
      · exact fun mem => away v h (by simp [mem])

@[expose] def Matches (a b f g : Array Nat) (i : Nat) : Prop :=
  slot f i < b.size ∧ slot g (slot f i) = i ∧ slot b (slot f i) = slot a i

private def checkWay (a b f g : Array Nat) :=
  (List.range a.size).all fun i =>
    let j := slot f i
    decide (j < b.size) && decide (slot g j = i) && decide (slot b j = slot a i)

private theorem checkWay_sound {a b f g : Array Nat} (ok : checkWay a b f g = true) :
    ∀ i, i < a.size → Matches a b f g i := by
  simp only [checkWay, List.all_eq_true, List.mem_range, Bool.and_eq_true, decide_eq_true_eq] at ok
  intro i hi
  exact ⟨(ok i hi).1.1, (ok i hi).1.2, (ok i hi).2⟩

def check (x : ScheduleIndex) : Bool :=
  let n := x.sourceKeys.size
  decide (x.targetKeys.size = n ∧ x.forward.size = n ∧ x.inverse.size = n) &&
  fresh {} x.sourceKeys.toList &&
  checkWay x.sourceKeys x.targetKeys x.forward x.inverse &&
  checkWay x.targetKeys x.sourceKeys x.inverse x.forward

def validate (x : ScheduleIndex) (effect : Nat → Effect) :=
  x.check && scan effect x.rank {} x.source

/-- Distinguish key errors on the failure path, in source-first order. -/
def checkKeys (x : ScheduleIndex) : Except String (PLift (x.check = true)) := do
  if ok : x.check then return ⟨ok⟩
  unless fresh {} x.sourceKeys.toList do throw "duplicate source occurrence"
  unless fresh {} x.targetKeys.toList do throw "duplicate target occurrence"
  throw "different occurrence sets"

theorem validated {x : ScheduleIndex} {effect : Nat → Effect}
    (keys : x.check = true) (ok : scan effect x.rank {} x.source = true) :
    x.validate effect = true := Bool.and_eq_true_iff.mpr ⟨keys, ok⟩

/-- A finite list with no duplicates cannot be a proper subset of
another list of the same length. This proof is erased. -/
private theorem sameSize {xs ys : List Nat} (nd : xs.Nodup) (incl : xs ⊆ ys)
    (size : xs.length = ys.length) : xs.Perm ys := by
  induction xs generalizing ys with
  | nil =>
    have h := List.eq_nil_of_length_eq_zero size.symm
    subst ys
    exact .nil
  | cons a xs ih =>
    obtain ⟨l, r, rfl⟩ := List.append_of_mem (incl (List.mem_cons_self (a := a) (l := xs)))
    obtain ⟨absent, tail⟩ := List.nodup_cons.mp nd
    apply List.Perm.trans _ List.perm_middle.symm
    apply List.Perm.cons
    apply ih tail
    · intro i hi
      have h := incl (List.mem_cons_of_mem a hi)
      have ne : i ≠ a := by rintro rfl; exact absent hi
      simpa [ne] using h
    · simp at size ⊢
      omega

private theorem lookup {a : Array Nat} {j : Nat} (h : j < a.toList.length) :
    slot a j = a.toList[j] := by
  have hj : j < a.size := by simpa using h
  simp [slot, Array.getElem?_eq_getElem hj]

private theorem keys (a : Array Nat) : (List.range a.size).map (slot a) = a.toList := by
  apply List.ext_getElem
  · simp
  · intro i hi hj
    simpa using (lookup hj)

structure Coverage (x : ScheduleIndex) : Prop where
  sizes : x.targetKeys.size = x.sourceKeys.size ∧ x.forward.size = x.sourceKeys.size ∧
    x.inverse.size = x.sourceKeys.size
  forward : ∀ i, i < x.sourceKeys.size → Matches x.sourceKeys x.targetKeys x.forward x.inverse i
  backward : ∀ j, j < x.targetKeys.size → Matches x.targetKeys x.sourceKeys x.inverse x.forward j
  distinct : x.sourceKeys.toList.Nodup
  keyPerm : x.sourceKeys.toList.Perm x.targetKeys.toList
  left : x.source.map (slot x.sourceKeys) = x.sourceKeys.toList
  right : x.target.map (slot x.sourceKeys) = x.targetKeys.toList
  perm : x.source.Perm x.target
  ordered : x.target.Pairwise (fun i j => x.rank i < x.rank j)


theorem coverage {x : ScheduleIndex} (ok : x.check = true) : x.Coverage := by
  simp only [check, Bool.and_eq_true, decide_eq_true_eq] at ok
  obtain ⟨⟨⟨sizes, unique⟩, fw⟩, bw⟩ := ok
  have back := checkWay_sound bw
  have n : x.target.length = x.targetKeys.size := by simp [target, sizes.2.2, sizes.1]
  have atSlot (j : Nat) (hj : j < x.target.length) :
      x.target[j] < x.sourceKeys.size ∧ x.rank x.target[j] = j + 1 ∧
      slot x.sourceKeys x.target[j] = slot x.targetKeys j := by
    have h := back j (n ▸ hj)
    rw [← lookup hj]
    exact ⟨h.1, congrArg (· + 1) h.2.1, h.2.2⟩
  have sorted : x.target.Pairwise (fun i j => x.rank i < x.rank j) := by
    apply List.pairwise_iff_getElem.mpr
    intro i j hi hj lt
    rw [(atSlot i hi).2.1, (atSlot j hj).2.1]
    omega
  have nd : x.target.Nodup := sorted.imp fun {i j} lt eq => by subst j; exact Nat.lt_irrefl _ lt
  have perm : x.source.Perm x.target := by
    apply List.Perm.symm
    apply sameSize nd
    · intro i hi
      obtain ⟨j, hj, rfl⟩ := List.getElem_of_mem hi
      exact List.mem_range.mpr (atSlot j hj).1
    · simp [source, n, sizes.1]
  have aligned : x.target.map (slot x.sourceKeys) = x.targetKeys.toList := by
    apply List.ext_getElem
    · simp [n]
    · intro j hj hj'
      have h : j < x.target.length := by simpa using hj
      rw [List.getElem_map, (atSlot j h).2.2, lookup hj']
  refine ⟨sizes, checkWay_sound fw, back, (fresh_sound unique).1, ?_, keys _, aligned, perm, sorted⟩
  have keyPerm := perm.map (slot x.sourceKeys)
  rw [aligned, source, keys] at keyPerm
  exact keyPerm

theorem checked {x : ScheduleIndex} {effect : Nat → Effect} (ok : x.validate effect = true) :
    x.Coverage ∧ scan effect x.rank {} x.source = true :=
  ⟨coverage (Bool.and_eq_true_iff.mp ok).1, (Bool.and_eq_true_iff.mp ok).2⟩

theorem accepted {x : ScheduleIndex} {effect : Nat → Effect} (ok : x.validate effect = true) :
    Accepted effect x.rank x.source x.target := by
  obtain ⟨cover, scanned⟩ := checked ok
  exact ⟨List.nodup_range, cover.perm, cover.ordered, scanned⟩

/-- When the index matches both key lists, the verdicts coincide for
every effect function. Only the proof mentions the reference decision. -/
theorem agrees {x : ScheduleIndex} (ok : x.check = true) (effect : Nat → Effect) :
    x.validate effect = true ↔ ScheduleFrontier.validate effect x.rank x.source x.target = true := by
  rw [validate_iff]
  exact ⟨accepted, fun h => Bool.and_eq_true_iff.mpr ⟨ok, h.scanned⟩⟩

/-- Ranks are one-based positions in the checked target. The inverse table
identifies the unique source slot supplying a nonzero frontier maximum. -/
structure Blocker where
  priorSlot : Nat
  priorKey : Nat
  currentKey : Nat
  hit : Hit
  deriving Repr, BEq

inductive Failure where
  | other (message : String)
  | conflict (message : String) (blocker : Blocker)
  deriving Repr, BEq

def Failure.erase : Failure → String
  | .other msg | .conflict msg _ => msg

def scanChecked (x : ScheduleIndex) (_ : x.check = true) (fx : Nat → Effect) (msg : String) :
    Except Failure (PLift (scan fx x.rank {} x.source = true)) :=
  match h : scanHit fx x.rank {} x.source with
  | none => .ok ⟨(scanHit_erase ..).symm.trans (by rw [h]; rfl)⟩
  | some hit =>
    let prior := slot x.inverse (hit.priorRank - 1)
    .error (.conflict msg ⟨prior, slot x.sourceKeys prior, slot x.sourceKeys hit.slot, hit⟩)

/-- Erasing the report is the former Boolean branch, including its original
success proof. This statement does not execute an extra scan. -/
theorem scanChecked_erase (x : ScheduleIndex) (keys : x.check = true) (fx : Nat → Effect) (msg : String) :
    (scanChecked x keys fx msg).mapError Failure.erase =
      (if ok : scan fx x.rank {} x.source then .ok ⟨ok⟩ else .error msg) := by
  have erase := scanHit_erase fx x.rank {} x.source
  unfold scanChecked
  split
  · rename_i h
    have ok : scan fx x.rank {} x.source = true := by simpa only [h, Option.isNone_none] using erase.symm
    simp [ok, Except.mapError]
  · rename_i hit h
    have bad : scan fx x.rank {} x.source = false := by simpa only [h, Option.isNone_some] using erase.symm
    simp [bad, Except.mapError, Failure.erase]

/-- Coordinates are in this checked view. Keys identify original occurrences
even when the view was filtered. -/
structure Blocker.Valid (x : ScheduleIndex) (fx : Nat → Effect) (b : Blocker) : Prop where
  earlier : b.priorSlot < b.hit.slot
  inside : b.hit.slot < x.sourceKeys.size
  priorRank : x.rank b.priorSlot = b.hit.priorRank
  currentRank : x.rank b.hit.slot = b.hit.rank
  inverted : b.hit.rank < b.hit.priorRank
  priorKey : slot x.sourceKeys b.priorSlot = b.priorKey
  currentKey : slot x.sourceKeys b.hit.slot = b.currentKey
  distinctKeys : b.priorKey ≠ b.currentKey
  reason : b.hit.hazard.matches (fx b.priorSlot) (fx b.hit.slot)

theorem scanChecked_sound {x : ScheduleIndex} {keys : x.check = true} {fx msg why b}
    (failed : scanChecked x keys fx msg = .error (.conflict why b)) : b.Valid x fx := by
  unfold scanChecked at failed
  split at failed
  · contradiction
  · rename_i hit got
    cases failed
    obtain ⟨inside,ran,le,j,lt,prior,cause⟩ :=
      scanHit_origin fx x.rank x.sourceKeys.size (fun _ => Nat.zero_lt_succ _) got
    have cj := (coverage keys).forward j (Nat.lt_trans lt inside)
    have ci := (coverage keys).forward hit.slot inside
    have decoded : slot x.inverse (hit.priorRank - 1) = j := by
      rw [← prior]; simpa [rank] using cj.2.1
    have ne : slot x.forward j ≠ slot x.forward hit.slot := by
      intro eq
      exact Nat.ne_of_lt lt (cj.2.1.symm.trans ((congrArg (slot x.inverse) eq).trans ci.2.1))
    have ranks : x.rank j ≠ x.rank hit.slot := by simpa [rank] using ne
    have hj : j < x.sourceKeys.toList.length := by simpa using Nat.lt_trans lt inside
    have hi : hit.slot < x.sourceKeys.toList.length := by simpa using inside
    have diff := List.pairwise_iff_getElem.mp (coverage keys).distinct j hit.slot hj hi lt
    change Blocker.Valid x fx ⟨slot x.inverse (hit.priorRank - 1), _, _, hit⟩
    constructor <;> dsimp only
    · rwa [decoded]
    · exact inside
    · rwa [decoded]
    · exact ran.symm
    · omega
    · rw [decoded, lookup hj, lookup hi]; exact diff
    · rwa [decoded]

/-- A string-valued preparation or continuation can only report `.other`.
This inversion lemma follows an existing execution; it adds no checks. -/
theorem Failure.afterOther {a : Except String α} {k : α → Except Failure β}
    (h : (a.mapError Failure.other >>= k) = .error (.conflict msg b)) :
    ∃ v, a = .ok v ∧ k v = .error (.conflict msg b) := by
  cases a with
  | error e => change (Except.error (Failure.other e) : Except Failure β) = .error (.conflict msg b) at h; cases h
  | ok v => exact ⟨v,rfl,h⟩

theorem Failure.atBind {a : Except Failure α} {k : α → Except Failure β}
    (h : (a >>= k) = .error (.conflict msg b)) :
    a = .error (.conflict msg b) ∨ ∃ v, a = .ok v ∧ k v = .error (.conflict msg b) := by
  cases a with
  | error e => cases h; exact .inl rfl
  | ok v => exact .inr ⟨v,rfl,h⟩

end ScheduleIndex
end ScheduleFrontier

end
