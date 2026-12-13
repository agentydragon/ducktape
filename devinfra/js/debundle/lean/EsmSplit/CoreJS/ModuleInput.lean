module

public import EsmSplit.CoreJS.ESTreeName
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

def hexDigit (c : Char) : Option Nat := do
  if c.isDigit then return c.toNat - '0'.toNat
  let lower := c.toLower
  guard ('a' ≤ lower && lower ≤ 'f')
  return lower.toNat - 'a'.toNat + 10

/-- Decode one segment once. Allow module path characters and escaped spaces;
never treat an encoded separator or a second escape as a path boundary. -/
def resourceSegment : List Char → Option (List Char)
  | [] => some []
  | '%' :: hi :: lo :: rest => do
    let c := Char.ofNat ((← hexDigit hi) * 16 + (← hexDigit lo))
    guard (c == ' ' || c.isAlphanum || ['.', '_', '-', '~'].contains c)
    return c :: (← resourceSegment rest)
  | c :: rest => do
    guard (c.isAlphanum || ['.', '_', '-', '~'].contains c)
    return c :: (← resourceSegment rest)

/-- Resource reserved by a relative literal import. Search and fragment distinguish
module instances but share storage. This projection must never be used to rewrite
or lower a request: those operations still require the stricter `resolve`. -/
def dynamicResources (importer request : String) : Except String (List String) := do
  let path := String.ofList (request.toList.takeWhile fun c => c != '?' && c != '#')
  -- URL preprocessing can reveal a relative prefix or a different separator.
  let cleaned := String.ofList (((path.toList.dropWhile (·.toNat ≤ 32)).filter fun c =>
    !['\t', '\n', '\r'].contains c).map fun c => if c == '\\' then '/' else c)
  unless cleaned.startsWith "./" || cleaned.startsWith "../" do return []
  let unsupported := s!"unsupported dynamic import resource alias {repr request}"
  if cleaned != path then throw unsupported
  let parts ← (path.splitOn "/").mapM fun part => do
    let some chars := resourceSegment part.toList | throw unsupported
    if chars.isEmpty then throw unsupported
    return String.ofList chars
  let resolved := EsmSplit.normalizePathFrom importer ("/".intercalate parts)
  if resolved.startsWith "../" then
    -- At a URL root, parent traversal clamps. A longer path could also
    -- re-enter the deployment through an unknown parent directory.
    let [file] := (resolved.splitOn "/").dropWhile (· == "..") | throw unsupported
    return [file]
  return [resolved]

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

def isImportMeta : ESTree.Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- The key read by `import.meta.<key>` when it is known to be absent from the module metadata. -/
def absentImportMetaKey? (absent : List String) : ESTree.Expr → Option String
  | .member { object, property := .identifier p, optional := false } =>
    if isImportMeta object && absent.contains p.name then some p.name else none
  | _ => none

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

end
