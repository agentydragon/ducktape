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

/-- The module path that a literal `import(request)` without options requests from `importer`, when the request
resolves. -/
def literalImportTarget (importer : String) : ESTree.Expr → Option String
  | .importCall (.literal l) none => do
    let request ← (ESTreeName.stringLiteral l).toOption
    (resolve importer request).toOption
  | _ => none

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
