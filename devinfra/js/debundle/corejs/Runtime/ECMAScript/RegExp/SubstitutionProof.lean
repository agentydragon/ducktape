module

public import CoreJS.Runtime.ECMAScript.RegExp.Operations
public import CoreJS.Runtime.ECMAScript.RegExp.Pattern

public section

namespace CoreJS.RegExpSubstitution

/-- Successful guarded replacement yields both the check and its continuation. -/
theorem guard_success {α : Type} {p : Prop} [Decidable p] {next : Unit → Option α} {x : α}
    (ok : (guard p >>= next) = some x) : p ∧ next () = some x := by
  by_cases h : p <;> simp_all [guard, show (failure : Option Unit) = none from rfl]

/-- [GetSubstitution](https://tc39.es/ecma262/#sec-getsubstitution) for
the supported templates. Each rule consumes original template text, never output. -/
inductive Expansion (hasCapture : Bool) (matched : List UInt16) (slot : Option (List UInt16)) :
    List UInt16 → List UInt16 → Prop where
  | nil : Expansion hasCapture matched slot [] []
  | terminal : Expansion hasCapture matched slot [36] [36]
  | literalPair {t raw out} (plain : literalFollower t = true)
      (rest : Expansion hasCapture matched slot raw out) :
      Expansion hasCapture matched slot (36 :: t :: raw) (36 :: t :: out)
  | text {c raw out} (plain : c ≠ 36) (rest : Expansion hasCapture matched slot raw out) :
      Expansion hasCapture matched slot (c :: raw) (c :: out)
  | dollar {raw out} (rest : Expansion hasCapture matched slot raw out) :
      Expansion hasCapture matched slot (36 :: 36 :: raw) (36 :: out)
  | whole {raw out} (rest : Expansion hasCapture matched slot raw out) :
      Expansion hasCapture matched slot (36 :: 38 :: raw) (matched ++ out)
  | first {raw out} (declared : hasCapture = true)
      (single : raw.head?.any (fun d => 48 ≤ d && d ≤ 57) = false)
      (rest : Expansion hasCapture matched slot raw out) :
      Expansion hasCapture matched slot (36 :: 49 :: raw) (slot.getD [] ++ out)

theorem expand_correct {hasCapture raw parts} (parsed : parse hasCapture raw = some parts)
    (matched : List UInt16) (slot : Option (List UInt16)) :
    Expansion hasCapture matched slot raw (expand parts matched slot) := by
  cases raw with
  | nil =>
    simp [parse] at parsed
    subst parts
    exact .nil
  | cons c rest =>
    by_cases dollar : c = 36
    · subst c
      cases rest with
      | nil =>
        simp [parse] at parsed
        subst parts
        exact .terminal
      | cons t tail =>
        by_cases escaped : t = 36
        · subst t
          simp only [parse, BEq.rfl, ↓reduceIte] at parsed
          obtain ⟨_, h, rfl⟩ := Option.map_eq_some_iff.mp parsed
          exact .dollar (expand_correct h matched slot)
        · by_cases whole : t = 38
          · subst t
            simp [parse, Option.map_eq_some_iff] at parsed
            obtain ⟨_, h, rfl⟩ := parsed
            exact .whole (expand_correct h matched slot)
          · by_cases first : (t == 49 && hasCapture && !tail.head?.any (fun d => 48 ≤ d && d ≤ 57)) = true
            · simp only [Bool.and_eq_true, beq_iff_eq, Bool.not_eq_true'] at first
              obtain ⟨⟨rfl, rfl⟩, single⟩ := first
              simp [parse, single, Option.map_eq_some_iff] at parsed
              obtain ⟨_, h, rfl⟩ := parsed
              exact .first rfl single (expand_correct h matched slot)
            · simp only [parse, BEq.rfl, beq_eq_false_iff_ne.mpr escaped, beq_eq_false_iff_ne.mpr whole,
                Bool.false_eq_true, first, ↓reduceIte] at parsed
              split at parsed
              · rename_i plain
                obtain ⟨_, h, rfl⟩ := Option.map_eq_some_iff.mp parsed
                exact .literalPair plain (expand_correct h matched slot)
              · contradiction
    · unfold parse at parsed
      simp [dollar, Option.map_eq_some_iff] at parsed
      obtain ⟨_, h, rfl⟩ := parsed
      exact .text dollar (expand_correct h matched slot)
termination_by structural raw

/-- A global scan consumes one original input unit per step. Hits use the
same unmodified template, misses copy their unit in place. -/
inductive Replaced (units template : List UInt16) : List UInt16 → List UInt16 → Prop where
  | nil : Replaced units template [] []
  | miss {c text out} (skip : c ∉ units) (rest : Replaced units template text out) :
      Replaced units template (c :: text) (c :: out)
  | hit {c text piece out} (found : c ∈ units) (sub : Expansion false [c] none template piece)
      (rest : Replaced units template text out) :
      Replaced units template (c :: text) (piece ++ out)

private theorem unit_length (parts : List Part) (c : UInt16) :
    (expand parts [c] none).length ≤ parts.length := by
  induction parts with
  | nil => simp [expand]
  | cons p ps ih =>
    unfold expand at *
    cases p <;> simp [List.flatMap_cons] at ih ⊢ <;> omega

/-- Erasing the budget from a successful scan recovers the original
pointwise replacement. The budget also bounds the actual output. -/
theorem scan_correct {units parts remaining input output}
    (ok : scan units parts remaining input = some output) :
    output = input.flatMap (fun c => if units.contains c then expand parts [c] none else [c]) ∧
      output.length ≤ remaining := by
  induction input generalizing remaining output with
  | nil =>
    simp [scan] at ok
    subst output
    simp
  | cons c tail ih =>
    by_cases hit : c ∈ units
    · by_cases fits : parts.length ≤ remaining
      · simp [scan, hit, fits, Option.map_eq_some_iff] at ok
        obtain ⟨rest, next, rfl⟩ := ok
        obtain ⟨same, size⟩ := ih next
        refine ⟨by simp [List.flatMap_cons, hit, same], ?_⟩
        rw [List.length_append]
        have width := unit_length parts c
        omega
      · simp [scan, hit, fits] at ok
    · by_cases fits : 0 < remaining
      · simp [scan, hit, fits, Option.map_eq_some_iff] at ok
        obtain ⟨rest, next, rfl⟩ := ok
        obtain ⟨same, size⟩ := ih next
        refine ⟨by simp [List.flatMap_cons, hit, same], ?_⟩
        rw [List.length_cons]
        omega
      · simp [scan, hit, fits] at ok

/-- From the actual RegExp replacement result, recover an ordered derivation
over the original UTF-16 units, including adjacent hits and lone surrogates. -/
theorem replace_correct {rx : RegExpData} {text replacement result : JSString} {units : List UInt16}
    (global : rx.flags = "g") (matcher : literalMatchUnits rx.pattern = some units)
    (ok : rx.replaceString text replacement = some result) :
    Replaced units replacement.units text.units result.units := by
  rw [RegExpData.replaceString_units global matcher] at ok
  unfold replace at ok
  obtain ⟨_, ok⟩ := guard_success ok
  obtain ⟨parts, parsed, next⟩ := Option.bind_eq_some_iff.mp ok
  obtain ⟨output, scanned, eq⟩ := Option.bind_eq_some_iff.mp next
  cases eq
  rw [JSString.units_ofUnits, (scan_correct scanned).1]
  induction text.units with
  | nil => exact .nil
  | cons c rest ih =>
    by_cases member : c ∈ units
    · simp [List.flatMap_cons, member] at ih ⊢
      exact .hit member (expand_correct parsed [c] none) ih
    · simp [List.flatMap_cons, member] at ih ⊢
      exact .miss member ih

/-- Guarded replacement preserves the ordinary writable positive-zero
precondition and requests a write exactly for global matching. -/
theorem guarded_result {obj proto : Obj} {rx : RegExpData}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx)
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    write = rx.flags.contains 'g' ∧
    (∃ index : Float, obj.props = [(.str "lastIndex", .data (.num index) true false false)] ∧
      index.toBits = 0) ∧
    rx.replaceString text replacement = some result := by
  simp only [guardedWordReplacement, slots] at ok
  split at ok
  · next index props =>
    by_cases intact : (index.toBits == 0 && obj.proto == some regexpProto &&
        proto.props == regexpPrototype.props) = true
    · have zero : index.toBits = 0 := by
        simp only [Bool.and_eq_true, beq_iff_eq] at intact
        exact intact.1.1
      cases replaced : rx.replaceString text replacement with
      | none => simp [guard, intact, replaced] at ok
      | some output =>
        simp [guard, intact, replaced] at ok
        obtain ⟨rfl, rfl⟩ := ok
        exact ⟨by simp, ⟨index, props, zero⟩, rfl⟩
    · simp [guard, intact] at ok
      cases ok
  · contradiction

/-- A successful guarded global replacement requires the ordinary writable
lastIndex slot at positive zero and selects the evaluator's checked write.
The final zero then has the same representation as the initial value. -/
theorem guarded_global {obj proto : Obj} {rx : RegExpData}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx) (global : rx.flags = "g")
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    write = true ∧
    (∃ index : Float, obj.props = [(.str "lastIndex", .data (.num index) true false false)] ∧
      index.toBits = 0) ∧
    rx.replaceString text replacement = some result := by
  simpa [global] using guarded_result slots ok

theorem guarded_correct {obj proto : Obj} {rx : RegExpData} {units : List UInt16}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx) (global : rx.flags = "g")
    (matcher : literalMatchUnits rx.pattern = some units)
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    write = true ∧
    (∃ index : Float, obj.props = [(.str "lastIndex", .data (.num index) true false false)] ∧
      index.toBits = 0) ∧
    Replaced units replacement.units text.units result.units := by
  obtain ⟨write, props, replaced⟩ := guarded_global slots global ok
  exact ⟨write, props, replace_correct global matcher replaced⟩

theorem declined_ineligible {W : World} {s : State W} {a : Addr} {obj : Obj}
    {rx : RegExpData} {text replacement : JSString}
    (atObj : s.objAt a = some obj) (slots : obj.regexp = some rx)
    (no : rx.replaceString text replacement = none) (args : List Val) :
    regexpWordReplaceEligible s (.intrinsic ⟨"%String.prototype.replace%"⟩) (.str text)
      (.obj a :: .str replacement :: args) = false := by
  have refused (proto : Obj) : guardedWordReplacement obj proto text replacement = none := by
    simp only [guardedWordReplacement, slots]
    split
    · simp [guard, no]
    · rfl
  cases root : s.objAt regexpProto <;> simp [regexpWordReplaceEligible, regexpWordReplacement?, atObj, root, refused]

/-- Even if the input has no hits, an unsupported template cannot select
the internal replacement path. Dispatch remains with the existing world
before any write to lastIndex. -/
theorem unsupported_ineligible {W : World} {s : State W} {a : Addr} {obj : Obj}
    {rx : RegExpData} {units : List UInt16} {replacement : JSString}
    (atObj : s.objAt a = some obj) (slots : obj.regexp = some rx) (global : rx.flags = "g")
    (matcher : literalMatchUnits rx.pattern = some units) (declined : parse false replacement.units = none)
    (text : JSString) (args : List Val) :
    regexpWordReplaceEligible s (.intrinsic ⟨"%String.prototype.replace%"⟩) (.str text)
      (.obj a :: .str replacement :: args) = false := by
  have no : rx.replaceString text replacement = none := by
    rw [RegExpData.replaceString_units global matcher]
    unfold replace
    simp [guard, declined, show (failure : Option Unit) = none from rfl]
  exact declined_ineligible atObj slots no args

end CoreJS.RegExpSubstitution

end
