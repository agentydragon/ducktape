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
  guard (pattern.length ≤ 256)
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

namespace RegExpWord

private def word (c : Char) : Bool := c.isAlphanum || c == '_'

/-- A completed token supplies its text, whether a replacement has been
used, and the emitted UTF-16 width. -/
abbrev Flush := List Char → Bool → String × Bool × Nat

/-- Charge each emitted token before appending it. The separator, when
present, is exactly one unit because the subject is ASCII. -/
def scan (flush : Flush) (part : List Char) (out : String) (used : Bool) (remaining : Nat) :
    List Char → Option String
  | [] =>
    let (piece, _, width) := flush part used
    if width ≤ remaining then some (out ++ piece) else none
  | c :: rest =>
    if word c then scan flush (c :: part) out used remaining rest
    else
      let (piece, matched, width) := flush part used
      if width < remaining then
        scan flush [] ((out ++ piece).push c) matched (remaining - width - 1) rest
      else none

/-- Original whole-word scan without the output guard. -/
def result (flush : Flush) (part : List Char) (out : String) (used : Bool) : List Char → String
  | [] => out ++ (flush part used).1
  | c :: rest =>
    if word c then result flush (c :: part) out used rest
    else
      let (piece, matched, _) := flush part used
      result flush [] ((out ++ piece).push c) matched rest

/-- Charging the output cannot change the token stream or the first-hit
state, including when the replacement is empty. -/
theorem scan_erases {flush part out used remaining input value}
    (ok : scan flush part out used remaining input = some value) :
    result flush part out used input = value := by
  induction input generalizing part out used remaining with
  | nil =>
    simp only [scan] at ok
    split at ok
    · simpa [result] using ok
    · contradiction
  | cons c rest ih =>
    simp only [scan] at ok
    rw [result]
    split
    · next h => simp only [h, ↓reduceIte] at ok; exact ih ok
    · next h =>
      simp [h] at ok
      exact ih ok.2

end RegExpWord

/-- Whole ASCII words support literal replacement only. -/
def RegExpData.replaceWords (rx : RegExpData) (text replacement : JSString) : Option JSString := do
  guard (rx.pattern.length ≤ 256 && ["", "i", "g", "gi"].contains rx.flags)
  let alternatives ← wordPatternAlternatives? rx.pattern
  let input ← text.toString?
  let literal ← replacement.toString?
  -- At most one membership search per separator, plus the final token.
  guard (input.length ≤ 4096 && literal.length ≤ 4096 &&
    (input.length + 1) * alternatives.length ≤ 524288)
  let width := replacement.length
  let chars := input.toList
  guard (width ≤ 4096 && !literal.contains '$' && chars.all (·.toNat < 128))
  let foldCase := fun (s : String) => if rx.flags.contains 'i' then s.toLower else s
  let needles := alternatives.map foldCase
  let flush : RegExpWord.Flush := fun part used =>
    let token := String.ofList part.reverse
    if (!used || rx.flags.contains 'g') && needles.contains (foldCase token) then (literal, true, width)
    else (token, used, part.length)
  return ← RegExpWord.scan flush [] "" false RegExpLiteral.outputLimit chars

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
