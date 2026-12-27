module

public import CoreJS.Modules.ModuleInput
public import CoreJS.Syntax.Basic
public import Checker.Graph.Identity
public import ESTree.Scan
import ESTree.Map
import SplitPlan.Emit
import SplitPlan.ModulePath

public section

open ESTree SplitPlan SplitPlan.Emit

namespace Debundle.Checker.GraphEmit

/-- A source unit's location after the printer has inserted module headers. -/
structure PrintedUnit where
  unit : GraphUnitId
  bodyIndex : Nat
  deriving Repr, BEq, DecidableEq

/-- A binding collected from one source unit at its printed module position. -/
structure CollectionSite where
  position : Nat
  unit : GraphUnitId
  binding : String
  deriving Repr, BEq, DecidableEq

def PrintedUnit.collectionSite (printed : PrintedUnit) (binding : String) : CollectionSite :=
  { position := printed.bodyIndex, unit := printed.unit, binding }

private def coreIdentifier (name : String) : Except String Identifier := do
  unless SplitPlan.Emit.printableBinding name do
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

/-- `display` spells the bindings of the original module's lexical scope. A
`worker` module was split from that module, so the names it exports to the
others follow `display`; other modules keep their public names. -/
private def coreModule (m : CoreJS.Module) (nodes : Array TopLevel) (origin : Option String)
    (hashbang : Option String) (display : String → String) (worker : String → Bool) (staticResolve : Bool) :
    Except String (Program × List PrintedUnit) := do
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
    return { statement with item := SplitPlan.Emit.displayItem display statement.item }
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
  let placed := m.body.zipIdx.map fun ((id, _), k) =>
    { unit := GraphUnitId.ofNat id, bodyIndex := header.length + k }
  return ({
    body := (header ++ body ++ (← exportList after).map unit).toArray,
    sourceType := .module, hashbang }, placed)

/-- `corePrograms`, with the body index each module prints each source unit at, as `(unit, index)`. -/
def coreProgramsPlaced (program : CoreJS.Program) (nodes : Array TopLevel) (source : String)
    (origin : Option String) (display : String → String := id) (staticResolve := false) :
    Except String (Files × Std.TreeMap String (List PrintedUnit)) := do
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
and a moved unit's `import()` specifiers are rewritten to request the same module paths; otherwise the units keep their
specifiers. `display` spells the bindings of the original module's lexical scope. -/
def corePrograms (program : CoreJS.Program) (nodes : Array TopLevel) (source : String) (origin : Option String)
    (display : String → String := id) (staticResolve := false) : Except String Files :=
  (·.1) <$> coreProgramsPlaced program nodes source origin display staticResolve

end Debundle.Checker.GraphEmit

end
