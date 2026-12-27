module

public import Checker.Spec.Decode
import Lean.Data.Json

public section

/-! Load authored module files by their configured chunk roots. The returned
order is deterministic: by chunk, then by module path. -/
namespace Debundle.Checker.AuthoredSpec

structure TreeModule where
  chunk : String
  /-- Authored spelling retained for selector outcome diagnostics. -/
  path : String
  /-- Canonical identity used for ownership and path comparisons. -/
  canonicalPath : String
  contents : Module
  yaml : String
  parsed : parseModule yaml = .ok contents
  normalized : canonicalModulePath path = .ok canonicalPath
  deriving Repr

/-- Fixtures can vary configuration without claiming it came from the same YAML. -/
structure TreeData where
  config : AuthoringConfig
  modules : Array TreeModule
  deriving Repr

structure Tree extends TreeData where
  yaml : String
  parsed : parseAuthoringConfig yaml = .ok config
  deriving Repr

/-- Explicit roots must be normalized, non-overlapping relative directories. An
empty root is the parser's representation of an omitted root map. -/
def validateRoots (roots : Array ModuleRoot) : Except String Unit := do
  for root in roots do
    if root.chunkId.isEmpty then throw "module root names an empty chunk"
    if root.rootPath.isEmpty then
      unless roots.size == 1 do throw "empty module root overlaps another root"
    else
      let parts := root.rootPath.splitOn "/"
      if parts.any (fun part => part.isEmpty || part == "." || part == "..") then
        throw s!"module root is not a normalized relative path: {root.rootPath}"
  for root in roots do
    for other in roots do
      if root.rootPath != other.rootPath &&
          (root.rootPath.isEmpty || other.rootPath.startsWith (root.rootPath ++ "/")) then
        throw s!"overlapping module roots: {root.rootPath}, {other.rootPath}"

private partial def yamlFiles (chunk : String) (dir : System.FilePath) (parentPath : String) : IO (Array (String × System.FilePath)) := do
  let mut files := #[]
  for entry in ← dir.readDir do
    let name := parentPath ++ entry.fileName
    if (← entry.path.metadata).type == .dir then
      files := files ++ (← yamlFiles chunk entry.path (name ++ "/"))
    else if name.endsWith ".yaml" then
      files := files.push (name, entry.path)
    else
      let lower := entry.fileName.toLower
      if let some ext := [".yml", ".yaml"].find? (fun ext : String => lower.endsWith ext) then
        let owner := name.dropEnd ext.length
        throw (IO.userError s!"{chunk}::{owner}: unsupported selector module {name}; use .yaml instead of {name.takeEnd ext.length}")
  return files

private structure ModuleFile where
  chunk : String
  relative : String
  file : System.FilePath

/-- A manifest is authoritative. Assign every input to its unique validated root
before reading selectors. -/
private def moduleFiles (config : AuthoringConfig) (modulesRoot : System.FilePath)
    (manifest : Option System.FilePath) : IO (Array ModuleFile) := do
  if let some path := manifest then
    let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile path))
    let files : Array String ← IO.ofExcept (Lean.fromJson? json)
    if files.isEmpty && config.routedChunks.isEmpty then
      throw (IO.userError "no declared selector modules or chunk imports")
    let base := if modulesRoot.toString == "." then "" else modulesRoot.toString ++ "/"
    return ← files.mapM fun file => do
      unless file.endsWith ".yaml" do
        throw (IO.userError s!"{file}: expected a .yaml selector module")
      let name := (file.drop base.length).toString
      unless file.startsWith base && !(name.splitOn "/").any (fun p => p.isEmpty || p == "." || p == "..") do
        throw (IO.userError s!"{file}: selector outside modules root {modulesRoot}")
      let some root := config.moduleRoots.find? (fun root =>
        root.rootPath.isEmpty || name.startsWith (root.rootPath ++ "/"))
        | throw (IO.userError s!"{file}: selector outside configured module_roots")
      let relative := if root.rootPath.isEmpty then name else (name.drop (root.rootPath.length + 1)).toString
      return { chunk := root.chunkId, relative, file }
  let mut files := #[]
  for root in config.moduleRoots do
    let directory := if root.rootPath.isEmpty then modulesRoot else modulesRoot / root.rootPath
    for (relative, file) in ← yamlFiles root.chunkId directory "" do
      files := files.push { chunk := root.chunkId, relative, file }
  return files

/-- Retain the equation from the actual parse, without running the parser twice. -/
private def parsedAt {α : Type} (file : System.FilePath) (result : Except String α) :
    IO { value // result = .ok value } :=
  match result with
  | .error why => throw (IO.userError s!"{file}: {why}")
  | .ok value => pure ⟨value, rfl⟩

/-- Load the configured module tree, rejecting duplicate logical module paths
within a chunk even if they came from different physical roots. -/
def loadTree (configPath modulesRoot : System.FilePath) (manifest : Option System.FilePath := none) : IO Tree := do
  let yaml ← IO.FS.readFile configPath
  let ⟨config, parsed⟩ ← parsedAt configPath (parseAuthoringConfig yaml)
  IO.ofExcept (validateRoots config.moduleRoots)
  let mut modules : Array TreeModule := #[]
  for ⟨chunk, relative, file⟩ in ← moduleFiles config modulesRoot manifest do
    let rawName := (relative.dropEnd 5).toString
    let ⟨canonicalPath, normalized⟩ ← parsedAt file (canonicalModulePath rawName)
    if modules.any (fun old => old.chunk == chunk && old.canonicalPath == canonicalPath) then
      throw (IO.userError s!"duplicate logical module {chunk}::{canonicalPath}")
    let source ← IO.FS.readFile file
    let ⟨contents, read⟩ ← parsedAt file (parseModule source)
    modules := modules.push { chunk, path := rawName, canonicalPath, contents, yaml := source, parsed := read, normalized }
  let sorted := modules.toList.mergeSort fun a b =>
    a.chunk < b.chunk || (a.chunk == b.chunk && a.path ≤ b.path)
  return { config, yaml, parsed, modules := sorted.toArray }

end Debundle.Checker.AuthoredSpec

end
