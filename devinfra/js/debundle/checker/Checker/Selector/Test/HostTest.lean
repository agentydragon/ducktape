module

import Checker.Selector.Host

public section

open Debundle.Checker.AuthoredSpec

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def parse (source : String) : Except String HostSpec := do
  HostSpec.parse (← Yaml.parse source)

def main : IO Unit := do
  let full ← IO.ofExcept <| parse <| String.intercalate "\n" [
    "builtins: [ecmascript]",
    "globals:",
    "  process: absent",
    "import_meta:",
    "  env: absent",
    "  resolve: by_path",
    "  require: same_in_every_module",
    "modules: [node:fs, ws]",
    "root_url: /$bunfs/root/"]
  check (full.promises.given == [.ecmascript, .intrinsic .objectFreeze, .ecmascriptGlobal, .typeofUndefined "process",
    .globalPropertyUndefined "process", .importMetaAbsent "env", .importMetaAbsoluteRequire]) "changed the promises"
  check (full.modules == ["node:fs", "ws"] && full.rootUrl == some "/$bunfs/root/" && full.resolveByPath)
    "changed the module facts"
  -- Without `builtins`, no fact about the global object can be checked.
  let bare ← IO.ofExcept (parse "globals: { process: absent }")
  check (bare.promises.given == [.typeofUndefined "process"]) "assumed a fact that needs the built-ins"
  let page ← IO.ofExcept (parse "builtins: [ecmascript, window]\nglobals: { process: absent }")
  check (page.promises.given == [.ecmascript, .intrinsic .objectFreeze, .windowStartup, .typeofUndefined "process",
    .windowPropertyUndefined "process"]) "changed the promises about a page"
  -- The built-ins define or inherit these globals.
  for name in ["Symbol", "BigInt", "TypeError", "NaN", "Infinity", "toString", "__proto__", "globalThis"] do
    let source := s!"builtins: [ecmascript]\nglobals: \{ \"{name}\": absent }"
    if (parse source).isOk then throw (IO.userError s!"accepted `{source}`")
  for source in [
      "presets: [bun]",
      "builtins: [node]",
      "builtins: ecmascript",
      "builtins: [ecmascript, ecmascript]",
      "globals: { process: present }",
      "import_meta: { url: absent }",
      "import_meta: { resolve: absent }",
      "import_meta: { require: by_path }",
      "import_meta: { env: same_in_every_module }",
      "modules: [./local.mjs]",
      "modules: [node:fs, node:fs]",
      "root_url: app/",
      "root_url: /app"] do
    if (parse source).isOk then throw (IO.userError s!"accepted `{source}`")

end
