module

public import EsmSplit.CoreJS.Runtime
import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Anchored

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
  let matchesAt := fun i =>
    needle.isPrefixOf (input.drop i) &&
      (!boundary || ((i == 0 || !(input[i-1]?).any word) && !(input[i+needle.length]?).any word))
  return if start then matchesAt 0 else (List.range (input.length + 1)).any matchesAt

/-- Test flagless anchored range classes or ASCII literal alternatives with
optional case insensitivity. -/
def regexpSearch (source flags : String) (text : JSString) : Option Bool := do
  if flags.isEmpty then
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

structure Input where
  receiver : WVal
  text : JSString
  source : String := ""
  flags : String := ""

inductive Pending where
  | exec (input : Input)
  | index (input : Input)
  | source (input : Input)
  | flag (input : Input) (flag : Char) (rest : List Char)

abbrev Next := Request × Option Pending

@[match_pattern] abbrev identity : String := "RegExp.prototype.test"

private def key (name : String) : WVal := .prim (.str name)

def start : Told → Option Next
  | .host identity receiver@(.handle _) (.prim (.str text) :: _) false =>
    some (.get receiver (key "exec"), some (.exec ⟨receiver, text, "", ""⟩))
  | _ => none

private def readFlags (input : Input) : List Char → Next
  | flag :: rest =>
    (.prim (.regExpGet (.flag flag)) [input.receiver], some (.flag input flag rest))
  | [] =>
    match regexpSearch input.source input.flags input.text with
    | some result => (.done (.prim (.bool result)), none)
    | none => (.unknown "unsupported regular expression or input to RegExp.test", none)

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .exec input, .host "RegExp.prototype.exec" =>
    (.get input.receiver (key "lastIndex"), some (.index input))
  | .exec _, _ => (.unknown "RegExp.test with a replaced exec", none)
  | .index input, .prim (.num n) =>
    if n == 0 then (.prim (.regExpGet .source) [input.receiver], some (.source input))
    else (.unknown "RegExp.test with a nonzero lastIndex", none)
  | .source input, .prim (.str source) =>
    match source.toString? with
    | some text => readFlags { input with source := text } "dgimsuvy".toList
    | none => (.unknown "unpaired surrogate in RegExp source", none)
  | .flag input flag rest, .prim (.bool enabled) =>
    readFlags { input with flags := if enabled then input.flags.push flag else input.flags } rest
  | _, _ => (.unknown "unexpected RegExp.test observation", none)

end CoreJS.RegExpTest

end
