module

import CoreJS.Runtime.ECMAScript.RegExp.Test
import CoreJS.Runtime.ECMAScript.PrimitiveCalls

public section

open CoreJS CoreJS.NativePrimitiveCalls RegExpTest
open Lean (Json)

private def textJSON (s : JSString) : IO Json := do
  let some text := s.toString? | throw (IO.userError "expected a well-formed text result")
  pure (.str text)

private def hostResult (operation : String) : Option HostResult → IO Json
  | some (.ret (.str text)) => textJSON text
  | some (.ret (.bool value)) => pure (.bool value)
  | some (.ret (.num value)) => IO.ofExcept (Json.parse (Num.toString value))
  | _ => throw (IO.userError s!"{operation} did not return a primitive value")

private def searchResults : IO Json := do
  let input := JSString.ofUnits [0xd83d, 0xde00, 0xd800, 0x78]
  let high := JSString.ofUnits [0xd83d]
  let low := JSString.ofUnits [0xde00]
  let lone := JSString.ofUnits [0xd800]
  let cases : List (String × JSString × List Primitive) := [
    ("startsWith", input, [.str high]), ("startsWith", input, [.str low]),
    ("startsWith", "word", [.str "ord", .num 1]),
    ("includes", input, [.str low]), ("includes", input, [.str (JSString.ofUnits [0xdc00])]),
    ("indexOf", input, [.str lone]), ("indexOf", input, [.str "x"]),
    ("indexOf", input, [.str "z"]), ("indexOf", "", [.str ""])]
  return Lean.toJson (← cases.mapM fun (method, text, args) =>
    hostResult method (stringSearch (.intrinsic (.member "String.prototype" method)) (.str text) args))

private def caseResults : IO Json := do
  let lower ← hostResult "toLowerCase" (asciiCase (HostIdentity.intrinsic ⟨"%String.prototype.toLowerCase%"⟩) (.str "INDEX_42") [])
  let upper ← hostResult "toUpperCase" (asciiCase (HostIdentity.intrinsic ⟨"%String.prototype.toUpperCase%"⟩) (.str "index_42") [])
  let some localized := asciiLocaleUpperCase "canvas I 42!" |
    throw (IO.userError "locale-independent ASCII was refused")
  return Lean.toJson [lower, upper, ← textJSON localized]

private def regexpResults : IO Json := do
  let cases : List (String × String × JSString) := [
    ("^start|\\b(end)\\b", "", "started"), ("^start|\\b(end)\\b", "", "later start"),
    ("^start|\\b(end)\\b", "", "the end."), ("\\b(end)\\b", "", "_end end_ blend"),
    ("\\b(end)\\b", "i", "End!"), ("\\b(end)\\b", "", "End!"),
    ("^start", "i", "START"), ("^start", "i", "\nSTART"), ("one|two", "i", "xxTWOxx"),
    ("^[^a-z]*[א-ת]", "", " .שלום"), ("^[^a-z]*[א-ת]", "", "aשלום"),
    ("^[^a-z]*[א-ת]", "", JSString.ofUnits (0xd800 :: JSString.encode "שלום"))]
  return Lean.toJson (← cases.mapM fun (source, flags, text) => do
    let some answer := regexpSearch source flags text |
      throw (IO.userError s!"supported regexp refused: /{source}/{flags}")
    pure answer)

private def uriResults : IO Json := do
  let cases : List JSString := ["AZaz09-_.!~*'() +/%?#é😀", JSString.ofUnits [0xd800], JSString.ofUnits [0xdc00]]
  return Lean.toJson (← cases.mapM fun text =>
    match encodeComponent text with
    | .done (.prim (.str value)) => textJSON value
    | .throw (.error .uri _) => pure (Json.mkObj [("error", .str "URIError")])
    | _ => throw (IO.userError "unexpected encodeURIComponent result"))

private def checkRefusals : IO Unit := do
  let regexps := [("\\Bword\\B", "i"), ("^word", "m"), ("word", "g"), ("word", "y"), ("word", "u"),
    ("(a|b)", ""), ("^word|a.*b", ""), ("word|", ""), ("^[^a-z]*[א-ת]", "i")]
  for (source, flags) in regexps do
    unless (regexpSearch source flags "word").isNone do
      throw (IO.userError s!"unsupported regexp was evaluated: /{source}/{flags}")
  unless (regexpSearch "word" "" "éword").isNone do
    throw (IO.userError "literal regexp accepted non-ASCII input")
  unless (stringSearch (HostIdentity.intrinsic ⟨"%String.prototype.includes%"⟩) (.str "word") [.num 0]).isNone do
    throw (IO.userError "substring search accepted a non-string query")
  unless (asciiCase (HostIdentity.intrinsic ⟨"%String.prototype.toUpperCase%"⟩) (.str "ß") []).isNone &&
      (asciiCase (HostIdentity.intrinsic ⟨"%String.prototype.toLowerCase%"⟩) (.str "I") [.str "tr"]).isNone &&
      (asciiLocaleUpperCase "i").isNone && (asciiLocaleUpperCase (JSString.ofUnits [0xd800])).isNone do
    throw (IO.userError "unsupported case conversion was evaluated")

def main : IO Unit := do
  checkRefusals
  IO.println (Json.mkObj [("search", ← searchResults), ("case", ← caseResults),
    ("regexp", ← regexpResults), ("uri", ← uriResults)]).compress

end
