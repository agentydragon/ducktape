module

public import EsmSplit.CoreJS.Runtime
import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Anchored
import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture
import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpMatch

public section

namespace CoreJS.RegExpTest

private def word (c : Char) : Bool := c.isAlphanum || c == '_'

/-- Literal-only alternatives on ASCII input. Each alternative can be anchored
at the start or enclosed in word boundaries. A single capture around a word
does not affect the boolean result. Other regexp syntax needs full RegExpExec. -/
private def literalAlternative (input : List Char) (pattern : String) (ignoreCase : Bool) : Option Bool := do
  let start := pattern.startsWith "^"
  let boundary := pattern.startsWith "\\b" && pattern.endsWith "\\b"
  let body := if start then (pattern.drop 1).toString
    else if boundary then ((pattern.drop 2).dropEnd 2).toString else pattern
  let text := if body.startsWith "(" && body.endsWith ")" then ((body.drop 1).dropEnd 1).toString else body
  let needle := (if ignoreCase then text.toLower else text).toList
  guard (!needle.isEmpty && needle.all word)
  -- Carry the left boundary along the remaining suffix. Dropping from the
  -- original list at every position made even a single-letter miss quadratic.
  let width := needle.length
  let rec scan (left : Bool) : List Char → Bool
    | [] => false
    | c :: rest =>
      if (!boundary || left) && needle.isPrefixOf (c :: rest) &&
          (!boundary || !((c :: rest)[width]?).any word) then true
      else if start then false else scan (!word c) rest
  return scan true input

/-- Exactly two nonempty printable ASCII literals around one lazy wildcard.
Escaped syntax characters belong to the literal on their side. -/
def lazyLiterals? (source : String) : Option (List UInt16 × List UInt16) := do
  guard (source.length ≤ 256)
  let '^' :: rest := source.toList | none
  let (left, '.' :: '*' :: '?' :: tail) ← RegExpCapture.literal rest | none
  let (right, ['$']) ← RegExpCapture.literal tail | none
  guard (!left.isEmpty && !right.isEmpty)
  return (left, right)

/-- With both anchors and a fixed suffix, only one stop of ECMAScript
RepeatMatcher can succeed. Compare the entire suffix after consuming the
left literal so the two cannot overlap. -/
private def between (left right units : List UInt16) : Bool :=
  let rest := units.drop left.length
  let n := rest.length - right.length
  left.isPrefixOf units && rest.drop n == right && (rest.take n).all RegExpCapture.dot

/-- Test flagless anchored patterns or ASCII literal alternatives with
optional case insensitivity. -/
def regexpSearch (source flags : String) (text : JSString) : Option Bool := do
  if flags.isEmpty then
    if let some (left, right) := lazyLiterals? source then
      let units := text.units
      guard (units.length ≤ 1024)
      return between left right units
    if let some pattern := AnchoredClassPattern.parse source then
      return pattern.test text
    if let some bounds := boundedDecimalRange source then
      return boundedDecimalTest bounds text
    if let some result := Anchored.run source text then return result.isSome
  let input ← text.toString?
  guard (flags == "" || flags == "i")
  guard ((source.toList ++ input.toList).all (fun c => c.toNat < 128))
  let insensitive := flags == "i"
  let input := (if insensitive then input.toLower else input).toList
  let found ← (source.splitOn "|").mapM fun part => literalAlternative input part insensitive
  return found.any id

private theorem between_iff (left right units : List UInt16) :
    between left right units = true ↔
      ∃ middle, units = left ++ (middle ++ right) ∧
        ∀ c ∈ middle, c ≠ 10 ∧ c ≠ 13 ∧ c ≠ 0x2028 ∧ c ≠ 0x2029 := by
  simp only [between, Bool.and_eq_true, List.isPrefixOf_iff_prefix, beq_iff_eq,
    List.all_eq_true, RegExpCapture.dot, bne_iff_ne, and_assoc]
  constructor
  · rintro ⟨⟨rest, rfl⟩, suffix, allowed⟩
    simp only [List.drop_left] at suffix allowed
    refine ⟨_, ?_, allowed⟩
    apply congrArg (left ++ ·)
    exact (List.take_append_drop _ rest).symm.trans (congrArg (_ ++ ·) suffix)
  · rintro ⟨middle, rfl, allowed⟩
    refine ⟨⟨_, rfl⟩, ?_⟩
    simpa using allowed

/-- The flagless Boolean dispatcher declines over-budget input. Within the
bound it answers true exactly for a full decomposition whose middle contains
none of the four ECMAScript LineTerminators, including on ill-formed UTF-16. -/
theorem regexpSearch_lazy {source left right} (parsed : lazyLiterals? source = some (left, right))
    (text : JSString) (result : Bool) :
    regexpSearch source "" text = some result ↔
      text.units.length ≤ 1024 ∧ (result = true ↔
        ∃ middle, text.units = left ++ (middle ++ right) ∧
          ∀ c ∈ middle, c ≠ 10 ∧ c ≠ 13 ∧ c ≠ 0x2028 ∧ c ≠ 0x2029) := by
  rw [← between_iff, ← Bool.eq_iff_iff, @eq_comm Bool result]
  by_cases bound : text.units.length ≤ 1024 <;>
    simp [regexpSearch, parsed, guard, bound, show (failure : Option Unit) = none from rfl]

structure Input where
  receiver : WVal
  text : JSString
  source : String := ""
  flags : String := ""

inductive Pending where
  | exec (input : Input)
  | index (input : Input)
  | updated (matched : Bool)
  | source (input : Input)
  | flag (input : Input) (flag : Char) (rest : List Char)

abbrev Next := Request × Option Pending

@[match_pattern] abbrev identity : String := "%RegExp.prototype.test%"

private def key (name : String) : WVal := .prim (.str name)

def start : Told → Option Next
  | .host identity receiver@(.handle _) (.prim (.str text) :: _) false =>
    some (.get receiver (key "exec"), some (.exec ⟨receiver, text, "", ""⟩))
  | _ => none

private def readFlags (input : Input) : List Char → Next
  | flag :: rest =>
    (.prim (.regExpGet (.flag flag)) [input.receiver], some (.flag input flag rest))
  | [] => (.get input.receiver (key "lastIndex"), some (.index input))

/-- Reuse intrinsic exec after the observable reads. Only the success bit
survives the lastIndex write; a throwing Set never reaches `updated`. -/
private def statefulTest (input : Input) (index : Float) : Next :=
  let slots : RegExpMatch.Slots :=
    { receiver := input.receiver, input := input.text, source := input.source, direct := true,
      global := input.flags.contains 'g', sticky := input.flags.contains 'y' }
  match RegExpMatch.resume (.lastIndex slots) (.prim (.num index)) with
  | (write@(.set ..), some (.updated _ hit)) => (write, some (.updated hit.isSome))
  | (.unknown why, _) => (.unknown why, none)
  | _ => (.unknown "unexpected stateful RegExp exec result", none)

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .exec input, .host RegExpMatch.execIdentity =>
    -- Intrinsic exec checks the RegExp brand before Get(lastIndex).
    (.prim (.regExpGet .source) [input.receiver], some (.source input))
  | .exec _, _ => (.unknown "RegExp.test with a replaced exec", none)
  | .index input, .prim (.num n) =>
    if ["g", "y", "gy"].contains input.flags then statefulTest input n
    else if n != 0 then (.unknown "RegExp.test with a nonzero lastIndex", none)
    else
      match regexpSearch input.source input.flags input.text with
      | some result => (.done (.prim (.bool result)), none)
      | none => (.unknown "unsupported regular expression or input to RegExp.test", none)
  | .updated matched, _ => (.done (.prim (.bool matched)), none)
  | .source input, .prim (.str source) =>
    match source.toString? with
    | some text => readFlags { input with source := text } "dgimsuvy".toList
    | none => (.unknown "unpaired surrogate in RegExp source", none)
  | .flag input flag rest, .prim (.bool enabled) =>
    readFlags { input with flags := if enabled then input.flags.push flag else input.flags } rest
  | _, _ => (.unknown "unexpected RegExp.test observation", none)

end CoreJS.RegExpTest

end
