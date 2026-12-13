module

public import EsmSplit.CoreJS.Syntax
public import NativeJs.RegExp

public section

namespace CoreJS

private def lineTerminator (c : Char) : Bool :=
  ['\n', '\r', Char.ofNat 0x2028, Char.ofNat 0x2029].contains c

/-- EscapeRegExpPattern leaves a slash inside a character class unchanged.
In the supported non-v grammar classes do not nest. Escapes consume the
following character, including brackets, without changing class state. -/
private def sourceSafe (inClass : Bool) : List Char → Bool
  | [] => !inClass
  | '\\' :: c :: rest => !lineTerminator c && sourceSafe inClass rest
  | '[' :: rest => sourceSafe true rest
  | ']' :: rest => sourceSafe false rest
  | '/' :: rest => inClass && sourceSafe inClass rest
  | c :: rest => !lineTerminator c && sourceSafe inClass rest

/-- Validate construction independently of whether the evaluator can execute a
match. Restrict to source text whose observable spelling is unchanged. -/
def validConstructedSource (source flags : String) : Bool :=
  !source.isEmpty && sourceSafe false source.toList && (NativeJs.RegExp.validate source flags).isOk

/-- The class slash passes the spelling check; validity still comes from
the same grammar as every other constructor pattern. -/
theorem classSlash_validation (flags : String) :
    validConstructedSource "[/]" flags = (NativeJs.RegExp.validate "[/]" flags).isOk := by
  rfl

/-- A slash after a class closes must be escaped, whatever follows. -/
theorem outsideSlash_rejected (source flags : String) (rest : List Char)
    (starts : source.toList = '[' :: '/' :: ']' :: '/' :: rest) :
    validConstructedSource source flags = false := by
  simp [validConstructedSource, starts, sourceSafe]

private def classEndpoint (unit : UInt16) : Bool :=
  let n := unit.toNat
  ('0'.toNat ≤ n && n ≤ '9'.toNat) || ('A'.toNat ≤ n && n ≤ 'Z'.toNat) ||
    ('a'.toNat ≤ n && n ≤ 'z'.toNat) ||
    (0x80 ≤ n && n != 0x2028 && n != 0x2029 && (n < 0xd800 || 0xdfff < n))

private def classRanges : List UInt16 → Option (List (UInt16 × UInt16))
  | [] => some []
  | first :: hyphen :: last :: rest => do
    guard (classEndpoint first && hyphen == 0x2d && classEndpoint last && first ≤ last)
    return (first, last) :: (← classRanges rest)
  | _ => none

private def hexValue (c : Char) : Option Nat := do
  if '0' ≤ c && c ≤ '9' then return c.toNat - '0'.toNat
  let lower := c.toLower
  guard ('a' ≤ lower && lower ≤ 'f')
  return lower.toNat - 'a'.toNat + 10

/-- Parse restricted classes. Bare hyphens separate ranges; Unicode escapes represent
individual UTF-16 units. -/
private def classTokens : List Char → Option (List (Option Nat))
  | [] => some []
  | '\\' :: 'u' :: a :: b :: c :: d :: rest => do
    let unit := (((← hexValue a) * 16 + (← hexValue b)) * 16 + (← hexValue c)) * 16 + (← hexValue d)
    return some unit :: (← classTokens rest)
  | '\\' :: '-' :: rest => do return some '-'.toNat :: (← classTokens rest)
  | '-' :: rest => do return none :: (← classTokens rest)
  | c :: rest => do
    guard (c.isAlphanum || c == '_' || c == ':' || c == '.')
    return some c.toNat :: (← classTokens rest)

private def validClassRanges : List (Option Nat) → Bool
  | [] => true
  | some lo :: none :: some hi :: rest => lo ≤ hi && validClassRanges rest
  | some _ :: rest => validClassRanges rest
  | _ => false

private def validBMPClassEndpoints : List (Option Nat) → Bool
  | [] => true
  | some lo :: none :: some hi :: rest =>
    lo ≤ 0xffff && hi ≤ 0xffff && classEndpoint lo.toUInt16 && classEndpoint hi.toUInt16 &&
      validBMPClassEndpoints rest
  | some unit :: rest =>
    unit ≤ 0xffff && classEndpoint unit.toUInt16 && validBMPClassEndpoints rest
  | _ => false

/-- A nonempty, non-negated BMP character class with ordered ranges and source-safe
endpoints. This intentionally does not implement general regular-expression syntax. -/
def isSourceSafeBMPClass (source : String) : Bool := Id.run do
  let body := match source.toList with
    | '[' :: rest =>
      match rest.reverse with
      | ']' :: body => some body.reverse
      | _ => none
    | _ => none
  let some body := body | return false
  let some tokens := classTokens body | return false
  return !tokens.isEmpty && validClassRanges tokens && validBMPClassEndpoints tokens

def combiningMarksPattern : String := "[\\u0300-\\u036f\\ufe20-\\ufe2f\\u20d0-\\u20ff]"

theorem combiningMarksPattern_is_source_safe_BMP_class :
    isSourceSafeBMPClass combiningMarksPattern = true := by
  decide

theorem reversedCombiningMarkRange_is_rejected :
    isSourceSafeBMPClass "[\\u036f-\\u0300\\ufe20-\\ufe2f\\u20d0-\\u20ff]" = false := by
  decide

theorem asciiBMPRange_is_source_safe : isSourceSafeBMPClass "[a-z]" = true := by
  decide

/-- Recognize flagless anchored patterns with a leading class followed by zero or more
characters of a second class. Construction preserves the source verbatim. -/
def isAnchoredClassSequence (source : String) : Bool := Id.run do
  let some body := source.dropPrefix? "^[" | return false
  let some body := body.toString.dropSuffix? "]*$" | return false
  let [first, rest] := body.toString.splitOn "][" | return false
  return [first, rest].all fun part => !part.isEmpty &&
    ((classTokens part.toList).map validClassRanges).getD false

structure AnchoredClassPattern where
  excluded : List (UInt16 × UInt16)
  required : List (UInt16 × UInt16)

/-- The flagless anchored decimal fragment: optional minus, leading zeros,
then a bounded run of ASCII digits. -/
def boundedDecimalRange (source : String) : Option (Nat × Nat) := do
  let body ← source.dropPrefix? "^-?(0*)\\d{"
  let body ← body.toString.dropSuffix? "}$"
  let [low, high] := body.toString.splitOn "," | none
  let min ← low.toNat?
  let max ← high.toNat?
  guard (min ≤ max)
  return (min, max)

/-- The leading zero group can backtrack to supply the minimum digit count. -/
def boundedDecimalTest (bounds : Nat × Nat) (input : JSString) : Bool :=
  let units := if input.units.head? == some 45 then input.units.drop 1 else input.units
  units.all (fun u => 48 ≤ u && u ≤ 57) &&
    bounds.1 ≤ units.length && (units.dropWhile (· == 48)).length ≤ bounds.2

def AnchoredClassPattern.parse (source : String) : Option AnchoredClassPattern := do
  let body ← source.dropPrefix? "^[^"
  let [excluded, required] := body.toString.splitOn "]*[" | none
  guard (required.endsWith "]")
  let excluded ← classRanges (JSString.encode excluded)
  let required ← classRanges (JSString.encode (required.dropEnd 1).toString)
  guard (!excluded.isEmpty && !required.isEmpty)
  return { excluded, required }

/-- Match `^[^ranges]*[ranges]` without flags. The final class can match any
position before or at the first code unit that stops the negated class. -/
def AnchoredClassPattern.test (pattern : AnchoredClassPattern) (input : JSString) : Bool :=
  let contains := fun ranges unit => ranges.any fun (lo, hi) => lo ≤ unit && unit ≤ hi
  let rec scan : List UInt16 → Bool
    | [] => false
    | unit :: rest => contains pattern.required unit || (!contains pattern.excluded unit && scan rest)
  scan input.units

private def wordPatternAlternatives? (source : String) : Option (List String) := do
  let body ← source.dropPrefix? "\\b"
  let body ← body.toString.dropSuffix? "\\b"
  let body := body.toString
  let alternatives :=
    if body.startsWith "(" && body.endsWith ")" then
      ((body.drop 1).dropEnd 1).toString.splitOn "|"
    else [body]
  let word := fun (c : Char) => c.isAlphanum || c == '_'
  guard (alternatives.all fun s => !s.isEmpty && s.toList.all (fun c => c.toNat < 128 && word c))
  return alternatives

private def literalClassUnits : List Char → Option (List UInt16)
  | [] => some []
  | '\\' :: c :: rest => do
    guard (c == '[' || c == ']')
    return c.toNat.toUInt16 :: (← literalClassUnits rest)
  | c :: rest => do
    guard (c.toNat < 128 && (c.isAlphanum || c == '|' || c == '_'))
    return c.toNat.toUInt16 :: (← literalClassUnits rest)

/-- A single PatternCharacter, or a class of literal code units. Reject
syntax such as `.` and `|` and characters that span two UTF-16 units. -/
private def literalMatchUnits (pattern : String) : Option (List UInt16) := do
  if let [c] := pattern.toList then
    guard (!NativeJs.RegExp.syntaxCharacter.contains c)
    let [u] := JSString.encodeChar c | none
    return [u]
  let body ← pattern.dropPrefix? "["
  let body ← body.toString.dropSuffix? "]"
  let units ← literalClassUnits body.toString.toList
  guard (!units.isEmpty)
  return units

/-- [RegExp.prototype[@@replace]](https://tc39.es/ecma262/#sec-regexp.prototype-@@replace)
with only the global flag and a literal replacement. Each match consumes one
code unit, so a single pass finds every match without scanning inserted text.
The caller guards the matcher, the prototype and the initial lastIndex. -/
private def RegExpData.replaceLiteralUnits (rx : RegExpData) (text replacement : JSString) : Option JSString := do
  guard (rx.flags == "g" && !replacement.units.contains 36)
  let units ← literalMatchUnits rx.pattern
  return JSString.ofUnits (text.units.flatMap fun c => if units.contains c then replacement.units else [c])

/-- Replace supported code units or whole ASCII words. Replacement strings containing
`$` are left unsupported because replacement substitutions are outside this model. -/
def RegExpData.replaceLiteral (rx : RegExpData) (text replacement : JSString) : Option JSString := do
  if let some result := rx.replaceLiteralUnits text replacement then return result
  let input ← text.toString?
  let literal ← replacement.toString?
  guard (!literal.contains '$' && input.toList.all (·.toNat < 128))
  guard (["", "i", "g", "gi"].contains rx.flags)
  let alternatives ← wordPatternAlternatives? rx.pattern
  let foldCase := fun (s : String) => if rx.flags.contains 'i' then s.toLower else s
  let needles := alternatives.map foldCase
  let word := fun (c : Char) => c.isAlphanum || c == '_'
  let flush := fun (part : List Char) (used : Bool) =>
    let token := String.ofList part.reverse
    if (!used || rx.flags.contains 'g') && needles.contains (foldCase token) then (literal, true)
    else (token, used)
  let rec scan (part : List Char) (out : String) (used : Bool) : List Char → String
    | [] => out ++ (flush part used).1
    | c :: rest =>
      if word c then scan (c :: part) out used rest
      else
        let (piece, matched) := flush part used
        scan [] ((out ++ piece).push c) matched rest
  return scan [] "" false input.toList

end CoreJS
