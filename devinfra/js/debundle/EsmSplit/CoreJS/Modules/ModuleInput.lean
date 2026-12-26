module

public import EsmSplit.CoreJS.Host.SharedMeta
public import EsmSplit.CoreJS.Lowering.ESTreeName
public import EsmSplit.ModulePath

@[expose] public section

/-! Static module requests in parsed ESTree and emitted glue. -/

namespace CoreJS.ModuleInput

def fileSegment (s : String) : Bool :=
  !s.isEmpty && s != "." && s != ".." &&
    s.toList.all fun c => c.isAlphanum || ['.', '_', '-', '~'].contains c

/-- A relative module filename suitable for both the filesystem and the URL resolver. -/
def supportedFilename (name : String) : Bool :=
  (name.splitOn "/").all fileSegment

/-- Resolve a local URL request from the importing file's directory. Refuse paths that need
URL decoding, query or fragment semantics, or access outside the supplied module tree. -/
def resolve (importer request : String) : Except String String := do
  unless request.startsWith "./" || request.startsWith "../" do
    throw "expected a relative module request"
  let parts := request.splitOn "/"
  unless parts.getLast?.any fileSegment do
    throw "expected a module filename"
  let mut dir := (importer.splitOn "/").reverse.drop 1
  for part in parts do
    if part == ".." then
      let _ :: parent := dir | throw "import leaves the module tree"
      dir := parent
    else if part != "." then
      unless fileSegment part do
        throw "unsupported module URL segment"
      dir := part :: dir
  return "/".intercalate dir.reverse

/-- Conservative ASCII subset of bare module names. No URL scheme delimiter,
relative path prefix, absolute path, or URL parser whitespace/control. A native
browser with an empty import map cannot resolve such a name. -/
def packageSpecifier (request : String) : Bool :=
  let start := fun (c : Char) => c.toNat < 128 && (c.isAlphanum || c == '@')
  request.toList.head?.any start &&
    request.toList.all (fun c => start c || ['-', '_', '.', '/'].contains c)

/-- The graph name of a module that the host supplies instead of a file, such as a Node builtin: a `node:` or `bun:`
specifier itself, and `host:` before a bare one. The colon keeps these names apart from module paths. -/
def hostModule? (request : String) : Option String :=
  if EsmSplit.hostModuleName request && !request.startsWith "host:" &&
      packageSpecifier ((request.dropWhile (· != ':')).drop 1).toString then some request
  else if packageSpecifier request then some ("host:" ++ request)
  else none

/-- The specifier that requests the host module with this graph name (`hostModule?`). -/
def hostSpecifier? (name : String) : Option String :=
  if !EsmSplit.hostModuleName name then none
  else some (((name.dropPrefix? "host:").map (·.toString)).getD name)

/-- Whether an entry of the host section's `modules` names the module that `request` asks for. An entry that ends in
`/` names every longer specifier that begins with it. -/
def coversHostModule (entry request : String) : Bool :=
  request == entry || (entry.endsWith "/" && request.startsWith entry)

/-- The export of a host module that a namespace import binds. No JavaScript export is meant: a host module's
own string-named `"*"` export is refused. -/
def namespaceExport : Name := "*"

/-- The specifier that requests module `target` from module `importer`. -/
def requestSpecifier (importer target : String) : String :=
  (hostSpecifier? target).getD (EsmSplit.relativeUrlSpecifier importer target)

/-- The module location used for concrete lowering. `emptyMap` is an explicit deployment premise:
a native browser resolves module requests without any global or scoped import map entries. -/
structure Location where
  path : String
  emptyMap : Bool := false
  /-- The deployment promises native, synchronous, total and effect-free `import.meta.resolve`
  for canonical relative requests within its static module tree. -/
  staticResolve : Bool := false

def Location.rejects (location : Location) (request : String) : Bool :=
  location.emptyMap && packageSpecifier request

/-- The string supplied to a literal `import()` expression without import options. -/
def literalImportSpecifier : ESTree.Expr → Option String
  | .importCall (.literal l) none => (ESTreeName.stringLiteral l).toOption
  | _ => none

/-- The module path that a literal `import(request)` without options requests from `importer`, when the request
resolves. -/
def literalImportTarget (importer : String) (e : ESTree.Expr) : Option String := do
  (resolve importer (← literalImportSpecifier e)).toOption

/-- A direct, non-optional `import.meta.resolve` call with one string literal. -/
def literalMetaResolveSpecifier : ESTree.Expr → Option String
  | .call (.member { object := .metaProperty metaName propertyName, property := .identifier method, optional := false })
      #[.expr (.literal literal)] false => do
    guard ((ESTreeName.identifier metaName).toOption == some "import")
    guard ((ESTreeName.identifier propertyName).toOption == some "meta")
    guard ((ESTreeName.identifier method).toOption == some "resolve")
    (ESTreeName.stringLiteral literal).toOption
  | _ => none

/-- Resolve a canonical relative `import.meta.resolve` literal from `path` to a module path.
The static resolver premise excludes import maps, hooks and URL suffixes; requiring the
canonical spelling keeps the checker and the host resolver on the same module-tree path. -/
def resolvedMetaTarget (path : String) (e : ESTree.Expr) : Option String := do
  let request ← literalMetaResolveSpecifier e
  let target ← (resolve path request).toOption
  guard (EsmSplit.relativeUrlSpecifier path target == request)
  return target

/-- The specifier `l` of an `import()` at `origin`, rewritten to request the same module path from `importer`. -/
def rebaseImportSpecifier (origin importer : String) (l : ESTree.Literal) : ESTree.Literal :=
  match literalImportTarget origin (.importCall (.literal l) none) with
  | some target =>
    let request := EsmSplit.relativeUrlSpecifier importer target
    if l.string? == some request then l
    else { key := some ("s:" ++ request), raw := some ("\"" ++ request ++ "\""), value := some (.string request),
           span := l.span }
  | none => l

/-- A non-optional `import.meta.url` read. -/
def isImportMetaUrl : ESTree.Expr → Bool
  | .member { object := .metaProperty meta_ property, property := .identifier url, optional := false } =>
    (ESTreeName.identifier meta_).toOption == some "import" &&
      (ESTreeName.identifier property).toOption == some "meta" &&
      (ESTreeName.identifier url).toOption == some "url"
  | _ => false

def isImportMeta : ESTree.Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- The key read by `import.meta.<key>` when it is known to be absent from the module metadata. -/
def absentImportMetaKey? (shared : List SharedMeta) : ESTree.Expr → Option String
  | .member { object, property := .identifier p, optional := false } =>
    if isImportMeta object && shared.contains (.absentKey p.name) then some p.name else none
  | _ => none

/-- The path loaded by `import.meta.require("/<path>")`. -/
def absoluteRequire? : ESTree.Expr → Option String
  | .call (.member { object, property := .identifier p, optional := false }) #[.expr (.literal l)] false => do
    guard (isImportMeta object && SharedMeta.absoluteRequire.key? == some p.name)
    let path ← (ESTreeName.stringLiteral l).toOption
    guard (path.startsWith "/")
    return path
  | _ => none

/-- The argument of an `import()` without options that requests a module in `shared` wherever it runs: a string, or a
template whose text before the first `${` lies below an entry that ends in `/`. The template substitutes only
variables, so nothing else in the call depends on its module. -/
def hostImport? (shared : List SharedMeta) : ESTree.Expr → Option ESTree.Expr
  | .importCall source none => do
    let covered := fun (accepts : String → Bool) => shared.any fun
      | .hostImport entry => accepts entry
      | _ => false
    match source with
    | .literal l =>
      let request ← (ESTreeName.stringLiteral l).toOption
      guard (covered (coversHostModule · request))
    | .template t =>
      let start ← (← t.quasis[0]?).cooked
      guard (covered fun entry => entry.endsWith "/" && start.startsWith entry)
      guard (t.expressions.all (· matches .identifier _))
    | _ => none
    return source
  | _ => none

/-- Whether `e` is a use of `import.meta` or `import()` that `shared` makes the same in every module. -/
def isSharedMeta (shared : List SharedMeta) (e : ESTree.Expr) : Bool :=
  (absentImportMetaKey? shared e).isSome || (shared.contains .absoluteRequire && (absoluteRequire? e).isSome) ||
    (hostImport? shared e).isSome

def noAttributes (attributes : Array ESTree.ImportAttribute) : Except String Unit := do
  unless attributes.isEmpty do
    throw "unsupported module attributes"

/-- Discover the provider file independently of how its bindings are imported. -/
def importSource (importer : String) (d : ESTree.ImportDeclaration) : Except String String := do
  noAttributes d.attributes
  let request ← ESTreeName.stringLiteral d.source
  if let some host := hostModule? request then return host
  resolve importer request

/-- Read a named, default or side-effect-only import, or a namespace import of a host module. -/
def importDecl (importer : String) (d : ESTree.ImportDeclaration) : Except String Import := do
  let source ← importSource importer d
  let host := EsmSplit.hostModuleName source
  if let (true, #[.namespace l]) := (host, d.specifiers) then
    return { source, names := [(namespaceExport, ← ESTreeName.identifier l)] }
  let names ←
    d.specifiers.toList.mapM fun
      | .named imported l => do
        let imported ← ESTreeName.moduleExportName imported
        if host && imported == namespaceExport then throw "unsupported string export name \"*\" of a host module"
        return (imported, ← ESTreeName.identifier l)
      -- `import d from` imports the exported name `default`.
      | .default l => return ("default", ← ESTreeName.identifier l)
      | .namespace _ => throw "expected a named or default import"
  return { source, names }

end CoreJS.ModuleInput

end
