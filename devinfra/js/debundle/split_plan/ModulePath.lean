module

public import Std

@[expose] public section

namespace SplitPlan

/-- Split a URL path using lists so concrete renderings reduce in the kernel. -/
def pathSegments (path : String) : List String :=
  let parts :=
    path.toList.foldr
      (fun c (acc : List (List Char)) =>
        if c == '/' then [] :: acc else (c :: acc.headD []) :: acc.drop 1)
      [[]]
  parts.map String.ofList

/-- Output module names are URL paths inside the output tree. Restrict their spelling so the same names are
interpreted as the same relative paths by the filesystem and by the module loader. -/
def safeModulePath (path : String) : Bool :=
  Id.run do
    if path.isEmpty || path.toList.head? == some '/' || path.toList.any (· == '\\') then
      return false
    for segment in pathSegments path do
      if segment.isEmpty || segment == "." || segment == ".." then
        return false
      for c in segment.toList do
        let alpha := ('a' ≤ c && c ≤ 'z') || ('A' ≤ c && c ≤ 'Z')
        let digit := '0' ≤ c && c ≤ '9'
        unless alpha || digit || c == '.' || c == '_' || c == '-' || c == '~' do
          return false
    return true

/-- Names of modules that the host supplies instead of a file (`CoreJS.ModuleInput.hostModule?`). -/
def hostModuleName (name : String) : Bool :=
  name.startsWith "node:" || name.startsWith "bun:" || name.startsWith "host:"

/-- A module of the input or output graph: a file, or one the host supplies. -/
def graphModuleName (name : String) : Bool :=
  safeModulePath name || hostModuleName name

theorem graphModuleName_of_safe {name : String} (safe : safeModulePath name = true) : graphModuleName name = true := by
  simp [graphModuleName, safe]

/-- Fail before creating output directories if a module path could escape the selected output root. -/
def validateModulePaths (paths : List String) : Except String Unit := do
  for path in paths do
    unless safeModulePath path do
      throw
          s!"unsafe output module path `{path}` (expected slash-separated URL-safe relative path segments)"

/-- Resolve `spec` from the module at `path`, relative to the same root. `..` may leave the root. -/
def normalizePathFrom (path spec : String) : String :=
  let segments := (path.splitOn "/").dropLast ++ spec.splitOn "/"
  let stack :=
    segments.foldl
      (fun (acc : List String) seg =>
        if seg == "." || seg == "" then acc
        else
          if seg == ".." then
            match acc with
            | [] => [".."]
            | ".." :: _ => ".." :: acc
            | _ :: rest => rest
          else seg :: acc)
      []
  "/".intercalate stack.reverse

def commonPrefixLength (left right : List String) : Nat :=
  Id.run do
    let mut n := 0
    for (a, b) in left.zip right do
      if a != b then
        break
      n := n + 1
    return n

/-- The graph path that an absolute-path request such as `/$bunfs/root/chunk.js` names when the graph is served at
`baseUrl` (`/$bunfs/root/`). -/
def underBaseUrl? (baseUrl : Option String) (request : String) : Option String := do
  let path := (← request.dropPrefix? (← baseUrl)).toString
  guard (safeModulePath path)
  return path

/-- A URL-relative specifier from one generated module file to another. -/
def relativeUrlSpecifier (fromFile targetFile : String) : String :=
  Id.run do
    let fromDirs := (pathSegments fromFile).dropLast
    let target := pathSegments targetFile
    let outside := target.takeWhile (· == "..")
    let targetTail := target.drop outside.length
    let parts :=
      if outside.isEmpty then
        let common := commonPrefixLength fromDirs targetTail
        List.replicate (fromDirs.length - common) ".." ++ targetTail.drop common
      else List.replicate (fromDirs.length + outside.length) ".." ++ targetTail
    let relative := "/".intercalate parts
    return if parts.head? == some ".." then relative else "./" ++ relative

def safeRelativeRequest (source : String) : Bool :=
  Id.run do
    if !(source.startsWith "./" || source.startsWith "../") then
      return false
    if source.endsWith "/" then
      return false
    let parts := source.splitOn "/"
    if parts.length < 2 then
      return false
    if parts.getLast! == "." || parts.getLast! == ".." then
      return false
    for part in parts.drop 1 do
      if part.isEmpty then
        return false
      for c in part.toList do
        let alpha := ('a' ≤ c && c ≤ 'z') || ('A' ≤ c && c ≤ 'Z')
        let digit := '0' ≤ c && c ≤ '9'
        unless alpha || digit || c == '.' || c == '_' || c == '-' || c == '~' do
          return false
    return true

/-- Rebase a relative request from the original bundle's directory to the generated referrer's directory. -/
def rebaseRelativeRequest (fromFile modulePath source : String) : Except String String := do
  unless
    (fromFile.splitOn "/").dropLast != (modulePath.splitOn "/").dropLast && source.startsWith "." do
    return source
  unless safeRelativeRequest source do
    throw
        s!"relative request `{source}` cannot be represented safely from output module `{modulePath}`"
  let target := normalizePathFrom fromFile source
  if target.isEmpty || target == "." then
    throw s!"relative request `{source}` does not name a file from output module `{modulePath}`"
  return relativeUrlSpecifier modulePath target

end SplitPlan

end
