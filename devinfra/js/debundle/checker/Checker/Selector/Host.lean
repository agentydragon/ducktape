module

public import Checker.SpecYaml
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Modules.ModuleInput

public section

/-! The `host` section of a spec: what the program may assume about its host. Each entry states one fact about how the
host starts the program or loads its modules. A spec without the section assumes nothing. -/

namespace Debundle.Checker.AuthoredSpec

open CoreJS (HostPromise HostPromises)

structure HostSpec where
  /-- From `builtins`, `globals` and the `import_meta` entries that hold in every module alike. -/
  promises : HostPromises := {}
  /-- `modules`: the specifiers that the host answers without a file of the graph (`Checker.discover`). An entry that
  ends in `/` names all below it (`ModuleInput.coversHostModule`). -/
  modules : List String := []
  /-- `root_url`: the absolute URL path at which the graph root is served (`Checker.discover`). -/
  rootUrl : Option String := none
  /-- `import_meta.resolve: by_path`: `import.meta.resolve` of a relative path to a file of the graph returns the
  `import.meta.url` of that file, synchronously and without effects. -/
  resolveByPath : Bool := false
  deriving DecidableEq, Repr, Inhabited

namespace HostSpec

/-- The section with further promises, which must not contradict or repeat its own. -/
def withPromises (host : HostSpec) (more : List HostPromise) : Except String HostSpec := do
  return { host with promises := ← more.foldlM (·.add ·) host.promises }

private def keyed (value : Yaml) (key : String) : Except String (Array (String × String)) := do
  let some entries ← Yaml.find? value key | return #[]
  (← Yaml.entries entries).mapM fun (name, state) => return (name, ← Yaml.string state)

private def list (value : Yaml) (key : String) : Except String (List String) := do
  let some items ← Yaml.find? value key | return []
  let items := (← Yaml.strings items).toList
  for item in items do
    if items.count item > 1 then throw s!"{key}: {item} is listed twice"
  return items

private def parseFields (value : Yaml) : Except String HostSpec := do
  Yaml.knownKeys value "section" ["builtins", "globals", "import_meta", "modules", "root_url"]
  let builtins ← list value "builtins"
  for name in builtins do
    unless ["ecmascript", "window"].contains name do throw s!"builtins: expected ecmascript or window, got {name}"
  let ecmascript := builtins.contains "ecmascript"
  let window := builtins.contains "window"
  -- The global object is the Window in a page, and a bare object otherwise.
  let mut facts := (if ecmascript then [HostPromise.ecmascript, .intrinsic .objectFreeze] else []) ++
    if window then [.windowStartup] else if ecmascript then [.ecmascriptGlobal] else []
  for (name, state) in ← keyed value "globals" do
    unless state == "absent" do throw s!"globals.{name}: expected absent, got {state}"
    if name.isEmpty then throw "globals: expected a name"
    facts := facts ++ [HostPromise.typeofUndefined name]
    -- A statement about the global object needs its identity, which `builtins` supplies.
    if window then facts := facts ++ [.windowPropertyUndefined name]
    else if ecmascript then facts := facts ++ [← HostPromise.ofId (HostPromise.globalPropertyUndefined name).id]
  let mut resolveByPath := false
  for (key, state) in ← keyed value "import_meta" do
    match key, state with
    | "resolve", "by_path" => resolveByPath := true
    | "resolve", _ => throw s!"import_meta.resolve: expected by_path, got {state}"
    | "require", "same_in_every_module" => facts := facts ++ [.importMetaAbsoluteRequire]
    | "url", _ => throw "import_meta.url: always the URL of the module's file"
    | _, "absent" => facts := facts ++ [.importMetaAbsent key]
    | "require", _ => throw s!"import_meta.require: expected same_in_every_module or absent, got {state}"
    | _, _ => throw s!"import_meta.{key}: expected absent, got {state}"
  let modules ← list value "modules"
  for specifier in modules do
    if (CoreJS.ModuleInput.hostModule? specifier).isNone then
      throw s!"modules: expected a bare, node: or bun: specifier, got {specifier}"
  let rootUrl ← (← Yaml.find? value "root_url").mapM Yaml.string
  if let some url := rootUrl then
    unless url.startsWith "/" && url.endsWith "/" do throw s!"root_url: expected a path that starts and ends with /, got {url}"
  withPromises { modules, rootUrl, resolveByPath } facts

def parse (value : Yaml) : Except String HostSpec :=
  (parseFields value).mapError ("host: " ++ ·)

/-- The `host` section of a YAML file, for an input without a spec. Other keys are not read, so the file can be a
spec's config. -/
def read (path : System.FilePath) : IO HostSpec := do
  let source ← IO.FS.readFile path
  IO.ofExcept <| Except.mapError (fun why => s!"{path}: {why}") do
    let some section_ ← Yaml.find? (← Yaml.parse source) "host" | throw "expected a host section"
    parse section_

end HostSpec

end Debundle.Checker.AuthoredSpec

end
