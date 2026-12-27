module

import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def call {W : World} : Call W := Machine.call 80

private def regexpLiteral {W : World} (pattern flags : String) : M W Val :=
  ModelTest.runValue 80 { vars := [], this := .undef } (.regexp ⟨pattern, flags⟩)

private def replaceWith {W : World} (pattern flags input replacement : String) :
    M W (Val × Val) := do
  let regexp ← regexpLiteral pattern flags
  let method ← getProp call (.str input) (.str "replace")
  let result ← call method (.str input) [regexp, .str replacement]
  let lastIndex ← getProp call regexp (.str "lastIndex")
  pure (result, lastIndex)

private def scenario : M World.probe (List Val) := do
  let label ← replaceWith "\\bCtrlOrCmd\\b" "gi"
    "ctrlorcmd+CtrlOrCmd+CtrlOrCmd_+xCtrlOrCmd" "Ctrl"
  let names ← replaceWith "\\b(Enter|Return)\\b" "i" "return ENTER" "Enter"
  let regexp ← Machine.construct 80 (.host (.intrinsic ⟨"%RegExp%"⟩)) (.host (.intrinsic ⟨"%RegExp%"⟩)) [.str "\\bcat\\b", .str "g"]
  let input := Val.str "cat catapult cat"
  let method ← getProp call input (.str "replace")
  let constructed ← call method input [regexp, .str "x"]
  let deleted ← replaceWith "\\b(cat|dog)\\b" "gi" "cat,dog!CAT" ""
  let first ← replaceWith "\\bcat\\b" "" "cat.cat" "🐾"
  pure [label.1, label.2, names.1, constructed, deleted.1, first.1]

private def literalClass : M World.probe (Val × Val) :=
  replaceWith "[a|_\\[\\]]" "g" "🙂a|b_[Q]" "-"

private def dirtyLastIndex : M World.probe Val := do
  let regexp ← regexpLiteral "\\bcat\\b" "g"
  let _ ← setProp call regexp (.str "lastIndex") (.num 1)
  let method ← getProp call (.str "cat cat") (.str "replace")
  call method (.str "cat cat") [regexp, .str "x"]

private def unsupportedPattern : M World.probe Val := do
  let regexp ← regexpLiteral "\\bca.\\b" "g"
  let method ← getProp call (.str "cat") (.str "replace")
  call method (.str "cat") [regexp, .str "x"]

private def replacementSubstitution : M World.probe Val := do
  let (value, _) ← replaceWith "\\b(Enter)\\b" "g" "Enter Enter" "$1"
  pure value

private def nonAsciiInput : M World.probe Val := do
  let (value, _) ← replaceWith "\\bcat\\b" "g" "cát cat" "x"
  pure value

private def replacementFallbackWorld : World :=
  { World.probe with
    talk := fun told state =>
      match told with
      | .host (.intrinsic ⟨"%String.prototype.replace%"⟩) _ _ false => (.done (.prim (.str "world-fallback")), state)
      | _ => (.unknown "unexpected host fallback", state) }

private def shadowedSymbolReplace : M replacementFallbackWorld Val := do
  let regexp ← regexpLiteral "\\bcat\\b" "g"
  let _ ← setProp call regexp (.symbol (.wellKnown .replace)) (.host (.embedder "custom replace"))
  let method ← getProp call (.str "cat") (.str "replace")
  call method (.str "cat") [regexp, .str "x"]

private def shadowedExec : M replacementFallbackWorld Val := do
  let regexp ← regexpLiteral "\\bcat\\b" "g"
  let _ ← setProp call (.obj regexpProto) (.str "exec") (.host (.embedder "custom exec"))
  let method ← getProp call (.str "cat") (.str "replace")
  call method (.str "cat") [regexp, .str "x"]

private def inheritedReplaceAccessor : M replacementFallbackWorld Val := do
  let prototype ← alloc
    { proto := some objectProto,
      props :=
        [(.symbol (.wellKnown .replace),
          .accessor (.host (.embedder "inherited Symbol.replace getter")) .undef false true)] }
  let search ← alloc { proto := some prototype, props := [] }
  let method ← getProp call (.str "cat") (.str "replace")
  call method (.str "cat") [.obj search, .str "x"]

private def render : Val → String
  | .str value => value.toString?.getD "ill-formed string"
  | .num value => Num.toString value
  | _ => "unexpected"

private def renderOutcome {W : World} (computation : M W Val) : String :=
  match computation (initialState W 1 []) with
  | .ok value _ => render value
  | .throw _ _ => "throw"
  | .unknown _ _ => "unknown"
  | .fuel => "fuel"
  | .violated _ => "violated"

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match literalClass state with
  | .ok (text, lastIndex) _ =>
    IO.println (render text)
    IO.println (render lastIndex)
  | _ => throw (IO.userError "literal character class replacement did not complete")
  match scenario state with
  | .ok values _ =>
    let refused :=
      [renderOutcome unsupportedPattern, renderOutcome replacementSubstitution,
        renderOutcome nonAsciiInput, renderOutcome dirtyLastIndex]
    let forwarded :=
      [renderOutcome shadowedSymbolReplace, renderOutcome shadowedExec,
        renderOutcome inheritedReplaceAccessor]
    IO.println (String.intercalate "\n" ((values.map render) ++ refused ++ forwarded))
  | .throw _ _ => throw (IO.userError "RegExp replacement unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "RegExp replacement exhausted fuel")
  | .violated _ => throw (IO.userError "RegExp replacement violated a promise")

end
