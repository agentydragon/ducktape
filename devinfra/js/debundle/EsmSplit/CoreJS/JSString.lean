module

public import Lean.Data.Json

@[expose] public section

/-!
# CoreJS: JavaScript string values

A JavaScript string is a sequence of UTF-16 code units (`JSString.units`). It
may contain an isolated surrogate, which a Lean `String` (Unicode scalar values)
cannot hold.

**Representation.** Well-formed code units are stored as their decoded `String`
(`text`), and only ill-formed ones as raw units (`illFormed`). Each sequence of
code units has exactly one representation (`ofUnits_units`, `units_ofUnits`), so
equality of `JSString`s is equality of code units. A well-formed literal stays a
`String` literal, which proofs that evaluate programs by `rfl` rely on.
-/

namespace CoreJS

namespace JSString

/-- The UTF-16 encoding of one scalar value. -/
def encodeChar (c : Char) : List UInt16 :=
  if c.toNat ≤ 0xffff then [UInt16.ofNat c.toNat]
  else
    [UInt16.ofNat (0xd800 + (c.toNat - 0x10000) / 0x400),
      UInt16.ofNat (0xdc00 + (c.toNat - 0x10000) % 0x400)]

def encode (s : String) : List UInt16 :=
  s.toList.flatMap encodeChar

/-- Combine a leading and trailing UTF-16 surrogate into a scalar value.
The caller checks that both code units are in the respective surrogate ranges. -/
abbrev surrogatePair (hi lo : Nat) : Nat :=
  0x10000 + (hi - 0xd800) * 0x400 + (lo - 0xdc00)

/-- The scalar values of well-formed code units; `none` when a surrogate is unpaired. -/
def decode : List UInt16 → Option (List Char)
  | [] => some []
  | unit :: rest =>
    if unit.toNat < 0xd800 ∨ 0xdfff < unit.toNat then
      (Char.ofNat unit.toNat :: ·) <$> decode rest
    else if unit.toNat ≤ 0xdbff then
      match rest with
      | low :: rest =>
        if 0xdc00 ≤ low.toNat ∧ low.toNat ≤ 0xdfff then
          (Char.ofNat (surrogatePair unit.toNat low.toNat) :: ·) <$> decode rest
        else none
      | [] => none
    else none

private theorem toNat_charOfNat {n : Nat} (h : n.isValidChar) : (Char.ofNat n).toNat = n := by
  simp only [Char.ofNat, dite_eq_left h, Char.ofNatAux, Char.toNat, UInt32.toNat, BitVec.toNat_ofNatLT]

private theorem decode_encodeChar (c : Char) (rest : List UInt16) :
    decode (encodeChar c ++ rest) = (c :: ·) <$> decode rest := by
  have valid : c.toNat < 0xd800 ∨ (0xdfff < c.toNat ∧ c.toNat < 0x110000) := c.valid
  unfold encodeChar
  split
  · have unit : (UInt16.ofNat c.toNat).toNat = c.toNat := UInt16.toNat_ofNat_of_lt' (by
      simp only [UInt16.size]; omega)
    rw [List.singleton_append, decode.eq_def]
    simp only [unit, show c.toNat < 0xd800 ∨ 0xdfff < c.toNat by omega, ↓reduceIte,
      Char.ofNat_toNat]
  · have high : (UInt16.ofNat (0xd800 + (c.toNat - 0x10000) / 0x400)).toNat =
        0xd800 + (c.toNat - 0x10000) / 0x400 :=
      UInt16.toNat_ofNat_of_lt' (by simp only [UInt16.size]; omega)
    have low : (UInt16.ofNat (0xdc00 + (c.toNat - 0x10000) % 0x400)).toNat =
        0xdc00 + (c.toNat - 0x10000) % 0x400 :=
      UInt16.toNat_ofNat_of_lt' (by simp only [UInt16.size]; omega)
    have code : 0x10000 + (0xd800 + (c.toNat - 0x10000) / 0x400 - 0xd800) * 0x400 +
        (0xdc00 + (c.toNat - 0x10000) % 0x400 - 0xdc00) = c.toNat := by omega
    rw [List.cons_append, List.cons_append, List.nil_append, decode, high]
    simp only [show ¬(0xd800 + (c.toNat - 0x10000) / 0x400 < 0xd800 ∨
        0xdfff < 0xd800 + (c.toNat - 0x10000) / 0x400) by omega,
      show 0xd800 + (c.toNat - 0x10000) / 0x400 ≤ 0xdbff by omega, ↓reduceIte, low,
      show 0xdc00 ≤ 0xdc00 + (c.toNat - 0x10000) % 0x400 ∧
        0xdc00 + (c.toNat - 0x10000) % 0x400 ≤ 0xdfff by omega, code, Char.ofNat_toNat,
      and_self]

theorem decode_encode (s : String) : decode (encode s) = some s.toList := by
  unfold encode
  induction s.toList with
  | nil => rfl
  | cons c chars ih => rw [List.flatMap_cons, decode_encodeChar, ih]; rfl

private theorem decode_single {unit : UInt16} (rest : List UInt16)
    (single : unit.toNat < 0xd800 ∨ 0xdfff < unit.toNat) :
    decode (unit :: rest) = (Char.ofNat unit.toNat :: ·) <$> decode rest := by
  rw [decode.eq_def]
  exact ite_eq_left single

private theorem decode_surrogate {unit : UInt16} (rest : List UInt16)
    (surrogate : ¬(unit.toNat < 0xd800 ∨ 0xdfff < unit.toNat)) :
    decode (unit :: rest) =
      if unit.toNat ≤ 0xdbff then
        match rest with
        | low :: rest =>
          if 0xdc00 ≤ low.toNat ∧ low.toNat ≤ 0xdfff then
            (Char.ofNat (0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00)) :: ·) <$>
              decode rest
          else none
        | [] => none
      else none := by
  rw [decode.eq_def]
  exact ite_eq_right surrogate

/-- Decoding loses nothing: the scalar values encode back to the same code units. -/
theorem encode_of_decode : ∀ (units : List UInt16) (chars : List Char),
    decode units = some chars → chars.flatMap encodeChar = units
  | [], chars, h => by
    simp only [decode, Option.some.injEq] at h
    subst h
    rfl
  | unit :: rest, chars, h => by
    have size : unit.toNat < 65536 := unit.toNat_lt
    by_cases single : unit.toNat < 0xd800 ∨ 0xdfff < unit.toNat
    · rw [decode_single rest single] at h
      simp only [Option.map_eq_map, Option.map_eq_some_iff] at h
      obtain ⟨tail, decoded, rfl⟩ := h
      have charNat := toNat_charOfNat (n := unit.toNat) (by
        simp only [Nat.isValidChar]; omega)
      rw [List.flatMap_cons, encode_of_decode rest tail decoded, encodeChar, charNat]
      simp only [show unit.toNat ≤ 0xffff by omega, ↓reduceIte, UInt16.ofNat_toNat,
        List.singleton_append]
    · rw [decode_surrogate rest single] at h
      by_cases high : unit.toNat ≤ 0xdbff
      · rw [ite_eq_left high] at h
        cases rest with
        | nil => cases h
        | cons low rest =>
          change (if 0xdc00 ≤ low.toNat ∧ low.toNat ≤ 0xdfff then
            (Char.ofNat (0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00)) :: ·) <$>
              decode rest
            else none) = some chars at h
          by_cases lowRange : 0xdc00 ≤ low.toNat ∧ low.toNat ≤ 0xdfff
          · rw [ite_eq_left lowRange] at h
            simp only [Option.map_eq_map, Option.map_eq_some_iff] at h
            obtain ⟨tail, decoded, rfl⟩ := h
            have charNat := toNat_charOfNat
              (n := 0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00)) (by
                simp only [Nat.isValidChar]; omega)
            rw [List.flatMap_cons, encode_of_decode rest tail decoded, encodeChar, charNat]
            have first : UInt16.ofNat (0xd800 + (0x10000 + (unit.toNat - 0xd800) * 0x400 +
                (low.toNat - 0xdc00) - 0x10000) / 0x400) = unit := by
              rw [show 0xd800 + (0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00) -
                0x10000) / 0x400 = unit.toNat by omega, UInt16.ofNat_toNat]
            have second : UInt16.ofNat (0xdc00 + (0x10000 + (unit.toNat - 0xd800) * 0x400 +
                (low.toNat - 0xdc00) - 0x10000) % 0x400) = low := by
              rw [show 0xdc00 + (0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00) -
                0x10000) % 0x400 = low.toNat by omega, UInt16.ofNat_toNat]
            simp only [show ¬(0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00) ≤
                0xffff) by omega, ↓reduceIte, first, second, List.cons_append, List.nil_append]
          · rw [ite_eq_right lowRange] at h
            cases h
      · rw [ite_eq_right high] at h
        cases h

end JSString

-- TODO: Use a single code-unit representation (`units : List UInt16`). It is split today because
-- the literal coercion `ofString "…"` decodes the literal's UTF-8 bytes during elaboration
-- (`corejs_fuel` ran past 1,000 s, `NativeRecord` hit heartbeat timeouts), and an irreducible
-- `ofString` breaks the `rfl` proofs through property keys. Unifying needs cheap reduction of
-- literal code units, e.g. a kernel-friendly literal encoding or an elaborator that emits units.
/-- A JavaScript string value. See the module documentation for the representation. -/
inductive JSString where
  /-- Well-formed code units, as the text they encode. -/
  | text (s : String)
  /-- Code units with an isolated surrogate. -/
  | illFormed (units : List UInt16) (h : JSString.decode units = none)

namespace JSString

instance : Coe String JSString :=
  ⟨text⟩

instance : Inhabited JSString :=
  ⟨text ""⟩

def units : JSString → List UInt16
  | text s => encode s
  | illFormed units _ => units

/-- The canonical representation of code units. -/
def ofUnits (units : List UInt16) : JSString :=
  match h : decode units with
  | some chars => text (String.ofList chars)
  | none => illFormed units h

/-- ECMAScript's string-separator split uses code units, including when an
empty separator divides a surrogate pair. Empty pieces at either end are kept
when a nonempty separator matches there. -/
def split (source separator : JSString) : List JSString :=
  match separator.units with
  | [] => source.units.map fun unit => ofUnits [unit]
  | needle@(_ :: _) =>
    let width := needle.length
    let rec go : Nat → List UInt16 → List UInt16 → List (List UInt16)
      | _, [], part => [part.reverse]
      | 0, _, part => [part.reverse]
      | fuel + 1, units@(unit :: rest), part =>
        if needle.isPrefixOf units then
          part.reverse :: go fuel (units.drop width) []
        else
          go fuel rest (unit :: part)
    let units := source.units
    (go units.length units []).map ofUnits

theorem units_ofUnits (units : List UInt16) : (ofUnits units).units = units := by
  unfold ofUnits
  split
  · rename_i chars h
    simp only [JSString.units, encode, String.toList_ofList]
    exact encode_of_decode units chars h
  · rfl

theorem ofUnits_units (s : JSString) : ofUnits s.units = s := by
  cases s with
  | text s =>
    unfold ofUnits
    split
    · rename_i chars h
      simp only [JSString.units, decode_encode, Option.some.injEq] at h
      rw [← h, String.ofList_toList]
    · rename_i h
      simp only [JSString.units, decode_encode, reduceCtorEq] at h
  | illFormed units h =>
    unfold ofUnits
    split
    · rename_i chars h'
      simp only [JSString.units, h, reduceCtorEq] at h'
    · rfl

instance : DecidableEq JSString := fun a b =>
  match a, b with
  | text a, text b =>
    if h : a = b then isTrue (h ▸ rfl) else isFalse fun e => by cases e; exact h rfl
  | illFormed a _, illFormed b _ =>
    if h : a = b then isTrue (by subst h; rfl) else isFalse fun e => by cases e; exact h rfl
  | text _, illFormed .. | illFormed .., text _ => isFalse fun e => by cases e

instance : Hashable JSString :=
  ⟨fun
    | text s => hash s
    | illFormed units _ => hash units⟩

/-- The Unicode text of a well-formed string. -/
def toString? : JSString → Option String
  | text s => some s
  | illFormed .. => none

instance : Append JSString :=
  ⟨fun
    | text a, text b => text (a ++ b)
    | a, b => ofUnits (a.units ++ b.units)⟩

def length (s : JSString) : Nat :=
  s.units.length

def isEmpty : JSString → Bool
  | text s => s.isEmpty
  | illFormed .. => false

/-- The code unit at `index`, as a one-unit string. -/
def unitAt? (s : JSString) (index : Nat) : Option JSString :=
  (fun unit => ofUnits [unit]) <$> s.units[index]?

/-- Code-unit order, as JavaScript's relational operators compare strings. -/
instance : Ord JSString :=
  ⟨fun a b => compare a.units b.units⟩

/-- Scalar values and isolated surrogates, in order. -/
def pieces : List UInt16 → List (Char ⊕ UInt16)
  | [] => []
  | unit :: rest =>
    if unit.toNat < 0xd800 ∨ 0xdfff < unit.toNat then .inl (Char.ofNat unit.toNat) :: pieces rest
    else if unit.toNat ≤ 0xdbff ∧ rest.head?.any (fun low => 0xdc00 ≤ low.toNat ∧ low.toNat ≤ 0xdfff) then
      match rest with
      | low :: tail =>
        .inl (Char.ofNat (0x10000 + (unit.toNat - 0xd800) * 0x400 + (low.toNat - 0xdc00))) ::
          pieces tail
      | [] => [.inr unit]
    else .inr unit :: pieces rest

/-- Text as Node writes it to a UTF-8 stream: an isolated surrogate becomes U+FFFD. -/
instance : ToString JSString :=
  ⟨fun
    | text s => s
    | illFormed units _ =>
      String.ofList <| (pieces units).map fun
        | .inl c => c
        | .inr _ => '\uFFFD'⟩

/-- A JSON string literal, as `JSON.stringify` writes it: an isolated surrogate is a
lowercase `\uXXXX` escape. -/
def quote : JSString → String
  | text s => (Lean.Json.str s).compress
  | illFormed units _ =>
    let escape (unit : UInt16) : String :=
      "\\u" ++ String.ofList ((Nat.toDigits 16 unit.toNat).leftpad 4 '0')
    let body := (pieces units).foldl (init := "") fun out piece =>
      match piece with
      | .inl c =>
        out ++ String.ofList ((Lean.Json.str (String.singleton c)).compress.toList.drop 1).dropLast
      | .inr unit => out ++ escape unit
    "\"" ++ body ++ "\""

instance : Repr JSString :=
  ⟨fun
    | text s, prec => Repr.addAppParen ("JSString.text " ++ reprArg s) prec
    | illFormed units _, prec => Repr.addAppParen ("JSString.ofUnits " ++ reprArg units) prec⟩

/-- Well-formed text as a JSON string, otherwise its code units. -/
instance : Lean.ToJson JSString :=
  ⟨fun
    | text s => .str s
    | illFormed units _ => Lean.toJson (units.map (·.toNat))⟩

end JSString

end CoreJS

end
