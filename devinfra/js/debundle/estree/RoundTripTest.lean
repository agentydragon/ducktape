module

public import ESTree.Decode
public import ESTree.Encode
public import ESTree.Node
public import Lean.Data.Json

public section

/-! Decode each annotated Program and print the result: `same` when encoding the tree gives back the input JSON and
`Node.children` lists the nodes of each JSON object in its field order, `differs` otherwise, or the decoder's error. -/

open Lean (Json)
open ESTree (Node)

/-- The node objects directly below a JSON value, in field order, through arrays. -/
partial def jsonChildren : Json → Array Json
  | .obj kvs =>
    kvs.foldl (init := #[]) fun acc _ v =>
      match v with
      | .obj _ => if (v.getObjVal? "type").isOk then acc.push v else acc
      | .arr items => acc ++ items.flatMap fun i => if (i.getObjVal? "type").isOk then #[i] else #[]
      | _ => acc
  | _ => #[]

partial def agree (j : Json) (n : Node) : Bool :=
  let js := jsonChildren j
  let ns := n.children
  (j.getObjVal? "type").toOption == some (.str n.type) && js.size == ns.size && (js.zip ns).all fun (j, n) => agree j n

private def expectDecodeError (expected : String) (result : Except String α) : IO Unit := do
  match result with
  | .error actual => unless actual == expected do
      throw (IO.userError s!"expected decoder error {expected}, got {actual}")
  | .ok _ => throw (IO.userError s!"expected decoder error {expected}, got success")

private def checkLiteralKeys : IO Unit := do
  let node (key : String) := Json.mkObj [("type", .str "Literal"), ("lit", .str key)]
  for key in ["b:1", "n:01", "n:NaN", "bi:-1", "r:abc", "r:x/gg", "s16:fffd", "s16:d800,110000",
      "s16:d800,dc00", "s16:d800,", "other:1"] do
    if ESTree.Decode.literal (node key) matches .ok _ then
      throw (IO.userError s!"accepted malformed literal key {key}")
  for key in ["s16:d800,1f600", "s:s16:d800", "r:[/]/gi", "bi:9007199254740993", "n:Infinity"] do
    let .ok lit := ESTree.Decode.literal (node key) | throw (IO.userError s!"rejected literal key {key}")
    unless ESTree.Encode.literal lit == node key do throw (IO.userError s!"lost literal key {key}")

def main (args : List String) : IO Unit := do
  checkLiteralKeys
  let identifier := Json.mkObj [("type", .str "Identifier")]
  let expression := Json.mkObj [("type", .str "ExpressionStatement"), ("expression", identifier)]
  let malformedProgram := Json.mkObj [
    ("type", .str "Program"), ("sourceType", .str "module"), ("body", .arr #[expression])]
  let error := ".body[0].expression: Identifier: missing field \"name\""
  expectDecodeError error (ESTree.Decode.program malformedProgram)
  expectDecodeError ("fixture.mjs: " ++ error)
    (ESTree.Decode.files <| Json.mkObj [("fixture.mjs", malformedProgram)])
  expectDecodeError "Identifier: not a statement" (ESTree.Decode.topLevel identifier)

  for path in args do
    let json ← IO.ofExcept (Json.parse (← IO.FS.readFile path))
    match ESTree.Decode.program json with
    | .ok program =>
      let encoded := ESTree.Encode.program program == json
      let units := (json.getObjValAs? (Array Json) "body").toOption.getD #[]
      let walked := units.size == program.body.size &&
        (units.zip program.body).all fun (j, t) => agree j (Node.ofModuleItem t.item)
      IO.println (if encoded && walked then "same" else s!"differs encoded={encoded} walked={walked}")
    | .error e => IO.println s!"error {e}"

end
