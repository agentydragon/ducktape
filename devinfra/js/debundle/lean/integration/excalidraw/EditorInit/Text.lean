module

public import EsmSplit.CoreJS.Value

public section

open CoreJS

namespace EditorInit

/-- The one-string-argument forms used in browser feature detection. String
indices are UTF-16 code unit indices, including for isolated surrogates. -/
def stringSearch (fn : String) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  let .str input := receiver | none
  let [.str query] := args | none
  let source := input.units
  let needle := query.units
  let atIndex := fun (i : Nat) => needle.isPrefixOf (source.drop i)
  match fn with
  | "String.prototype.startsWith" => return .ret (.bool (atIndex 0))
  | "String.prototype.includes" => return .ret (.bool ((List.range (source.length + 1)).any atIndex))
  | "String.prototype.indexOf" =>
    match (List.range (source.length + 1)).find? atIndex with
    | some i => return .ret (.num (Float.ofNat i))
    | none => return .ret (.num (-1))
  | _ => none

/-- React derives DOM event names and their registration names using default Unicode
case conversion. ASCII needs only the simple one-to-one mappings. -/
def asciiCase (fn : String) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  guard (args.isEmpty && (fn == "String.prototype.toLowerCase" || fn == "String.prototype.toUpperCase"))
  let .str input := receiver | none
  guard (input.units.all (fun unit => unit.toNat < 128))
  let text ← input.toString?
  let converted := if fn == "String.prototype.toUpperCase" then text.toUpper else text.toLower
  return .ret (.str converted)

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

/-- Encode the UTF-8 octets of a well-formed JavaScript string, preserving the
ECMAScript uriComponentUnescaped characters. Isolated surrogates raise URIError. -/
def encodeComponent (input : JSString) : Request := Id.run do
  let some text := input.toString? | return .throw (.error .uri "URI malformed")
  let hex := fun n => Char.ofNat (if n < 10 then 48 + n else 55 + n)
  let mut output := ""
  for byte in text.toUTF8 do
    let n := byte.toNat
    let c := Char.ofNat n
    if n < 128 && (c.isAlphanum || "-_.!~*'()".contains c) then
      output := output.push c
    else
      output := ((output.push '%').push (hex (n / 16))).push (hex (n % 16))
  return .done (.prim (.str output))

/-- The case mapping used by startup is ASCII, with no explicit locale.
Lowercase `i` is locale-sensitive (for example in Turkish and Azerbaijani). -/
def asciiLocaleUpperCase (text : JSString) : Option JSString := do
  let value ← text.toString?
  guard (value.toList.all (fun c => c.toNat < 0x80 && c != 'i'))
  return (value.toUpper : JSString)

end EditorInit

end
