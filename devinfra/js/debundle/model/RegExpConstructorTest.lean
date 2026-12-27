module

import CoreJS.Machine.Basic

public section

open CoreJS

private def call : Call World.probe := Machine.call 30

private def regexpConstructor : Val := .host (.intrinsic ⟨"%RegExp%"⟩)

private def newRegExp : List Val → M World.probe Val :=
  Machine.construct 30 regexpConstructor regexpConstructor

private def observe (regexp : Val) : M World.probe (List Val) := do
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
  let combiningMarks ← call regexpConstructor .undef
    [.str "[\\u0300-\\u036f\\ufe20-\\ufe2f\\u20d0-\\u20ff]", .str "g"]
  let alternateRange ← newRegExp [.str "[a-z]", .str "g"]
  let anchoredSequence ← call regexpConstructor .undef [.str "^[A-Z][a-z]*$"]
  let composedSource := "^(?:" ++ "cat|dog" ++ ")$"
  let composed ← newRegExp [.str composedSource, .str "i"]
  let slash ← newRegExp [.str "[/]", .str "g"]
  let escaped ← call regexpConstructor .undef [.str "[\\]/]", .str "i"]
  let path ← newRegExp [.str "a/b", .str "i"]
  let letter ← call regexpConstructor .undef [.str "^\\p{Letter}+$", .str "u"]
  let script ← newRegExp [.str "[\\P{Script=Greek}\\u{1F642}]", .str "gu"]
  let reversed ← newRegExp [.str "(?:猫|\\p{S})", .str "ug"]
  let lines ← newRegExp [.str "[^/\n]+/\r\n\u2028\u2029", .str "u"]
  let escapedLines ← newRegExp [.str "[^\\\n]/\\\r\\\u2028\\\u2029"]
  let paired ← newRegExp [.str "\\\\\n/", .str "gu"]
  let empty ← newRegExp [.str ""]
  let omitted ← call regexpConstructor .undef []
  let absent ← newRegExp [.undef, .str "g"]
  return (← observe combiningMarks) ++ (← observe alternateRange) ++ (← observe anchoredSequence) ++
    (← observe composed) ++ (← observe slash) ++ (← observe escaped) ++ (← observe path) ++
    (← observe letter) ++ (← observe script) ++ (← observe reversed) ++
    (← observe lines) ++ (← observe escapedLines) ++ (← observe paired) ++
    (← observe empty) ++ (← observe omitted) ++ (← observe absent) ++
    [← getProp call (.obj regexpProto) (.str "source")]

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
      [outcomeKind (call regexpConstructor .undef [.str "[\\u036f-\\u0300]", .str "g"]),
        outcomeKind (newRegExp [.str "[\\u0300-\\u036f", .str "g"]),
        outcomeKind (newRegExp [.str "(?:cat|dog", .str "i"]),
        outcomeKind (newRegExp [.str "[^/\n", .str "u"]),
        outcomeKind (newRegExp [.str "[^\\\n]", .str "u"]),
        outcomeKind (newRegExp [.str "[a-z]", .str "gi"])]
    IO.println (String.intercalate "\n" ((values.map render) ++ refused))
  | .throw _ _ => throw (IO.userError "RegExp observations unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "RegExp observations exhausted fuel")
  | .violated _ => throw (IO.userError "RegExp observations violated a promise")

end
