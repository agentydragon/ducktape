module

public import EsmSplit.CoreJS.Runtime

public section

open CoreJS

namespace EditorInit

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
  let input ← text.toString?
  guard (flags == "" || flags == "i")
  guard ((source.toList ++ input.toList).all (fun c => c.toNat < 128))
  let insensitive := flags == "i"
  let input := (if insensitive then input.toLower else input).toList
  let found ← (source.splitOn "|").mapM fun part => literalAlternative input part insensitive
  return found.any id

end EditorInit

end
