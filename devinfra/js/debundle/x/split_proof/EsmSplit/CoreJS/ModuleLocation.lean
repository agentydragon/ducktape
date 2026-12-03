import EsmSplit.CoreJS.ModuleInput
import EsmSplit.ESTreeUnits
import EsmSplit.Lower
import EsmSplit.ModulePath
import EsmSplit.Plan

/-! Check the location-dependent inputs of a proposed split in a static-file deployment.
The caller supplies the effective URL and JavaScript source served at each requested path in each
deployment. Absence means that path does not exist. The snapshots cover both the relative targets and
the new output names. The paired decoder separately checks the syntax in the emitted files.

Module loading has other observable effects. In particular a dynamic target can statically import
the entry and acquire its live exports. Matching its URL and source does not establish matching
module records, initialization, namespace values or promise reactions. -/

namespace CoreJS.ModuleLocation


structure Resource where
  effectiveUrl : String
  source : String
  deriving BEq

structure BrowserOptions where
  nativeRecord : Bool := false
  emptyMap : Bool := false

inductive Use where
  | metaUrl
  | metadata
  | rejectedImport (request : String)
  | dynamicImport (request target : String)
  deriving Repr, BEq

/-- Conservative ASCII subset of bare module names. No URL scheme delimiter,
relative path prefix, absolute path, or URL parser whitespace/control. A native
browser with an empty import map cannot resolve such a name. -/
def packageSpecifier (request : String) : Bool :=
  let start := fun (c : Char) => c.toNat < 128 && (c.isAlphanum || c == '@')
  request.toList.head?.any start &&
    request.toList.all (fun c => start c || ['-', '_', '.', '/'].contains c)

private def importMeta : ESTree.Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- Whether a parsed node contains `import()` or `import.meta`, including in nested function bodies. A
`new URL("<origin-relative URL>", import.meta.url)` does not count: it is the same from every module of the
deployment (`ModuleInput.baseIndependentUrl`). -/
partial def dependent (n : ESTree.Node) : Bool :=
  match n with
  | .expr (.importCall ..) => true
  | .expr e =>
    !ModuleInput.baseIndependentUrl e && (importMeta e || n.children.any dependent)
  | _ => n.children.any dependent

/-- Whether a unit that stays at `importer` uses `import()` or `import.meta` in a way concrete lowering does not
resolve there. It resolves each `import("<relative path>")` without options to the module path it requests, and
each non-optional `import.meta.url` read to `importer`'s URL (`FromESTree`'s `location`). -/
partial def unresolved (importer : String) (n : ESTree.Node) : Bool :=
  match n with
  | .expr e =>
    if (ModuleInput.literalImportTarget importer e).isSome || ModuleInput.isImportMetaUrl e ||
        ModuleInput.baseIndependentUrl e then false
    else e matches .importCall .. || importMeta e || n.children.any (unresolved importer)
  | _ => n.children.any (unresolved importer)

/-- Whether a parsed node contains `import.meta` other than in a `ModuleInput.baseIndependentUrl`, including in
nested function bodies. -/
partial def readsImportMeta (n : ESTree.Node) : Bool :=
  match n with
  | .expr e => !ModuleInput.baseIndependentUrl e && (importMeta e || n.children.any readsImportMeta)
  | _ => n.children.any readsImportMeta

/-- A unit at `importer` that uses `import()`, each with a relative string literal and no options, and never
`import.meta`. It can move to another module path: its requests lower to the module paths they resolve to, and
the emitter rewrites each specifier so it resolves to the same path from the new module. -/
def relocatable (importer : String) (n : ESTree.Node) : Bool :=
  dependent n && !readsImportMeta n && !unresolved importer n

/-- URL dependencies present in a parsed node, including nested function bodies. -/
partial def uses (entry : String) (n : ESTree.Node) (options : BrowserOptions := {}) :
    Except String (Array Use) := do
  match n with
  | .expr e =>
    if options.nativeRecord && importMeta e then
      return #[.metadata]
    if !options.nativeRecord then
      if let .member m := e then
        if importMeta m.object then
          unless m.property matches .identifier { name := "url", .. } do
            throw "expected import.meta.url"
          return #[.metaUrl]
    if importMeta e then
      throw "expected import.meta.url"
    if let .importCall source importOptions := e then
      if importOptions.isSome then
        throw "unsupported dynamic import options"
      let .literal l := source | throw "expected a string literal"
      let request ← ESTreeName.stringLiteral l
      if options.emptyMap && packageSpecifier request then
        return #[.rejectedImport request]
      let target ← ModuleInput.resolve entry request
      return #[.dynamicImport request target]
  | _ => pure ()
  let mut out := #[]
  for child in n.children do
    out := out ++ (← uses entry child options)
  return out

private def checkedEntryUses (source : ESTree.Program) (sourceEntry sourceText : String)
    (options : BrowserOptions) : Except String (Nat × Array (Nat × Use)) := do
  EsmSplit.validateModulePaths [sourceEntry]
  unless source.sourceText == some sourceText do
    throw "parsed source differs from original resource"
  let nodes ← ESTreeUnits.checkedNodes source sourceText
  let mut sites := #[]
  for (node, id) in nodes.zipIdx do
    if let some why := Lower.outsideModel node.item then
      throw s!"unit {id}: {why}"
    for use in (← (uses sourceEntry (.ofModuleItem node.item) options).mapError fun why => s!"unit {id}: {why}") do
      sites := sites.push (id, use)
  return (nodes.size, sites)

/-- Discover the literal target paths to collect from the deployment, using the same checked
source, ranges and ordinals as the full location check. -/
def entryUses (source : ESTree.Program) (sourceEntry sourceText : String) (options : BrowserOptions := {}) :
    Except String (Array (Nat × Use)) :=
  Prod.snd <$> checkedEntryUses source sourceEntry sourceText options

/-- Copied providers keep their own paths, bytes and module records. Check the
provider AST against that resource and resolve its sites relative to its path. -/
def providerUses (file : ESTree.Program) (name : String) (resource : Resource) (options : BrowserOptions) :
    Except String (Array (Nat × Use)) := do
  unless !resource.effectiveUrl.isEmpty do
    throw "missing effective provider URL"
  entryUses file name resource.source options

/-- Check every URL-sensitive source ordinal against the placement, equal effective entry URLs,
and the same effective target URL and source for every literal relative dynamic import. The plan
must use fresh output paths. Import maps, custom loaders and context-dependent responses require
a different deployment model. This is a location check, separate from the execution semantics. -/
def check (source : ESTree.Program) (sourceEntry : String) (P : EsmSplit.Plan)
    (before after : String → Option Resource) (options : BrowserOptions := {}) :
    Except String (Array (Nat × Use)) := do
  let names := P.mods.map (·.name)
  EsmSplit.validateModulePaths (sourceEntry :: P.entry :: names)
  unless sourceEntry == P.entry do
    throw "source entry path differs from emitted entry path"
  unless names.Nodup do
    throw "duplicate output path"
  let some entry := P.find P.entry | throw "missing entry placement"
  let some old := before sourceEntry | throw "missing original entry resource"
  let some new := after P.entry | throw "missing emitted entry resource"
  unless !old.effectiveUrl.isEmpty && old.effectiveUrl == new.effectiveUrl do
    throw "effective entry URL changed"
  for name in names do
    if name != P.entry && (before name).isSome then
      throw s!"output path already exists: {name}"
  let (count, sites) ← checkedEntryUses source sourceEntry old.source options
  unless (P.mods.flatMap (·.stmts)).Perm (List.range count) do
    throw "placement must cover every original unit once"
  let retained := Std.HashSet.ofList entry.stmts
  for (id, use) in sites do
    unless retained.contains id do
      throw s!"URL-sensitive unit {id} moved from the entry"
    if let .dynamicImport _ target := use then
      if names.contains target then
        throw s!"dynamic target is an output module: {target}"
      let some resource := before target | throw s!"missing original dynamic target {target}"
      unless !resource.effectiveUrl.isEmpty && after target == some resource do
        throw s!"dynamic target URL or source changed: {target}"
  return sites

end CoreJS.ModuleLocation
