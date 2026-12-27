module

public import ESTree.ClassSelf
public import ESTree.Map
public import SplitPlan.ModulePath
public import SplitPlan.Plan
public import Lean.Data.Json

public section

/-! Assemble each output module as ESTree. The original nodes supply declarations, code and
import attributes; the plan supplies ownership, glue requests and exported binding names. -/

namespace SplitPlan.Emit

open ESTree

def identifier (name : String) : Identifier :=
  { name }

def literal (value : String) : Literal :=
  { value := some (.string value) }

def moduleName (name : String) : ModuleExportName :=
  let initial := fun (c : Char) => c.isAlpha || c == '_' || c == '$'
  if name.toList.head?.any initial && name.toList.all (fun c => initial c || c.isDigit) then
    .identifier (identifier name)
  else .string (literal name)

def unit (item : ModuleItem) : TopLevel :=
  { span := none, item }

/-- Retained and duplicated requests resolve relative to the file that now imports them. -/
private def request (source : Literal) (fromFile file : String) : Except String Literal := do
  let some (.string original) := source.value | throw "a module request has no string value"
  let target ← rebaseRelativeRequest fromFile file original
  return if target == original then source else literal target

private def importDecl (source : String) (names : List ESTree.ImportBinding) : ModuleItem :=
  .import_ {
    specifiers := names.toArray.map fun binding =>
      .named (moduleName binding.imported) (identifier binding.localName),
    source := literal source, attributes := #[] }

private def exportList (pairs : List ESTree.ExportBinding) : List ModuleItem :=
  if pairs.isEmpty then []
  else
    [.exportNamed {
      declaration := none, source := none, attributes := #[],
      specifiers := pairs.toArray.map fun binding =>
        { local_ := .identifier (identifier binding.localName), exported := moduleName binding.publicName } }]

private def glueImports (exportsByModule : Std.HashMap ModName (List ESTree.ExportBinding)) (m : PlannedModule) :=
  m.imports.map fun (src, names) =>
    let exports := exportsByModule.getD src []
    importDecl (relativeUrlSpecifier m.name src)
      (names.map fun localName =>
        { imported := exportNameFor exports localName, localName := localName })

/-- A unit that requests another module: an import or a re-export. -/
private def requestOf? : ModuleItem → Option Literal
  | .import_ d => some d.source
  | .exportNamed { source := some s, .. } => some s
  | _ => none

private def rebase (fromFile file : String) (item : ModuleItem) : Except String ModuleItem :=
  match item with
  | .import_ d => return .import_ { d with source := ← request d.source fromFile file }
  | .exportNamed e@{ source := some s, .. } => return .exportNamed { e with source := some (← request s fromFile file) }
  | _ => pure item

private def moduleProgram (asts : Array TopLevel) (imports : List (Nat × Option Span × ImportDeclaration))
    (B : UnitSummaries) (P : ModulePlan) (exportsByModule : Std.HashMap ModName (List ESTree.ExportBinding))
    (m : PlannedModule)
    (hashbang : Option String) (fromFile : String) : Except String Program := do
  let held := Std.HashSet.ofList m.stmts
  let elsewhere := imports.filter fun (i, _) => !held.contains i
  let mut duplicated := #[]
  unless elsewhere.isEmpty do
    let bodyUses := m.stmts.flatMap fun i => (B.stmt i).eager ++ (B.stmt i).lazy
    let uses := Std.HashSet.ofList (bodyUses ++ m.entryExports.map (·.localName))
    for (_, span, decl) in elsewhere do
      let used :=
        decl.specifiers.filter fun
          | .default l | .namespace l | .named _ l => uses.contains l.name
      unless used.isEmpty do
        duplicated := duplicated.push { span, item := ← rebase fromFile m.name (.import_ { decl with specifiers := used }) }
  let statements ←
    m.stmts.mapM fun i => do
        let some statement := asts[i]? | throw s!"statement {i} is missing from the input AST"
        return statement
  -- Keep original directive strings in the prologue even when the plan adds imports.
  let (directives, rest) :=
    statements.partition fun s => s.item matches .statement (.expression _ (some _))
  let (requests, body) := rest.partition fun s => (requestOf? s.item).isSome
  let requests ← requests.mapM fun s => return { s with item := ← rebase fromFile m.name s.item }
  let output :=
    directives ++ requests ++ duplicated.toList ++ (glueImports exportsByModule m).map unit ++ body ++
      (exportList (m.exports ++ m.entryExports)).map unit
  return { body := output.toArray, sourceType := .module, hashbang := if m.name == P.entry then hashbang else none }

/-- The `#!` line of a module source. -/
def hashbangOf (source : String) : Option String :=
  if source.startsWith "#!" then
    some (source.takeWhile fun c => !['\n', '\r', '\u2028', '\u2029'].contains c).toString
  else none

def programs (asts : Array TopLevel) (B : UnitSummaries) (P : ModulePlan) (source : String)
    (fromFile : String := "bundle.mjs") : Except String Files := do
  let imports :=
    asts.toList.zipIdx.filterMap fun (s, i) =>
      match s.item with
      | .import_ d => some (i, s.span, d)
      | _ => none
  validateModulePaths (P.mods.map (·.name))
  let arr := B.toArray
  let exportsByModule : Std.HashMap ModName (List ESTree.ExportBinding) :=
    P.mods.foldr (fun m exports => exports.insert m.name (m.namedExportsFrom arr)) ∅
  P.mods.foldlM (init := {}) fun files m => do
    return files.insert m.name (← moduleProgram asts imports B P exportsByModule m (hashbangOf source) fromFile)

/-- Binding names that can be emitted in generated import and export specifiers, and
that a rename may give: an ASCII `IdentifierName` that strict module code does not reserve. -/
def printableBinding (name : String) : Bool :=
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

@[expose] def displayIdentifier (display : String → String) (classSelf : Option ClassSelf.Binding)
    (id : Identifier) : Identifier :=
  if id.binding == some .module || ClassSelf.references classSelf id then
    { id with name := display id.name }
  else id

/-- A capture list contains spellings, including those of enclosing
locals. Only respell a capture backed by a reference to the displayed
binding. A reference in a nested closure also captures it for its parents. -/
private partial def capturesBinding (rename : Identifier → Identifier) (name : String) (node : Node) : Bool :=
  match node with
  | .identifier id => !id.declares && id.name == name && (rename id).name != name
  | _ => node.children.any (capturesBinding rename name)

/-- Map identifiers and capture lists together, both when displaying a unit and
when restoring it. Inspect references before rewriting the function's children. -/
def mapBindings (spell : String → String) (rename : Identifier → Identifier) (item : ModuleItem) : ModuleItem :=
  let capture (f : Function) (name : String) :=
    let shown := spell name
    if shown != name && capturesBinding rename name (.expr (.function_ f)) then shown else name
  Id.run <| ESTree.Map.moduleItem {
    function := fun f => pure { f with opaqueCaptures := f.opaqueCaptures.map (·.map (capture f)) }
    taggedQuasi := pure
    identifier := rename } item

/-- Spell the module-scope bindings of a unit through `display`, with a class declaration's references to
itself (`ESTree.ClassSelf`). -/
def displayItem (display : String → String) (item : ModuleItem) : ModuleItem :=
  mapBindings display (displayIdentifier display (ClassSelf.ofItem item)) item

end SplitPlan.Emit

end
