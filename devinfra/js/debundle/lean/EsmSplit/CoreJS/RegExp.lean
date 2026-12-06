module

public import EsmSplit.CoreJS.Syntax

public section

namespace CoreJS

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

def AnchoredClassPattern.parse (source : String) : Option AnchoredClassPattern := do
  let body ← source.dropPrefix? "^[^"
  let [excluded, required] := body.toString.splitOn "]*[" | none
  guard (required.endsWith "]")
  let excluded ← classRanges (JSString.encode excluded)
  let required ← classRanges (JSString.encode (required.dropEnd 1).toString)
  guard (!excluded.isEmpty && !required.isEmpty)
  return { excluded, required }

end CoreJS
