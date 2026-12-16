module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def regexpConstructor : Val := .host "%RegExp%"

private def observe (regexp : Val) : M World.probe (List Val) := do
  let call := callFn 30
  let source ← getProp call regexp (.str "source")
  let flags ← getProp call regexp (.str "flags")
  let hasIndices ← getProp call regexp (.str "hasIndices")
  let global ← getProp call regexp (.str "global")
  let ignoreCase ← getProp call regexp (.str "ignoreCase")
  let multiline ← getProp call regexp (.str "multiline")
  let dotAll ← getProp call regexp (.str "dotAll")
  let unicode ← getProp call regexp (.str "unicode")
  let unicodeSets ← getProp call regexp (.str "unicodeSets")
  let sticky ← getProp call regexp (.str "sticky")
  let lastIndex ← getProp call regexp (.str "lastIndex")
  pure
    [source, flags, hasIndices, global, ignoreCase, multiline, dotAll, unicode, unicodeSets, sticky,
      lastIndex]

private def scenario : M World.probe (List Val) := do
  let combiningMarks ← callFn 30 regexpConstructor .undef
    [.str "[\\u0300-\\u036f\\ufe20-\\ufe2f\\u20d0-\\u20ff]", .str "g"]
  let alternateRange ← construct 30 regexpConstructor [.str "[a-z]", .str "g"]
  let anchoredSequence ← callFn 30 regexpConstructor .undef [.str "^[A-Z][a-z]*$"]
  let composedSource := "^(?:" ++ "cat|dog" ++ ")$"
  let composed ← construct 30 regexpConstructor [.str composedSource, .str "i"]
  let slash ← construct 30 regexpConstructor [.str "[/]", .str "g"]
  let escaped ← callFn 30 regexpConstructor .undef [.str "[\\]/]", .str "i"]
  let path ← construct 30 regexpConstructor [.str "a/b", .str "i"]
  let letter ← callFn 30 regexpConstructor .undef [.str "^\\p{Letter}+$", .str "u"]
  let script ← construct 30 regexpConstructor [.str "[\\P{Script=Greek}\\u{1F642}]", .str "gu"]
  let reversed ← construct 30 regexpConstructor [.str "(?:猫|\\p{S})", .str "ug"]
  let lines ← construct 30 regexpConstructor [.str "[^/\n]+/\r\n\u2028\u2029", .str "u"]
  let escapedLines ← construct 30 regexpConstructor [.str "[^\\\n]/\\\r\\\u2028\\\u2029"]
  let paired ← construct 30 regexpConstructor [.str "\\\\\n/", .str "gu"]
  return (← observe combiningMarks) ++ (← observe alternateRange) ++ (← observe anchoredSequence) ++
    (← observe composed) ++ (← observe slash) ++ (← observe escaped) ++ (← observe path) ++
    (← observe letter) ++ (← observe script) ++ (← observe reversed) ++
    (← observe lines) ++ (← observe escapedLines) ++ (← observe paired)

private def render : Val → String
  | .str value => value.toString?.getD "ill-formed string"
  | .bool value => toString value
  | .num value => Num.toString value
  | _ => "unexpected"

private def outcomeKind (computation : M World.probe Val) : String :=
  match computation (initialState World.probe 1 []) with
  | .ok _ _ => "ok"
  | .throw _ _ => "throw"
  | .unknown _ _ => "unknown"
  | .fuel => "fuel"
  | .violated _ => "violated"

def main (args : List String) : IO Unit := do
  if let source :: inputs := args then
    let some pattern := AnchoredClassPattern.parse source
      | throw (IO.userError "expected a flagless anchored class pattern")
    for input in inputs do
      IO.println (pattern.test (.text input))
    return
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ =>
    let refused :=
      [outcomeKind (callFn 30 regexpConstructor .undef [.str "[\\u036f-\\u0300]", .str "g"]),
        outcomeKind (construct 30 regexpConstructor [.str "[\\u0300-\\u036f", .str "g"]),
        outcomeKind (construct 30 regexpConstructor [.str "(?:cat|dog", .str "i"]),
        outcomeKind (construct 30 regexpConstructor [.str "[^/\n", .str "u"]),
        outcomeKind (construct 30 regexpConstructor [.str "[^\\\n]", .str "u"]),
        outcomeKind (construct 30 regexpConstructor [.str "[a-z]", .str "gi"])]
    IO.println (String.intercalate "\n" ((values.map render) ++ refused))
  | .throw _ _ => throw (IO.userError "RegExp observations unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "RegExp observations exhausted fuel")
  | .violated _ => throw (IO.userError "RegExp observations violated a promise")

end
