module

public import EsmSplit.CoreJS.Syntax
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Substitution
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Literal
public import NativeJs.RegExp

public section

namespace CoreJS

/-- EscapeRegExpPattern for the constructor's supported non-v grammar.
A slash needs a backslash only outside a character class. Copy an escape
as a pair: a quoted bracket cannot open or close a class, and a quoted
backslash does not protect the following slash. A line terminator needs
one escape prefix, reusing the one in a legacy identity escape. -/
def quoteDelimiters (inClass : Bool) : List Char → List Char
  | [] => []
  | '\n' :: rest | '\\' :: '\n' :: rest => '\\' :: 'n' :: quoteDelimiters inClass rest
  | '\r' :: rest | '\\' :: '\r' :: rest => '\\' :: 'r' :: quoteDelimiters inClass rest
  | '\u2028' :: rest | '\\' :: '\u2028' :: rest =>
    '\\' :: 'u' :: '2' :: '0' :: '2' :: '8' :: quoteDelimiters inClass rest
  | '\u2029' :: rest | '\\' :: '\u2029' :: rest =>
    '\\' :: 'u' :: '2' :: '0' :: '2' :: '9' :: quoteDelimiters inClass rest
  | '\\' :: c :: rest => '\\' :: c :: quoteDelimiters inClass rest
  | '[' :: rest => '[' :: quoteDelimiters true rest
  | ']' :: rest => ']' :: quoteDelimiters false rest
  | '/' :: rest =>
    if inClass then '/' :: quoteDelimiters true rest
    else '\\' :: '/' :: quoteDelimiters false rest
  | c :: rest => c :: quoteDelimiters inClass rest

/-- The pinned Node runtime lacks modifier groups and rejects duplicate
named captures even in disjoint alternatives. Names are already decoded. -/
def constructorGroupsSupported (names : List String) (hasModifiers : Bool) : Bool :=
  !hasModifiers && decide names.Nodup

/-- Bound the source length for Unicode construction. Two script aliases
accepted by the literal parser have no matching Unicode script in Node;
conservatively exclude their spellings even when escaped. -/
def constructorSyntax (source flags : String) : Bool :=
  (!flags.contains 'u' ||
    (source.length ≤ 4096 && !source.contains "=Hrkt}" && !source.contains "=Katakana_Or_Hiragana}")) &&
    match NativeJs.RegExp.validateGroups source flags with
    | .ok (names, modified) => constructorGroupsSupported names modified
    | .error _ => false

/-- A successful check implies ordinary grammar validation under the same
flags and excludes duplicate names and modifiers in the parsed pattern. -/
theorem constructor_validation {source flags : String}
    (valid : constructorSyntax source flags = true) :
    (NativeJs.RegExp.validate source flags).isOk = true ∧
      ∃ names, NativeJs.RegExp.validateGroups source flags = .ok (names, false) ∧ names.Nodup := by
  unfold constructorSyntax at valid
  cases parsed : NativeJs.RegExp.validateGroups source flags with
  | error why => simp [parsed] at valid
  | ok result =>
    obtain ⟨names, modified⟩ := result
    simp only [parsed, Bool.and_eq_true, constructorGroupsSupported, Bool.not_eq_true',
      decide_eq_true_eq] at valid
    obtain ⟨_, rfl, unique⟩ := valid
    exact ⟨by unfold NativeJs.RegExp.validate; rw [parsed]; rfl, names, rfl, unique⟩

/-- Check the original grammar before quoting. Quoting first could turn an
invalid Unicode escape into a valid one. -/
def validConstructedSource (source flags : String) : Bool :=
  !source.isEmpty && constructorSyntax source flags

theorem classSlash_validation (flags : String) :
    validConstructedSource "[/]" flags = constructorSyntax "[/]" flags := by
  rfl

theorem outsideSlash_escaped (rest : List Char) :
    quoteDelimiters false ('[' :: '/' :: ']' :: '/' :: rest) =
      '[' :: '/' :: ']' :: '\\' :: '/' :: quoteDelimiters false rest := by
  rfl

theorem quotedEscape_preserved (inside : Bool) (c : Char) (rest : List Char)
    (ordinary : c ∉ ['\n', '\r', '\u2028', '\u2029']) :
    quoteDelimiters inside ('\\' :: c :: rest) = '\\' :: c :: quoteDelimiters inside rest := by
  simp at ordinary
  simp [quoteDelimiters, ordinary]

/-- Reusing the observable source in another constructor cannot accumulate
backslashes. The invariant holds even for a suffix inside a class. -/
theorem quoteDelimiters_idempotent (inside : Bool) (cs : List Char) :
    quoteDelimiters inside (quoteDelimiters inside cs) = quoteDelimiters inside cs := by
  fun_induction quoteDelimiters inside cs <;> simp_all [quoteDelimiters]
  case case15 =>
    rename_i inClass c rest _ _ _ _ noPair _ _ _ ih
    by_cases slash : c = '\\'
    · subst c
      cases rest with
      | nil => rfl
      | cons a tail => exact (noPair a tail rfl rfl).elim
    · simp_all [quoteDelimiters]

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
