module

public import EsmSplit.CoreJS.Syntax
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Substitution
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Literal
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

/-- In a non-Unicode class, syntax characters such as . and [ denote
themselves. A backslash can quote a syntax character or a hyphen. Leave
ranges, shorthand sets and character escapes to a more general matcher. -/
private def literalClassUnits : List Char → Option (List UInt16)
  | [] => some []
  | '\\' :: c :: rest => do
    guard (NativeJs.RegExp.syntaxCharacter.contains c || c == '-')
    return c.toNat.toUInt16 :: (← literalClassUnits rest)
  | c :: rest => do
    guard (32 ≤ c.toNat && c.toNat < 127 && !"-]\\".contains c)
    return c.toNat.toUInt16 :: (← literalClassUnits rest)

/-- A single PatternCharacter, escaped syntax character, or positive class.
Each successful match consumes exactly one UTF-16 unit. -/
def literalMatchUnits (pattern : String) : Option (List UInt16) := do
  if let [c] := pattern.toList then
    guard (!NativeJs.RegExp.syntaxCharacter.contains c)
    let [u] := JSString.encodeChar c | none
    return [u]
  if let ['\\', c] := pattern.toList then
    guard (NativeJs.RegExp.syntaxCharacter.contains c)
    return [c.toNat.toUInt16]
  let body ← pattern.dropPrefix? "["
  let body ← body.toString.dropSuffix? "]"
  guard (!body.isEmpty && !body.startsWith "^")
  literalClassUnits body.toString.toList

/-- A captured start assertion or one unit outside a literal class,
followed by a nonempty ASCII literal. Both parsers must consume their
entire operand, so an escaped bracket cannot close the class early. -/
def RegExpCapture.prefix? (pattern : String) : Option (Units × Units) := do
  guard (pattern.length ≤ 256)
  let body ← pattern.dropPrefix? "(^|[^"
  let [excluded, suffix] := body.toString.splitOn "])" | none
  let excluded ← literalClassUnits excluded.toList
  let (fixed, []) ← literal suffix.toList | none
  guard (!excluded.isEmpty && !fixed.isEmpty)
  return (excluded, fixed)

/-- At offset zero try the empty capture first. If its continuation
fails, the class may still consume the first unit at the same position. -/
@[expose] def RegExpCapture.prefixChoices (excluded fixed : Units) : Choices :=
  fun initial c =>
    let consuming := if excluded.contains c then [] else
      [Branch.mk (c :: fixed) (some [c]) none]
    if initial then Branch.mk fixed (some []) none :: consuming else consuming

/-- At most one membership test and two literal comparisons per position. -/
@[expose] def RegExpCapture.replacePrefix (excluded fixed : Units) (text replacement : JSString) :
    Option JSString :=
  replaceWith (prefixChoices excluded fixed)
    (text.units.length * (excluded.length + 2 * fixed.length + 1)) text replacement

/-- Whole ASCII words support literal replacement only. -/
def RegExpData.replaceWords (rx : RegExpData) (text replacement : JSString) : Option JSString := do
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

/-- Try global unit and capture matchers, whole words, then fixed literals. The caller checks
the instance, prototype, writable lastIndex and initial positive zero. -/
def RegExpData.replaceString (rx : RegExpData) (text replacement : JSString) : Option JSString := do
  if rx.flags == "g" then
    if let some units := literalMatchUnits rx.pattern then
      return ← RegExpSubstitution.replace units text replacement
    if let some alternatives := RegExpCapture.compile rx.pattern then
      return ← RegExpCapture.replace alternatives text replacement
    if let some (excluded, fixed) := RegExpCapture.prefix? rx.pattern then
      return ← RegExpCapture.replacePrefix excluded fixed text replacement
  rx.replaceWords text replacement <|> RegExpLiteral.replace rx.pattern rx.flags text replacement

theorem RegExpData.replaceString_units {rx : RegExpData} {units : List UInt16}
    (global : rx.flags = "g") (matcher : literalMatchUnits rx.pattern = some units)
    (text replacement : JSString) :
    rx.replaceString text replacement = RegExpSubstitution.replace units text replacement := by
  simp [RegExpData.replaceString, global, matcher]

theorem RegExpData.replaceString_capture {rx : RegExpData} {choices : List RegExpCapture.Branch}
    (global : rx.flags = "g") (multi : literalMatchUnits rx.pattern = none)
    (matcher : RegExpCapture.compile rx.pattern = some choices) (text replacement : JSString) :
    rx.replaceString text replacement = RegExpCapture.replace choices text replacement := by
  simp [RegExpData.replaceString, global, multi, matcher]

theorem RegExpData.replaceString_prefix {rx : RegExpData} {excluded fixed}
    (global : rx.flags = "g") (multi : literalMatchUnits rx.pattern = none)
    (ordinary : RegExpCapture.compile rx.pattern = none)
    (matcher : RegExpCapture.prefix? rx.pattern = some (excluded, fixed)) (text replacement : JSString) :
    rx.replaceString text replacement = RegExpCapture.replacePrefix excluded fixed text replacement := by
  simp [RegExpData.replaceString, global, multi, ordinary, matcher]

theorem RegExpData.replaceString_literal {rx : RegExpData} {text replacement : JSString}
    (prior : rx.flags = "g" → literalMatchUnits rx.pattern = none ∧
      RegExpCapture.compile rx.pattern = none ∧ RegExpCapture.prefix? rx.pattern = none)
    (words : rx.replaceWords text replacement = none) :
    rx.replaceString text replacement = RegExpLiteral.replace rx.pattern rx.flags text replacement := by
  by_cases global : rx.flags = "g"
  · simp [RegExpData.replaceString, global, (prior global).1, (prior global).2.1, (prior global).2.2, words]
  · simp [RegExpData.replaceString, global, words]

end CoreJS
