module

public import CoreJS.Modules.ModuleInput
public import CoreJS.Syntax.Basic
public import ESTree.ClassSelf
public import ESTree.Map
public import ESTree.Scan
public import SplitPlan.ModulePath
public import SplitPlan.Plan
public import Lean.Data.Json

public section

/-! Assemble each output module as ESTree. The original nodes supply declarations, code and
import attributes; the plan supplies ownership, glue requests and exported binding names. -/

namespace SplitPlan.Emit

open ESTree

private def identifier (name : String) : Identifier :=
  { name }

private def literal (value : String) : Literal :=
  { value := some (.string value) }

private def moduleName (name : String) : ModuleExportName :=
  let initial := fun (c : Char) => c.isAlpha || c == '_' || c == '$'
  if name.toList.head?.any initial && name.toList.all (fun c => initial c || c.isDigit) then
    .identifier (identifier name)
  else .string (literal name)

private def unit (item : ModuleItem) : TopLevel :=
  { span := none, item }

/-- Retained and duplicated requests resolve relative to the file that now imports them. -/
private def request (source : Literal) (fromFile file : String) : Except String Literal := do
  let some (.string original) := source.value | throw "a module request has no string value"
  let target ← rebaseRelativeRequest fromFile file original
  return if target == original then source else literal target

private def importDecl (source : String) (names : List (String × String)) : ModuleItem :=
  .import_ {
    specifiers := names.toArray.map fun (publicName, localName) => .named (moduleName publicName) (identifier localName),
    source := literal source, attributes := #[] }

private def exportList (pairs : List (String × String)) : List ModuleItem :=
  if pairs.isEmpty then []
  else
    [.exportNamed {
      declaration := none, source := none, attributes := #[],
      specifiers := pairs.toArray.map fun (published, localName) =>
        { local_ := .identifier (identifier localName), exported := moduleName published } }]

private def glueImports (exportsByModule : Std.HashMap ModName (List (Name × Name))) (m : PlannedModule) :=
  m.imports.map fun (src, names) =>
    let exports := exportsByModule.getD src []
    importDecl (relativeUrlSpecifier m.name src)
      (names.map fun localName => (exportNameFor exports localName, localName))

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
    (B : UnitSummaries) (P : ModulePlan) (exportsByModule : Std.HashMap ModName (List (Name × Name)))
    (m : PlannedModule)
    (hashbang : Option String) (fromFile : String) : Except String Program := do
  let held := Std.HashSet.ofList m.stmts
  let elsewhere := imports.filter fun (i, _) => !held.contains i
  let mut duplicated := #[]
  unless elsewhere.isEmpty do
    let bodyUses := m.stmts.flatMap fun i => (B.stmt i).eager ++ (B.stmt i).lazy
    let uses := Std.HashSet.ofList (bodyUses ++ m.entryExports.map Prod.snd)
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
private def hashbangOf (source : String) : Option String :=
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
  let exportsByModule : Std.HashMap ModName (List (Name × Name)) :=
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

private def coreIdentifier (name : String) : Except String Identifier := do
  unless printableBinding name do
    throw s!"unsupported CoreJS binding name `{name}`"
  return identifier name

/-- Each `import()` specifier of a unit moved from `origin` to `importer` requests the same module path. -/
private def rebaseImports (origin : Option String) (importer : String) (staticResolve : Bool)
    (ast : TopLevel) : TopLevel :=
  match origin with
  | some origin =>
    if origin == importer then ast
    else
      let entrySpecifier := relativeUrlSpecifier importer origin
      let resolveMetaUrl (span : Option Span) : Expr := .call
        (.member {
          object := .metaProperty (identifier "import") (identifier "meta")
          property := .identifier { name := "resolve", span }
          optional := false })
        #[.expr (.literal (literal entrySpecifier))] false
      { ast with
        item := Id.run <| ESTree.Map.moduleItem {
          expression := fun e =>
            if staticResolve && CoreJS.ModuleInput.isImportMetaUrl e then
              match e with
              | .member { property := .identifier id, .. } => resolveMetaUrl id.span
              | _ => e
            else e
          function := pure, taggedQuasi := pure
          importSpecifier := CoreJS.ModuleInput.rebaseImportSpecifier origin importer } ast.item }
  | none => ast

/-- Each constructed row keeps its authenticated source ordinal. Take the
executable syntax from that row, as a request from `importer` for a unit of the
original module at `origin`, and publish exports from the constructed graph. -/
private def sourceStatement (nodes : Array TopLevel) (origin : Option String) (importer : String)
    (staticResolve : Bool) (id : Nat) :
    Except String TopLevel := do
  let some ast := nodes[id]? | throw s!"source unit {id} is missing"
  let ast := rebaseImports origin importer staticResolve ast
  match ast.item with
  | .exportDefault (.expression _) => return ast
  -- The declaration node has no span of its own; a function or class keeps its print range.
  | .exportNamed { declaration := some d, .. } => return unit (.statement (.declaration d))
  | .exportDefault (.function_ f) => return unit (.statement (.declaration (.function_ f)))
  | .exportDefault (.class_ c) => return unit (.statement (.declaration (.class_ c)))
  | .exportNamed _ => throw s!"source unit {id} has no declaration to emit"
  | _ => return ast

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

/-- `display` spells the bindings of the original module's lexical scope. A
`worker` module was split from that module, so the names it exports to the
others follow `display`; other modules keep their public names. -/
private def coreModule (m : CoreJS.Module) (nodes : Array TopLevel) (origin : Option String)
    (hashbang : Option String) (display : String → String) (worker : String → Bool) (staticResolve : Bool) :
    Except String (Program × List (Nat × Nat)) := do
  let imports ←
    m.imports.mapM fun req => do
        let specs ←
          req.names.mapM fun (published, localName) => do
              if published == CoreJS.ModuleInput.namespaceExport && hostModuleName req.source then
                return ImportSpecifier.namespace (← coreIdentifier (display localName))
              let published := if worker req.source then display published else published
              return ImportSpecifier.named (moduleName published) (← coreIdentifier (display localName))
        return ModuleItem.import_
          { specifiers := specs.toArray, source := literal (CoreJS.ModuleInput.requestSpecifier m.name req.source), attributes := #[] }
  let body ← m.body.mapM fun (id, _) => do
    let statement ← sourceStatement nodes origin m.name staticResolve id
    return { statement with item := displayItem display statement.item }
  let exportList (pairs : List (String × String)) : Except String (List ModuleItem) := do
    if pairs.isEmpty then return []
    let specs ← pairs.mapM fun (published, localName) => do
      let published := if worker m.name then display published else published
      return ({ local_ := .identifier (← coreIdentifier (display localName)), exported := moduleName published } :
        ExportSpecifier)
    return [.exportNamed { declaration := none, source := none, specifiers := specs.toArray, attributes := #[] }]
  -- The expression publishes its own default binding. Keep the constructed
  -- export-table order when named exports appear on either side of it.
  let (before, after) ← if body.any (ESTree.Scan.isDefaultExpression ·.item) then do
    let (before, rest) := m.exports.span (· != ("default", "default"))
    let _ :: after := rest | throw s!"{m.name}: default expression has no default export"
    pure (before, after)
  else pure ([], m.exports)
  let header := (imports ++ (← exportList before)).map unit
  let placed := m.body.zipIdx.map fun ((id, _), k) => (id, header.length + k)
  return ({
    body := (header ++ body ++ (← exportList after).map unit).toArray,
    sourceType := .module, hashbang }, placed)

/-- `corePrograms`, with the body index each module prints each source unit at, as `(unit, index)`. -/
def coreProgramsPlaced (program : CoreJS.Program) (nodes : Array TopLevel) (source : String)
    (origin : Option String) (display : String → String := id) (staticResolve := false) :
    Except String (Files × Std.TreeMap String (List (Nat × Nat))) := do
  let names := program.modules.map (·.name)
  validateModulePaths names
  unless names.Nodup && names.contains program.entry do
    throw "invalid CoreJS output module paths"
  let worker (name : String) := names.contains name && some name != origin
  program.modules.foldlM (init := ({}, {})) fun (files, placed) m => do
    let (ast, units) ←
      coreModule m nodes origin (if m.name == program.entry then hashbangOf source else none) display worker staticResolve
    return (files.insert m.name ast, placed.insert m.name units)

/-- Adapt the constructor's actual CoreJS modules to the existing ESTree
printer. No plan is reconstructed here. With `origin`, every unit comes from the original module at that path,
and a moved unit's `import()` specifiers are rewritten to request the same module paths; otherwise the units keep
their specifiers. `display` spells the bindings of the original module's lexical scope
(`Approaches.Operations.Renames`). -/
def corePrograms (program : CoreJS.Program) (nodes : Array TopLevel) (source : String) (origin : Option String)
    (display : String → String := id) (staticResolve := false) : Except String Files :=
  (·.1) <$> coreProgramsPlaced program nodes source origin display staticResolve

end SplitPlan.Emit

end
