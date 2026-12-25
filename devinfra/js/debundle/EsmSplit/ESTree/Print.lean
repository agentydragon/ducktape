module

public import EsmSplit.ESTree.OutputCheck

public section

/-! Print the modules constructed by Operations. The plan supplies the import and export glue.
Original statement and declarator ranges supply the executable syntax, including the exact text of callables. -/

namespace ESTree.Print

open OutputCheck (Original)

private def stringLiteral (literal : Literal) : Except String String := do
  let some value := literal.string? | throw "expected a string module name"
  return (Lean.Json.str value).compress

private def moduleName : ModuleExportName → Except String String
  | .identifier id => pure id.name
  | .string literal => stringLiteral literal

private def alias (name spelling : String) : String :=
  if name == spelling then name else s!"{name} as {spelling}"

private def importDeclaration (d : ImportDeclaration) : Except String String := do
  unless d.attributes.isEmpty do throw "unexpected attributes on a generated import"
  let source ← stringLiteral d.source
  if d.specifiers.isEmpty then return s!"import {source};"
  if let #[.namespace id] := d.specifiers then return s!"import * as {id.name} from {source};"
  let specifiers ← d.specifiers.toList.mapM fun
    | .named name id => return alias (← moduleName name) id.name
    | _ => throw "expected a generated named import"
  return "import {" ++ String.intercalate ", " specifiers ++ "} from " ++ source ++ ";"

private def exportList (d : ExportNamedDeclaration) : Except String String := do
  unless d.declaration.isNone && d.source.isNone && d.attributes.isEmpty do
    throw "expected a generated export list"
  let specifiers ← d.specifiers.toList.mapM fun spec =>
    return alias (← moduleName spec.local_) (← moduleName spec.exported)
  return "export {" ++ String.intercalate ", " specifiers ++ "};"

private def slice (original : Original) (range : Option Span) (node : Node) : Except String String := do
  let some span := range | throw s!"missing source range for {node.type}"
  original.renderSlice span node

private def declaration (original : Original) (d : VariableDeclaration) : Except String String := do
  let declarators ← d.declarations.toList.mapM fun decl => slice original decl.span (.declarator decl)
  return s!"{d.kind.toString} " ++ String.intercalate ", " declarators ++ ";"

/-- The body of a control statement can end with an expression separated from the next row by ASI.
Terminate that expression explicitly when using its slice in a new context. -/
private partial def needsTerminator : Stmt → Bool
  | .if_ _ consequent alternate => needsTerminator (alternate.getD consequent)
  | .while_ _ body | .for_ _ _ _ body | .forIn _ _ body | .forOf _ _ _ body | .labeled _ body =>
    needsTerminator body
  | .expression .. | .declaration (.variable _) | .throw _ | .return_ _ | .break_ _ |
      .continue_ _ | .debugger | .doWhile .. => true
  | _ => false

private def terminate (text : String) : String :=
  if text.endsWith ";" then text else text ++ ";"

private def statement (original : Original) (range : Option Span) (stmt : Stmt) : Except String String := do
  match stmt with
  | .declaration (.variable d) => declaration original d
  | .declaration (.function_ f) => slice original f.span (.stmt stmt)
  | .declaration (.class_ c) => slice original c.span (.stmt stmt)
  | .expression (.literal literal) none => do
    let text ← slice original range (.stmt stmt)
    if literal.string?.isSome || literal.key.any (·.startsWith "s16:") then
      -- Parentheses keep a string expression from becoming a directive in its destination.
      let expression := if text.endsWith ";" then (text.dropEnd 1).toString else text
      return "(" ++ expression ++ ");"
    return terminate text
  | _ =>
    let text ← slice original range (.stmt stmt)
    return if needsTerminator stmt then terminate text else text

private def printItem (original : Original) (top : TopLevel) : Except String String :=
  match top.item with
  | .import_ d => importDeclaration d
  | .exportNamed d => exportList d
  | .statement stmt => statement original top.span stmt
  | .exportDefault (.expression _) =>
    terminate <$> slice original top.span (.ofModuleItem top.item)
  | _ => throw s!"unexpected module item {(Node.ofModuleItem top.item).type}"

/-- An authored spec comment as `//` lines, each ending in a newline. Every
line terminator starts a new line, so no text can end a comment early; `*/`
needs no escape in a line comment. Trailing whitespace on each line and trailing
blank lines (a YAML `|` scalar's final newline) are dropped; an interior blank
line prints as a bare `//`. -/
def commentBlock (text : String) : String :=
  let unified := ["\r", "\u2028", "\u2029"].foldl (fun acc t => acc.replace t "\n") (text.replace "\r\n" "\n")
  String.join (((unified.splitOn "\n").reverse.dropWhile (·.trimAscii.isEmpty)).reverse.map fun line =>
    let line := line.trimAsciiEnd.toString
    (if line.isEmpty then "//" else "// " ++ line) ++ "\n")

/-- Print one planned module against its source. Every output must still pass the staged-output verifier.
`leading` places text before the body item at each index; the verifier rereads it with
`OutputCheck.checkLeading`. -/
def program (original : Original) (program : Program) (leading : Array (Nat × String) := #[]) :
    Except String String := do
  unless program.sourceType == .module do throw "expected a module program"
  let body ← program.body.toList.mapM (printItem original)
  let header := program.hashbang.elim "" (· ++ "\n")
  let before (i : Nat) := String.join ((leading.toList.filter (·.1 == i)).map (·.2))
  return header ++ String.join (body.zipIdx.map fun (item, i) => before i ++ item ++ "\n")

end ESTree.Print

end
