module

public import CoreJS.Modules.ModuleInput
public import CoreJS.Modules.ModuleLocation
public import ESTree.Units
public import SplitPlan.ModulePath

public section

open SplitPlan

namespace Debundle.Checker

open CoreJS

structure GraphModule where
  name : String
  ast : ESTree.Program
  source : String
  nodes : Array ESTree.TopLevel
  writtenImports : Option (List String) := none
  constructorOffsets : Option (Array Nat) := none

@[expose]
def GraphModule.fromAST (name : String) (ast : ESTree.Program)
    (writtenImports : Option (List String) := none) (constructorOffsets : Option (Array Nat) := none) :
    Except String GraphModule := do
  let some source := ast.sourceText | throw "missing source text"
  return { name, ast, source, nodes := ← ESTree.Units.checkedNodes ast source, writtenImports, constructorOffsets }

/-- A requested module is a local JavaScript file, or one the host supplies (`ModuleInput.hostModule?`). -/
def checkDependency (name : String) : Except String Unit := do
  if SplitPlan.hostModuleName name then return
  SplitPlan.validateModulePaths [name]
  unless name.endsWith ".mjs" || name.endsWith ".js" do
    throw s!"expected a local .mjs or .js dependency: {name}"

/-- Resolve only ordinary static requests from the parsed source, with the same
URL rules the linker will use. The host must load the source and emitted files
as ES modules. Reject unsupported paths before opening them. -/
def GraphModule.dependencies (file : GraphModule) : Except String (List String) := do
  let mut deps := #[]
  for node in file.nodes do
    match node.item with
    | .import_ d =>
      let req ← ModuleInput.importDecl file.name d
      checkDependency req.source
      deps := deps.push req.source
    | .exportAll _ => throw "unsupported re-export from another module"
    | .exportNamed d =>
      if d.source.isSome then throw "unsupported re-export from another module"
    | _ => pure ()
  return deps.toList

private def hexDigit (b : UInt8) : Except String UInt8 :=
  if 48 ≤ b && b ≤ 57 then .ok (b - 48)
  else if 65 ≤ b && b ≤ 70 then .ok (b - 55)
  else if 97 ≤ b && b ≤ 102 then .ok (b - 87)
  else .error "invalid percent escape in local import() path"

/-- Decode once, after separating the URL suffix. Encoded separators cannot
be interpreted as path components in a local file URL. -/
private def decodePath : List UInt8 → ByteArray → Except String String
  | [], bytes => do
    let some path := String.fromUTF8? bytes | throw "invalid UTF-8 in local import() path"
    return path
  | 37 :: hi :: lo :: rest, bytes => do
    let b := (← hexDigit hi) * 16 + (← hexDigit lo)
    if b == 0 || b == 47 || b == 92 then throw "unsupported encoded separator or NUL in local import() path"
    decodePath rest (bytes.push b)
  | 37 :: _, _ => .error "incomplete percent escape in local import() path"
  | 0 :: _, _ => .error "NUL in local import() path"
  | b :: rest, bytes => decodePath rest (bytes.push b)

/-- A local file URL can load an output file just like an absolute path.
Extract only the path for reservation; leave the actual specifier and the
module cache key alone. A nonlocal authority is not a local path. -/
private def localFilePath? (request : String) : Option String := do
  let text := String.ofList (((request.toList.dropWhile (·.toNat ≤ 32)).filter
    fun c => c != '\t' && c != '\n' && c != '\r').map fun c => if c == '\\' then '/' else c)
  -- A request beginning with // inherits the file: scheme from a file importer.
  let explicitFile := (text.take 5).toString.toLower == "file:"
  guard (explicitFile || text.startsWith "//")
  let path := if explicitFile then (text.drop 5).toString else text
  -- Node parses an explicit scheme as a URL without an importer:
  -- file:lazy.mjs and file:./lazy.mjs both resolve to file:///lazy.mjs.
  unless path.startsWith "/" do return "/" ++ path
  let some rest := path.dropPrefix? "//" | return path
  let authority := (rest.takeWhile (· != '/')).toString
  let host ← (decodePath authority.toUTF8.data.toList ByteArray.empty).toOption
  guard (host.isEmpty || host.toLower == "localhost")
  return "/" ++ ((rest.drop authority.length).dropWhile (· == '/')).toString

/-- Physical reservation only, never a module cache key or a replacement
specifier. For relative file URLs, discard raw trailing URL whitespace
before decoding (a final %20 is part of the filename). Resolve dot segments
before collapsing repeated filesystem separators: an empty URL segment
can itself be the component removed by "..". -/
def dynamicResource (importer request : String) : Except String String := do
  let chars := (request.toList.reverse.dropWhile (·.toNat ≤ 32)).reverse
  let path := String.ofList (((chars.takeWhile fun c => c != '?' && c != '#').filter
    fun c => c != '\t' && c != '\n' && c != '\r').map fun c => if c == '\\' then '/' else c)
  let decoded ← decodePath path.toUTF8.data.toList ByteArray.empty
  let rooted := importer.startsWith "/"
  let mut dir := if decoded.startsWith "/" then [] else (importer.splitOn "/").reverse.drop 1
  for part in decoded.splitOn "/" do
    if part == ".." then
      match dir with
      | [] => unless rooted do dir := [".."]
      | ".." :: _ => dir := ".." :: dir
      | _ :: parent => dir := parent
    else if part != "." then
      dir := part :: dir
  let path := "/".intercalate (dir.reverse.filter (!·.isEmpty))
  return if rooted then "/" ++ path else path

structure ReservedResource where
  target : String
  usedBaseUrl : Bool

/-- Resolve against the served importer before testing graph membership: `..` can
leave the graph and a later segment can enter it again. -/
def reservedResource? (baseUrl : Option String) (importer request : String) : Except String (Option ReservedResource) := do
  let request := (localFilePath? request).getD request
  let relative := request.startsWith "./" || request.startsWith "../"
  let some root := baseUrl |
    if relative then return some ⟨← dynamicResource importer request, false⟩ else return none
  unless relative || (request.startsWith "/" && !request.startsWith "//") do return none
  let some target := underBaseUrl? baseUrl (← dynamicResource (root ++ importer) request) | return none
  -- Ordinary relative imports reserve the same file even without the served root.
  return some ⟨target, !relative || (dynamicResource importer request).toOption != some target⟩

/-- Reserve literal resources even for pinned requests the
static linker cannot resolve. -/
private partial def literalDynamicTargets (baseUrl : Option String) (importer : String) (n : ESTree.Node) :
    Except String (List ReservedResource) := do
  let request ← match n with
    | .expr (.importCall (.literal l) _) => some <$> ESTreeName.stringLiteral l
    | .expr e => pure (ModuleInput.absoluteRequire? e)
    | _ => pure none
  let own := (← request.bindM (reservedResource? baseUrl importer)).toList
  return own ++ (← n.children.toList.flatMapM (literalDynamicTargets baseUrl importer))

/-- Whether any original unit uses `import()` or `import.meta`, and the targets of
its string-literal `import()` requests (`reservedResource?`). -/
structure LocationUses where
  dependent : Bool := false
  targets : List ReservedResource := []

/-- `files` pairs each original module path with its units. -/
def LocationUses.scan (baseUrl : Option String) (files : List (String × Array ESTree.TopLevel)) : Except String LocationUses := do
  let scanning := files.map fun (name, nodes) => Task.spawn fun _ => (do
    let mut uses : LocationUses := {}
    for node in nodes do
      let node := ESTree.Node.ofModuleItem node.item
      if ModuleLocation.dependent [] node then
        uses := { dependent := true, targets := uses.targets ++ (← (literalDynamicTargets baseUrl name node).mapError
          fun why => s!"{name}: {why}") }
    return uses : Except String LocationUses)
  let found ← scanning.mapM Task.get
  return { dependent := found.any (·.dependent), targets := found.flatMap (·.targets) }

/-- `existing` lists the requested targets that already exist next to the
input. An input that uses `import()` or `import.meta` may request them at run
time, so it refuses those targets and the targets of its literal requests. -/
def LocationUses.checkTarget (uses : LocationUses) (existing : List String) (target : String) :
    Except String Unit := do
  if uses.dependent && existing.contains target then
    throw s!"the operation target `{target}` already exists beside the input, and a dynamic request may load it"
  if uses.targets.any (·.target == target) then
    throw s!"the operation target `{target}` is requested by import()"

end Debundle.Checker

end
