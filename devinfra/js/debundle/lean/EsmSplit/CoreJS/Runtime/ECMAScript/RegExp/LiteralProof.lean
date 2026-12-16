module

public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.SubstitutionProof
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Literal

public section

namespace CoreJS.RegExpLiteral

/-- At every position either the whole needle matches or the next unit
must be copied. Only global replacement recurs after a hit. -/
inductive Replaced (global : Bool) (needle piece : List UInt16) :
    List UInt16 → List UInt16 → Prop where
  | nil : Replaced global needle piece [] []
  | miss {c tail out} (absent : ¬ needle <+: c :: tail)
      (rest : Replaced global needle piece tail out) :
      Replaced global needle piece (c :: tail) (c :: out)
  | first {rest} (once : global = false) :
      Replaced global needle piece (needle ++ rest) (piece ++ rest)
  | hit {tail out} (again : global = true) (rest : Replaced global needle piece tail out) :
      Replaced global needle piece (needle ++ tail) (piece ++ out)

theorem pieceLength_correct (needle : List UInt16) (parts : List RegExpSubstitution.Part) :
    (RegExpSubstitution.expand parts needle none).length = pieceLength needle.length parts := by
  induction parts with
  | nil => rfl
  | cons part parts ih =>
    unfold RegExpSubstitution.expand at *
    rw [List.flatMap_cons, List.length_append, ih]
    cases part <;> simp [pieceLength]

theorem scan_correct {global needle piece n remaining input output}
    (ok : scan global needle piece n remaining input = some output) :
    Replaced global needle piece input output ∧ output.length ≤ remaining := by
  induction n generalizing remaining input output with
  | zero =>
    cases input <;> simp [scan] at ok
    subst output
    exact ⟨.nil, Nat.zero_le _⟩
  | succ n ih =>
    cases input with
    | nil =>
      simp [scan] at ok
      subst output
      exact ⟨.nil, Nat.zero_le _⟩
    | cons c tail =>
      rw [scan] at ok
      split at ok
      · next found =>
        obtain ⟨rest, eq⟩ := List.isPrefixOf_iff_prefix.mp found
        rw [← eq, List.drop_left] at ok
        rw [← eq]
        cases global with
        | false =>
          simp only [Bool.false_eq_true, ↓reduceIte] at ok
          split at ok
          · next fits =>
            cases ok
            exact ⟨.first rfl, by simpa only [List.length_append] using fits⟩
          · contradiction
        | true =>
          simp only [↓reduceIte] at ok
          split at ok
          · next fits =>
            obtain ⟨_, next, rfl⟩ := Option.map_eq_some_iff.mp ok
            obtain ⟨restOk, bound⟩ := ih next
            exact ⟨.hit rfl restOk, by rw [List.length_append]; omega⟩
          · contradiction
      · next absent =>
        split at ok
        · obtain ⟨_, next, rfl⟩ := Option.map_eq_some_iff.mp ok
          obtain ⟨restOk, bound⟩ := ih next
          exact ⟨.miss (fun h => absent (List.isPrefixOf_iff_prefix.mpr h)) restOk,
            by rw [List.length_cons]; omega⟩
        · contradiction

/-- Recover the fully consumed pattern, substitution and original-input
derivation from success of the guarded evaluator on the fallback path. -/
theorem replace_correct {obj proto : Obj} {rx : RegExpData}
    {text replacement result : JSString} {write : Bool}
    (slots : obj.regexp = some rx)
    (prior : rx.flags = "g" → literalMatchUnits rx.pattern = none ∧
      RegExpCapture.compile rx.pattern = none ∧ RegExpCapture.prefix? rx.pattern = none)
    (words : rx.replaceWords text replacement = none)
    (ok : guardedWordReplacement obj proto text replacement = some (write, result)) :
    (rx.flags = "" ∨ rx.flags = "g") ∧ write = (rx.flags == "g") ∧
    ∃ needle piece, RegExpCapture.literal rx.pattern.toList = some (needle, []) ∧ needle ≠ [] ∧
      RegExpSubstitution.Expansion false needle none replacement.units piece ∧
      Replaced write needle piece text.units result.units ∧
      piece.length ≤ outputLimit ∧ result.units.length ≤ outputLimit := by
  obtain ⟨written, _, replaced⟩ := RegExpSubstitution.guarded_result slots ok
  rw [RegExpData.replaceString_literal prior words] at replaced
  have passed {p : Prop} [Decidable p] {u : Unit} (h : (guard p : Option Unit) = some u) : p := by
    by_cases no : p
    · exact no
    simp [guard, no, show (failure : Option Unit) = none from rfl] at h
  unfold replace at replaced
  obtain ⟨_, allowed, replaced⟩ := Option.bind_eq_some_iff.mp replaced
  obtain ⟨_, _, replaced⟩ := Option.bind_eq_some_iff.mp replaced
  obtain ⟨⟨needle, tail⟩, read, replaced⟩ := Option.bind_eq_some_iff.mp replaced
  cases tail with
  | cons => contradiction
  | nil =>
    obtain ⟨_, work, replaced⟩ := Option.bind_eq_some_iff.mp replaced
    obtain ⟨parts, parsed, replaced⟩ := Option.bind_eq_some_iff.mp replaced
    obtain ⟨_, fits, replaced⟩ := Option.bind_eq_some_iff.mp replaced
    obtain ⟨out, scanned, resultEq⟩ := Option.bind_eq_some_iff.mp replaced
    have eq : write = (rx.flags == "g") := by
      rcases passed allowed with h | h <;> simpa [h] using written
    cases resultEq
    rw [eq, JSString.units_ofUnits]
    obtain ⟨derivation, bound⟩ := scan_correct scanned
    exact ⟨passed allowed, rfl, needle, _, read, (passed work).1,
      RegExpSubstitution.expand_correct parsed needle none, derivation,
      by rw [pieceLength_correct]; exact passed fits, bound⟩

theorem declined_ineligible {W : World} {s : State W} {a : Addr} {obj : Obj}
    {rx : RegExpData} {text replacement : JSString}
    (atObj : s.objAt a = some obj) (slots : obj.regexp = some rx)
    (prior : rx.flags = "g" → literalMatchUnits rx.pattern = none ∧
      RegExpCapture.compile rx.pattern = none ∧ RegExpCapture.prefix? rx.pattern = none)
    (words : rx.replaceWords text replacement = none)
    (declined : replace rx.pattern rx.flags text replacement = none) (args : List Val) :
    regexpWordReplaceEligible s "String.prototype.replace" (.str text)
      (.obj a :: .str replacement :: args) = false := by
  rw [← RegExpData.replaceString_literal prior words] at declined
  exact RegExpSubstitution.declined_ineligible atObj slots declined args

end CoreJS.RegExpLiteral
