module

public import EsmSplit.CoreJS.Modules.ModuleInput
public import EsmSplit.ESTreeUnits
public import EsmSplit.Lower
public import EsmSplit.ModulePath
public import EsmSplit.Plan

@[expose] public section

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

def importMeta : ESTree.Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- Whether an assignment target writes a member of `import.meta`, at any depth of a destructuring pattern. -/
partial def targetsImportMeta : ESTree.Pattern → Bool
  | .member m => importMeta m.object
  | .object properties => properties.any fun
    | .property _ value _ => targetsImportMeta value
    | .rest argument => targetsImportMeta argument
  | .array elements => elements.any (·.any targetsImportMeta)
  | .rest argument | .assign argument _ => targetsImportMeta argument
  | _ => false

/-- Every `import.meta` in `n` is the object of a non-optional `import.meta.<key>` read, with `key` among
`url`, `resolve` and `keys`: never an assignment, update or `delete` target. No code can then reach the
metadata object itself to write one of `keys`: the only host functions it is passed to are its own methods.
A write target is a pattern, which `children` turns into a member expression, so writes are refused where the
pattern stands. -/
partial def importMetaSealed (keys : List String) (n : ESTree.Node) : Bool :=
  let rest := n.children.all (importMetaSealed keys)
  match n with
  | .expr (.member m) =>
    if importMeta m.object then
      !m.optional && match m.property with
        | .identifier p => p.name == "url" || p.name == "resolve" || keys.contains p.name
        | _ => false
    else rest
  | .expr (.assign _ left _) => !targetsImportMeta left && rest
  | .expr (.update _ _ (.member m)) | .expr (.unary .delete (.member m)) => !importMeta m.object && rest
  | .expr e => !importMeta e && rest
  | .pattern p => !targetsImportMeta p && rest
  | .stmt (.forIn (.pattern p) ..) | .stmt (.forOf _ (.pattern p) ..) => !targetsImportMeta p && rest
  | _ => rest

/-- Every metadata access in `n` is a direct, nonoptional, read-only
`import.meta.url` read. In particular, the metadata object cannot escape and
code cannot change the URL before a deferred read. -/
partial def importMetaUrlSealed (n : ESTree.Node) : Bool :=
  let rest := n.children.all importMetaUrlSealed
  match n with
  | .expr (.member m) =>
    if importMeta m.object then
      !m.optional && match m.property with
        | .identifier p => p.name == "url"
        | _ => false
    else rest
  | .expr (.assign _ left _) => !targetsImportMeta left && rest
  | .expr (.update _ _ (.member m)) | .expr (.unary .delete (.member m)) => !importMeta m.object && rest
  | .expr e => !importMeta e && rest
  | .pattern p => !targetsImportMeta p && rest
  | .stmt (.forIn (.pattern p) ..) | .stmt (.forOf _ (.pattern p) ..) => !targetsImportMeta p && rest
  | _ => rest

/-- `shared`, without the uses of `import.meta` if some code of the module made of `nodes` could write one of their
keys on the metadata object (`importMetaSealed`). -/
def sealedMeta (shared : List SharedMeta) (nodes : Array ESTree.TopLevel) : List SharedMeta :=
  if nodes.all (importMetaSealed (shared.filterMap (·.key?)) ∘ ESTree.Node.ofModuleItem ∘ (·.item)) then shared
  else shared.filter (·.key?.isNone)

/-- The location of the module `path` made of `nodes`. The static resolver contract applies to it only if no code
in it can change what `import.meta.url` reads (`importMetaSealed`). Reads of a key in `shared` are harmless: the
host promises that they have no effect and that the runtime owns the function they return. -/
def ofModule (shared : List SharedMeta) (path : String) (emptyMap staticResolve : Bool) (nodes : Array ESTree.TopLevel) :
    ModuleInput.Location :=
  { path, emptyMap
    staticResolve := staticResolve && nodes.all (importMetaSealed (shared.filterMap (·.key?)) ∘ ESTree.Node.ofModuleItem ∘ (·.item)) }

/-- Whether a parsed node contains `import()` or `import.meta` outside the uses that `shared` lists.
By default this includes function bodies. Set `includeFunctionBodies := false` to inspect eager uses. -/
partial def dependent (shared : List SharedMeta) (n : ESTree.Node) (includeFunctionBodies := true) : Bool :=
  let below := fun c => dependent shared c includeFunctionBodies
  match n with
  | .expr (.function_ _) | .expr (.arrow _) | .stmt (.declaration (.function_ _)) =>
    includeFunctionBodies && n.children.any below
  | .expr (.importCall ..) => true
  | .expr e =>
    !ModuleInput.isSharedMeta shared e && (importMeta e || n.children.any below)
  | _ => n.children.any below

/-- Whether concrete lowering cannot resolve a location use. It resolves option-free relative literal
requests against `location.path`, classifies bare requests the browser's empty import map rejects, and
lowers non-optional `import.meta.url` reads to the module's URL. With `stopAtUnresolvedLiterals := true`,
any unresolved option-free literal request is deferred to its `import()` call. -/
partial def unresolved (shared : List SharedMeta) (location : ModuleInput.Location) (n : ESTree.Node)
    (stopAtUnresolvedLiterals := false) : Bool :=
  match n with
  | .expr e =>
    if (ModuleInput.literalImportTarget location.path e).isSome ||
        (ModuleInput.literalImportSpecifier e).any location.rejects ||
        ModuleInput.isImportMetaUrl e ||
        (location.staticResolve && (ModuleInput.resolvedMetaTarget location.path e).isSome) ||
        (stopAtUnresolvedLiterals && (ModuleInput.literalImportSpecifier e).isSome) ||
        ModuleInput.isSharedMeta shared e then false
    else e matches .importCall .. || importMeta e || n.children.any (fun c => unresolved shared location c stopAtUnresolvedLiterals)
  | _ => n.children.any (fun c => unresolved shared location c stopAtUnresolvedLiterals)

/-- Whether a parsed node contains `import.meta` outside the uses that `shared` lists, including in nested functions. -/
partial def readsImportMeta (shared : List SharedMeta) (n : ESTree.Node) : Bool :=
  match n with
  | .expr e =>
    !ModuleInput.isSharedMeta shared e && (importMeta e || n.children.any (readsImportMeta shared))
  | _ => n.children.any (readsImportMeta shared)

/-- A unit whose location-sensitive uses are all literal `import()` requests without options. It can move
when the emitter can rebase each request to the same path, or the browser's empty import map guarantees its
rejection from any referrer. -/
def relocatable (shared : List SharedMeta) (location : ModuleInput.Location) (n : ESTree.Node) : Bool :=
  dependent shared n &&
    (!readsImportMeta shared n || (location.staticResolve && importMetaUrlSealed n)) &&
    !unresolved shared location n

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
      if options.emptyMap && ModuleInput.packageSpecifier request then
        return #[.rejectedImport request]
      let target ← ModuleInput.resolve entry request
      return #[.dynamicImport request target]
  | _ => pure ()
  let mut out := #[]
  for child in n.children do
    out := out ++ (← uses entry child options)
  return out

def checkedEntryUses (source : ESTree.Program) (sourceEntry sourceText : String)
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
def check (source : ESTree.Program) (sourceEntry : String) (P : EsmSplit.ModulePlan)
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

end
