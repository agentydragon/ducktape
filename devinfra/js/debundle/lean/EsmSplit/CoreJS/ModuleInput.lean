import EsmSplit.CoreJS.ESTreeName
import EsmSplit.ModulePath

/-! Static module requests in parsed ESTree and emitted glue. -/

namespace CoreJS.ModuleInput

private def fileSegment (s : String) : Bool :=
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

/-- The module location used for concrete lowering. `emptyMap` is an explicit deployment premise:
a native browser resolves module requests without any global or scoped import map entries. -/
structure Location where
  path : String
  emptyMap : Bool := false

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

private def isImportMeta : ESTree.Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- A non-optional `import.meta.<key>` read. -/
def isImportMetaKey (key : String) : ESTree.Expr → Bool
  | .member { object, property := .identifier p, optional := false } => isImportMeta object && p.name == key
  | _ => false

/-- A URL string whose resolution against a module's URL depends at most on that URL's origin: a path-absolute
(`/x`) or scheme-relative (`//host/x`) reference, or one with a scheme followed by `//`. The URL parser strips
only leading C0 controls and spaces, which neither form starts with, and removes tabs and newlines anywhere,
which keeps a leading `/` and cannot make `scheme://` appear. Anything else, including `x`, `./x`, `\\x` and
`http:x` (relative to an `http:` base), does not qualify. -/
def originRelativeUrl (s : String) : Bool :=
  match s.toList with
  | '/' :: _ => true
  | c :: rest =>
    c.isAlpha &&
      match rest.span fun c => c.isAlphanum || ['+', '-', '.'].contains c with
      | (_, ':' :: '/' :: '/' :: _) => true
      | _ => false
  | [] => false

/-- `new URL("<origin-relative URL>", import.meta.url)` with the global `URL`: its value depends on the module's
URL only through the deployment origin (`originRelativeUrl`). -/
def baseIndependentUrl : ESTree.Expr → Bool
  | .new (.identifier { name := "URL", binding := some .global, .. }) #[.expr (.literal l), .expr base] =>
    isImportMetaUrl base && ((ESTreeName.stringLiteral l).toOption.any originRelativeUrl)
  | _ => false

def noAttributes (attributes : Array ESTree.ImportAttribute) : Except String Unit := do
  unless attributes.isEmpty do
    throw "unsupported module attributes"

/-- Discover the provider file independently of how its bindings are imported. -/
def importSource (importer : String) (d : ESTree.ImportDeclaration) : Except String String := do
  noAttributes d.attributes
  resolve importer (← ESTreeName.stringLiteral d.source)

/-- Read a named, default or side-effect-only import. -/
def importDecl (importer : String) (d : ESTree.ImportDeclaration) : Except String Import := do
  let source ← importSource importer d
  let names ←
    d.specifiers.toList.mapM fun
      | .named imported l => return (← ESTreeName.moduleExportName imported, ← ESTreeName.identifier l)
      -- `import d from` imports the exported name `default`.
      | .default l => return ("default", ← ESTreeName.identifier l)
      | .namespace _ => throw "expected a named or default import"
  return { source, names }

end CoreJS.ModuleInput
