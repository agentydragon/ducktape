module

public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.SubstitutionProof
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture

public section

namespace CoreJS.RegExpCapture

/-- A legal lazy run leaves a matching delimiter at its head. Advance
past a potential stopping point only to meet the minimum, or if the
delimiter does not match there. Every consumed unit must satisfy dot. -/
inductive Shortest (delimiter : Units) : Bool → Units → Units → Units → Prop where
  | stop {c tail} (present : delimiter.isPrefixOf (c :: tail) = true) :
      Shortest delimiter false (c :: tail) [] (c :: tail)
  | step {required c tail cs rest}
      (skip : required = true ∨ delimiter.isPrefixOf (c :: tail) = false)
      (allowed : dot c = true) (next : Shortest delimiter false tail cs rest) :
      Shortest delimiter required (c :: tail) (c :: cs) rest

theorem seek_iff {delimiter required input cs rest} :
    seek delimiter required input = some (cs, rest) ↔ Shortest delimiter required input cs rest := by
  constructor
  · intro found
    induction input generalizing required cs with
    | nil => simp [seek] at found
    | cons c tail ih =>
      rw [seek] at found
      split at found
      · next ready =>
        simp only [Bool.and_eq_true, Bool.not_eq_true'] at ready
        obtain ⟨rfl, present⟩ := ready
        cases found
        exact .stop present
      · next wait =>
        split at found
        · next allowed =>
          obtain ⟨⟨units, remaining⟩, h, eq⟩ := Option.map_eq_some_iff.mp found
          cases eq
          apply Shortest.step _ allowed (ih h)
          cases required with
          | true => exact .inl rfl
          | false =>
            right
            cases present : delimiter.isPrefixOf (c :: tail) with
            | false => rfl
            | true => exact (wait (by rw [present]; rfl)).elim
        · contradiction
  · intro shortest
    induction shortest with
    | stop present => simp [seek, present]
    | step skip allowed _ ih =>
      rcases skip with rfl | absent
      · simp [seek, allowed, ih]
      · simp [seek, absent, allowed, ih]

private theorem Shortest.split {delimiter required input cs rest}
    (shortest : Shortest delimiter required input cs rest) : input = cs ++ rest := by
  induction shortest with
  | stop => rfl
  | step _ _ _ ih => simp [ih]

theorem attempt_consumes {b input hit} (found : attempt b input = some hit) :
    hit.matched ≠ [] ∧ input = hit.matched ++ hit.rest ∧ hit.slot = b.slot ∧
    ∀ s, b.suffix = some s → ∃ cs, hit.matched = b.fixed ++ cs ∧
      Shortest s.delimiter s.requireOne (input.drop b.fixed.length) cs hit.rest := by
  unfold attempt at found
  split at found
  · next ok =>
    simp only [Bool.and_eq_true, Bool.not_eq_true'] at ok
    obtain ⟨rest, eq⟩ := List.isPrefixOf_iff_prefix.mp ok.2
    subst input
    have nonempty : b.fixed ≠ [] := by
      intro empty
      simp [empty] at ok
    cases suffix : b.suffix with
    | none =>
      simp [suffix] at found
      subst hit
      simp [nonempty]
    | some s =>
      simp only [suffix, List.drop_left] at found
      obtain ⟨⟨cs, remaining⟩, h, eq⟩ := Option.map_eq_some_iff.mp found
      cases eq
      have shortest := seek_iff.mp h
      refine ⟨by simp [nonempty], ?_, rfl, ?_⟩
      · simp [List.append_assoc, shortest.split]
      · intro other atSuffix
        cases atSuffix
        exact ⟨cs, rfl, by simpa using shortest⟩
  · contradiction

/-- No earlier alternative could match the same original suffix. -/
theorem first_ordered {choices input hit} (found : first choices input = some hit) :
    ∃ earlier b later, choices = earlier ++ b :: later ∧
      (∀ skipped ∈ earlier, attempt skipped input = none) ∧ attempt b input = some hit := by
  induction choices with
  | nil => simp [first] at found
  | cons b bs ih =>
    cases h : attempt b input with
    | some result =>
      simp [first, List.findSome?, h] at found
      subst result
      exact ⟨[], b, bs, rfl, by simp, h⟩
    | none =>
      have next : first bs input = some hit := by
        simpa [first, List.findSome?, h] using found
      obtain ⟨earlier, selected, later, rfl, failed, success⟩ := ih next
      refine ⟨b :: earlier, selected, later, rfl, ?_, success⟩
      intro skipped member
      rcases List.mem_cons.mp member with rfl | inTail
      · exact h
      · exact failed _ inTail

private theorem first_missed {choices input} (miss : first choices input = none) :
    ∀ b ∈ choices, attempt b input = none := by
  induction choices with
  | nil => simp
  | cons b bs ih =>
    cases h : attempt b input with
    | some result => simp [first, List.findSome?, h] at miss
    | none =>
      have next : first bs input = none := by
        simpa [first, List.findSome?, h] using miss
      intro skipped member
      rcases List.mem_cons.mp member with rfl | inTail
      · exact h
      · exact ih next _ inTail

/-- A global replacement copies a unit only if all alternatives failed.
Each hit consumes a nonempty prefix and expands the original template
using just the winning alternative's capture, including an absent slot. -/
inductive Replaced (choices : Choices) (template : Units) : Bool → Units → Units → Prop where
  | nil {initial} : Replaced choices template initial [] []
  | miss {initial c tail out} (failed : ∀ b ∈ choices initial c, attempt b (c :: tail) = none)
      (rest : Replaced choices template false tail out) :
      Replaced choices template initial (c :: tail) (c :: out)
  | hit {initial c tail earlier b later piece out} {selected : Hit}
      (order : choices initial c = earlier ++ b :: later)
      (failed : ∀ skipped ∈ earlier, attempt skipped (c :: tail) = none)
      (found : attempt b (c :: tail) = some selected)
      (progress : selected.matched ≠ []) (split : c :: tail = selected.matched ++ selected.rest)
      (sub : RegExpSubstitution.Expansion true selected.matched b.slot template piece)
      (rest : Replaced choices template false selected.rest out) :
      Replaced choices template initial (c :: tail) (piece ++ out)

private theorem expansion_length {matched slot raw piece}
    (sub : RegExpSubstitution.Expansion true matched slot raw piece)
    (progress : matched ≠ []) (fits : (slot.getD []).length ≤ matched.length) :
    piece.length ≤ matched.length * raw.length := by
  have positive : 0 < matched.length := by cases matched <;> simp_all
  induction sub <;> simp only [List.length_nil, List.length_cons, List.length_append,
    Nat.mul_succ, Nat.mul_zero] <;> omega

private theorem scan_correct {choices template parts n initial input output}
    (parsed : RegExpSubstitution.parse true template = some parts)
    (ok : scan choices parts n initial input = some output) :
    Replaced choices template initial input output ∧
      output.length ≤ input.length * max 1 template.length := by
  induction n generalizing initial input output with
  | zero =>
    cases input <;> simp [scan] at ok
    subst output
    exact ⟨.nil, by simp⟩
  | succ n ih =>
    cases input with
    | nil =>
      simp [scan] at ok
      subst output
      exact ⟨.nil, by simp⟩
    | cons c tail =>
      cases h : first (choices initial c) (c :: tail) with
      | none =>
        cases next : scan choices parts n false tail with
        | none => simp [scan, h, next] at ok
        | some out =>
          simp [scan, h, next] at ok
          subst output
          obtain ⟨rest, size⟩ := ih next
          refine ⟨.miss (first_missed h) rest, ?_⟩
          simp only [List.length_cons, Nat.succ_mul]
          omega
      | some selected =>
        by_cases fits : (selected.slot.getD []).length ≤ selected.matched.length
        · cases next : scan choices parts n false selected.rest with
          | none => simp [scan, h, guard, fits, next] at ok
          | some out =>
            simp [scan, h, guard, fits, next] at ok
            subst output
            obtain ⟨earlier, b, later, order, failed, found⟩ := first_ordered h
            obtain ⟨progress, split, slot, _⟩ := attempt_consumes found
            obtain ⟨rest, size⟩ := ih next
            rw [slot] at fits ⊢
            have sub := RegExpSubstitution.expand_correct parsed selected.matched b.slot
            refine ⟨.hit order failed found progress split sub rest, ?_⟩
            rw [List.length_append, split, List.length_append, Nat.add_mul]
            exact Nat.add_le_add (Nat.le_trans (expansion_length sub progress fits)
              (Nat.mul_le_mul_left _ (Nat.le_max_right _ _))) size
        · simp [scan, h, guard, fits, show (failure : Option Unit) = none from rfl] at ok

/-- Every successful scan, including the start-or-class prefix path, fits
the same total output budget as 1024 units with a 256-unit template. -/
theorem replaceWith_correct {choices bound} {text replacement result : JSString}
    (replaced : replaceWith choices bound text replacement = some result) :
    Replaced choices replacement.units true text.units result.units ∧
      result.units.length ≤ 1024 * 256 := by
  cases budget : withinBudget text.units.length replacement.units.length bound with
  | false => simp [replaceWith, guard, budget, show (failure : Option Unit) = none from rfl] at replaced
  | true =>
    cases parsed : RegExpSubstitution.parse true replacement.units with
    | none => simp [replaceWith, guard, budget, parsed] at replaced
    | some parts =>
      cases scanned : scan choices parts text.units.length true text.units with
      | none => simp [replaceWith, guard, budget, parsed, scanned] at replaced
      | some output =>
        simp [replaceWith, guard, budget, parsed, scanned] at replaced
        subst result
        rw [JSString.units_ofUnits]
        obtain ⟨deriv, size⟩ := scan_correct parsed scanned
        simp only [withinBudget, Bool.and_eq_true, decide_eq_true_eq] at budget
        exact ⟨deriv, Nat.le_trans size budget.1.2⟩

/-- Recover ordered non-overlapping matches from the actual evaluator result. -/
theorem replace_correct {obj proto : Obj} {rx : RegExpData} {choices}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx) (global : rx.flags = "g") (multi : literalMatchUnits rx.pattern = none)
    (matcher : compile rx.pattern = some choices)
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    write = true ∧
    Replaced (fun _ _ => choices) replacement.units true text.units result.units := by
  obtain ⟨written, _, replaced⟩ := RegExpSubstitution.guarded_global slots global ok
  rw [RegExpData.replaceString_capture global multi matcher] at replaced
  exact ⟨written, (replaceWith_correct replaced).1⟩

/-- Only the first search position admits the start alternative. Both
a skipped unit and a successful match disable it for the entire suffix. -/
theorem prefix_correct {obj proto : Obj} {rx : RegExpData} {excluded fixed}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx) (global : rx.flags = "g") (multi : literalMatchUnits rx.pattern = none)
    (ordinary : compile rx.pattern = none) (matcher : prefix? rx.pattern = some (excluded, fixed))
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    write = true ∧
    Replaced (prefixChoices excluded fixed) replacement.units true text.units result.units := by
  obtain ⟨written, _, replaced⟩ := RegExpSubstitution.guarded_global slots global ok
  rw [RegExpData.replaceString_prefix global multi ordinary matcher] at replaced
  exact ⟨written, (replaceWith_correct replaced).1⟩

/-- Any refusal, including a malformed template on a miss, leaves
dispatch with the world before the intrinsic can write lastIndex. -/
theorem declined_ineligible {W : World} {s : State W} {a : Addr} {obj : Obj}
    {rx : RegExpData} {choices} {text replacement : JSString}
    (atObj : s.objAt a = some obj) (slots : obj.regexp = some rx) (global : rx.flags = "g")
    (multi : literalMatchUnits rx.pattern = none) (matcher : compile rx.pattern = some choices)
    (declined : replace choices text replacement = none) (args : List Val) :
    regexpWordReplaceEligible s "String.prototype.replace" (.str text)
      (.obj a :: .str replacement :: args) = false := by
  rw [← RegExpData.replaceString_capture global multi matcher] at declined
  exact RegExpSubstitution.declined_ineligible atObj slots declined args

/-- Budget exhaustion is a refusal even when an earlier alternative
would succeed without any lazy search. -/
theorem over_budget {choices} {text replacement : JSString}
    (over : 1048576 < searchBound choices text.units.length) :
    replace choices text replacement = none := by
  simp [replace, replaceWith, guard, withinBudget, Nat.not_le.mpr over]

end CoreJS.RegExpCapture

end
