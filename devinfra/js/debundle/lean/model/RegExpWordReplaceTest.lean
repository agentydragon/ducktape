import EsmSplit.CoreJS.Eval

open CoreJS

private def regexpConstructor : Val := .host "intrinsic.RegExp"

private def replace (pattern flags input replacement : String) : M World.probe (Val × Val) := do
  let regexp ← construct 80 regexpConstructor [.str pattern, .str flags]
  let call := callFn 80
  let method ← getProp call (.str input) (.str "replace")
  let result ← call method (.str input) [regexp, .str replacement]
  let lastIndex ← getProp call regexp (.str "lastIndex")
  pure (result, lastIndex)

private def scenario : M World.probe (List Val) := do
  let first ← replace "\\b(cat|dog)\\b" "gi" "Cat dog cat_ scatter DOG!" "x"
  let second ← replace "\\b(cat)\\b" "i" "cat CAT dog" "fox"
  let third ← replace "\\bcat\\b" "g" "cat CAT cat" "x"
  pure [first.1, first.2, second.1, third.1]

private def dirtyLastIndex : M World.probe Val := do
  let regexp ← construct 80 regexpConstructor [.str "\\bcat\\b", .str "g"]
  let call := callFn 80
  let _ ← setProp call regexp (.str "lastIndex") (.num 1)
  let method ← getProp call (.str "cat cat") (.str "replace")
  call method (.str "cat cat") [regexp, .str "x"]

private def unsupportedPattern : M World.probe Val :=
  construct 80 regexpConstructor [.str "\\bca.\\b", .str "g"]

private def replacementSubstitution : M World.probe Val := do
  let (value, _) ← replace "\\bcat\\b" "g" "cat cat" "$&"
  pure value

private def nonAsciiInput : M World.probe Val := do
  let (value, _) ← replace "\\bcat\\b" "g" "cát cat" "x"
  pure value

private def render : Val → String
  | .str value => value.toString?.getD "ill-formed string"
  | .num value => Num.toString value
  | _ => "unexpected"

private def renderOutcome (computation : M World.probe Val) : String :=
  match computation (initialState World.probe 1 []) with
  | .ok value _ => render value
  | .throw _ _ => "throw"
  | .unknown _ _ => "unknown"
  | .fuel => "fuel"
  | .violated _ => "violated"

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ =>
    let refused :=
      [renderOutcome unsupportedPattern, renderOutcome replacementSubstitution,
        renderOutcome nonAsciiInput, renderOutcome dirtyLastIndex]
    IO.println (String.intercalate "\n" ((values.map render) ++ refused))
  | .throw _ _ => throw (IO.userError "RegExp replacement unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "RegExp replacement exhausted fuel")
  | .violated _ => throw (IO.userError "RegExp replacement violated a promise")
