import EsmSplit.CoreJS.Syntax
import EsmSplit.LowerJson
import EsmSplit.ModulePath
import EsmSplit.Plan
import Lean.Data.Json

/-! Assemble each output module as ESTree. The original nodes supply declarations, code and
import attributes; the plan supplies ownership, glue requests and exported binding names. -/

namespace EsmSplit.ESTreeEmit

open Lean (Json toJson)

private def node (kind : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("type", .str kind) :: fields)

private def identifier (name : String) :=
  node "Identifier" [("name", .str name)]

private def literal (value : String) :=
  node "Literal" [("value", .str value)]

private def moduleName (name : String) :=
  let initial := fun (c : Char) => c.isAlpha || c == '_' || c == '$'
  if name.toList.head?.any initial && name.toList.all (fun c => initial c || c.isDigit) then
    identifier name
  else literal name

private def setField (j : Json) (key : String) (v : Json) : Except String Json := do
  return .obj ((← j.getObj?).insert key v)

/-- Retained and duplicated requests resolve relative to the file that now imports them. -/
private def request (decl : Json) (fromFile file : String) : Except String Json := do
  let original ← (← decl.getObjVal? "source").getObjValAs? String "value"
  let target ← rebaseRelativeRequest fromFile file original
  if target == original then
    return decl
  setField decl "source" (literal target)

private def glueImports (exportsByModule : Std.HashMap ModName (List (Name × Name))) (m : Module) :=
  m.imports.map fun (src, names) =>
    let exports := exportsByModule.getD src []
    let specs :=
      names.map fun localName =>
        let publicName := exportNameFor exports localName
        node "ImportSpecifier"
          [("local", identifier localName), ("imported", moduleName publicName)]
    node "ImportDeclaration"
      [("source", literal (relativeUrlSpecifier m.name src)), ("specifiers", toJson specs),
        ("attributes", .arr #[])]

private def glueExports (m : Module) : List Json :=
  if m.exports.isEmpty then []
  else
    let specs :=
      m.exports.map fun (published, localName) =>
        node "ExportSpecifier" [("local", identifier localName), ("exported", moduleName published)]
    [node "ExportNamedDeclaration"
        [("declaration", .null), ("source", .null), ("specifiers", toJson specs),
          ("attributes", .arr #[])]]

private def isRequest (s : Json) : Bool :=
  LowerJson.typ s == "ImportDeclaration" ||
    (LowerJson.typ s == "ExportNamedDeclaration" && !LowerJson.isNull (LowerJson.fld s "source"))

private def moduleProgram (asts : Array Json) (imports : List (Nat × Json)) (B : Bundle) (P : Plan)
    (exportsByModule : Std.HashMap ModName (List (Name × Name))) (m : Module)
    (hashbang : List (String × Json)) (fromFile : String) : Except String Json := do
  let held := Std.HashSet.ofList m.stmts
  let elsewhere := imports.filter fun (i, _) => !held.contains i
  let mut duplicated := #[]
  unless elsewhere.isEmpty do
    let uses := Std.HashSet.ofList (m.stmts.flatMap fun i => (B.stmt i).eager ++ (B.stmt i).lazy)
    for (_, decl) in elsewhere do
      let used :=
        (LowerJson.items (LowerJson.fld decl "specifiers")).filter fun sp =>
          uses.contains (LowerJson.specName (LowerJson.fld sp "local"))
      unless used.isEmpty do
        duplicated :=
          duplicated.push (← request (← setField decl "specifiers" (.arr used)) fromFile m.name)
  let statements ←
    m.stmts.mapM fun i => do
        let some statement := asts[i]? | throw s!"statement {i} is missing from the input AST"
        return statement
  -- Keep original directive strings in the prologue even when the plan adds imports.
  let (directives, rest) :=
    statements.partition fun s =>
      LowerJson.typ s == "ExpressionStatement" && (s.getObjValAs? String "directive").isOk
  let (requests, body) := rest.partition isRequest
  let requests ← requests.mapM (request · fromFile m.name)
  let output :=
    directives ++ requests ++ duplicated.toList ++ glueImports exportsByModule m ++ body ++
      glueExports m
  return node "Program"
      ([("sourceType", .str "module"), ("body", toJson output)] ++
        (if m.name == P.entry then hashbang else []))

def programs (asts : Array Json) (B : Bundle) (P : Plan) (source : String)
    (fromFile : String := "bundle.mjs") : Except String Json := do
  let imports :=
    asts.toList.zipIdx.filterMap fun (s, i) =>
      if LowerJson.typ s == "ImportDeclaration" then some (i, s) else none
  let hashbang :=
    if source.startsWith "#!" then
      [("hashbang",
          Json.str
            (source.takeWhile fun c => !['\n', '\r', '\u2028', '\u2029'].contains c).toString)]
    else []
  validateModulePaths (P.mods.map (·.name))
  let arr := B.toArray
  let exportsByModule : Std.HashMap ModName (List (Name × Name)) :=
    P.mods.foldr (fun m exports => exports.insert m.name (m.namedExportsFrom arr)) ∅
  return Json.mkObj
      (←
        P.mods.mapM fun m => do
            return (m.name, ← moduleProgram asts imports B P exportsByModule m hashbang fromFile))

/-- Binding names that can be emitted in generated import and export specifiers. -/
private def printableBinding (name : String) : Bool :=
  let initial := fun c => ('a' ≤ c && c ≤ 'z') || ('A' ≤ c && c ≤ 'Z') || c == '_' || c == '$'
  let rest := fun c => initial c || ('0' ≤ c && c ≤ '9')
  name.toList.head?.any initial && name.toList.all rest &&
    !["await", "break", "case", "catch", "class", "const", "continue", "debugger", "default",
            "delete", "do", "else", "enum", "export", "extends", "false", "finally", "for",
            "function", "if", "import", "in", "instanceof", "let", "new", "null", "return", "super",
            "switch", "this", "throw", "true", "try", "typeof", "var", "void", "while", "with",
            "yield", "implements", "interface", "package", "private", "protected", "public",
            "static", "eval", "arguments"].contains
        name

private def coreIdentifier (name : String) : Except String Json := do
  unless printableBinding name do
    throw s!"unsupported CoreJS binding name `{name}`"
  return identifier name

/-- Each constructed row keeps its authenticated source ordinal. Take the
executable syntax from that row and publish exports from the constructed graph. -/
private def sourceStatement (nodes : Array Json) (id : Nat) : Except String Json := do
  let some ast := nodes[id]? | throw s!"source unit {id} is missing"
  if LowerJson.isDefaultExpression ast then return ast
  match ← ast.getObjValAs? String "type" with
  | "ExportNamedDeclaration" | "ExportDefaultDeclaration" =>
    let decl ← ast.getObjVal? "declaration"
    unless ["VariableDeclaration", "FunctionDeclaration", "ClassDeclaration"].contains
        (LowerJson.typ decl) do
      throw s!"source unit {id} has no declaration to emit"
    return decl
  | _ => return ast

private def coreModule (m : CoreJS.Module) (nodes : Array Json) (hashbang : List (String × Json)) :
    Except String Json := do
  let imports ←
    m.imports.mapM fun req => do
        let specs ←
          req.names.mapM fun (published, localName) => do
              return node "ImportSpecifier"
                  [("local", ← coreIdentifier localName), ("imported", moduleName published)]
        return node "ImportDeclaration"
            [("source", literal (relativeUrlSpecifier m.name req.source)),
              ("specifiers", toJson specs), ("attributes", .arr #[])]
  let body ← m.body.mapM fun (id, _) => sourceStatement nodes id
  let exportList (pairs : List (String × String)) : Except String (List Json) := do
    if pairs.isEmpty then return []
    let specs ← pairs.mapM fun (published, localName) => do
      return node "ExportSpecifier"
        [("local", ← coreIdentifier localName), ("exported", moduleName published)]
    return [node "ExportNamedDeclaration"
      [("declaration", .null), ("source", .null), ("specifiers", toJson specs),
        ("attributes", .arr #[])]]
  -- The expression publishes its own default binding. Keep the constructed
  -- export-table order when named exports appear on either side of it.
  let (before, after) ← if body.any LowerJson.isDefaultExpression then do
    let (before, rest) := m.exports.span (· != ("default", "default"))
    let _ :: after := rest | throw s!"{m.name}: default expression has no default export"
    pure (before, after)
  else pure ([], m.exports)
  return node "Program"
      ([("sourceType", .str "module"),
        ("body", toJson (imports ++ (← exportList before) ++ body ++ (← exportList after)))] ++
        hashbang)

/-- Adapt the constructor's actual CoreJS modules to the existing ESTree
printer. No plan is reconstructed here. -/
def corePrograms (program : CoreJS.Program) (nodes : Array Json) (source : String) : Except String Json := do
  let names := program.modules.map (·.name)
  validateModulePaths names
  unless names.Nodup && names.contains program.entry do
    throw "invalid CoreJS output module paths"
  let hashbang :=
    if source.startsWith "#!" then
      [("hashbang",
          Json.str
            (source.takeWhile fun c => !['\n', '\r', '\u2028', '\u2029'].contains c).toString)]
    else []
  return Json.mkObj
      (←
        program.modules.mapM fun m => do
            return (m.name, ← coreModule m nodes (if m.name == program.entry then hashbang else [])))

end EsmSplit.ESTreeEmit
