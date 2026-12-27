module

public import Checker.Graph.Input
public import SplitPlan.ModuleFiles

public section


open SplitPlan.ModuleFiles

namespace Debundle.Checker

/-- Read a layer of newly encountered dependencies at a time. Requests come
from the parsed modules. A shared dependency or cycle never causes a reread.
The frontend parses the next layer while this one decodes; a decoding refusal
stops it. With `standIns`, a dependency that no operation names as its source
is summarized and uses a stand-in, with concrete rows for a recognized field helper.

`promised` are the uses of `import.meta` that the host promises make the same in every module.
`hostModules` are the specifiers the host is assumed to answer itself, whichever file asks: evaluating one runs no module of the graph,
and it exports every name the graph imports from it. `baseUrl` is the absolute URL path that `root` is served at. -/
def discover (entry : GraphModule) (deps : List String) (root : System.FilePath)
    (standIns : Bool) (sources : List String) (promised : List CoreJS.SharedMeta) (hostModules : List String := []) (baseUrl : Option String := none)
    (staticResolve := false) (collectConstructorOffsets := false)
    (profile : CoreJS.HostProfile := .openWorldReferences) (entryUsedBaseUrl := false) : IO GraphInput := do
  let sharedMeta := promised ++ hostModules.map .hostImport
  let mut result : GraphInput := { sharedMeta, staticResolve, baseUrl, profile, usedBaseUrl := entryUsedBaseUrl }
  let mut seen := ({} : Std.HashSet String).insert entry.name
  let mut layer := #[entry]
  let mut pending := deps
  let mut hosts := #[]
  repeat
    let mut names := #[]
    let mut summarized := #[]
    for name in pending do
      unless seen.contains name do
        seen := seen.insert name
        if let some specifier := CoreJS.ModuleInput.hostSpecifier? name then
          unless hostModules.any (CoreJS.ModuleInput.coversHostModule · specifier) do
            throw (IO.userError <| s!"`{specifier}` is not a file of the input graph; add it to `modules` in the `host` section if the " ++
              "host supplies it, runs none of these files to evaluate it, and exports every name they import from it")
          hosts := hosts.push name
        else if standIns && !sources.contains name then summarized := summarized.push name
        else names := names.push name
    let reading ← if names.isEmpty then pure none
      else some <$> startReadModules root names collectConstructorOffsets staticResolve baseUrl
    let summarizing ← if summarized.isEmpty then pure none
      else some <$> startSummarizeModules root summarized baseUrl
    let cancel := do
      if let some read := reading then IO.cancel read
      if let some read := summarizing then IO.cancel read
    try
      result ← IO.ofExcept (result.pushAll layer)
    catch error =>
      cancel
      throw error
    if reading.isNone && summarizing.isNone then break
    layer := #[]
    pending := []
    if let some read := summarizing then
      -- The summary run has ended, so only the parse run may still need stopping.
      try
        let summaries ← IO.ofExcept read.get
        for name in summarized do
          let some (summary, usedBaseUrl) := summaries[name]? |
            throw (IO.userError s!"missing summarized module {name}")
          let (next, dependencies) ← IO.ofExcept (result.pushStandIn name summary)
          result := { next with usedBaseUrl := next.usedBaseUrl || usedBaseUrl }
          pending := dependencies ++ pending
      catch error =>
        if let some read := reading then IO.cancel read
        throw error
    if let some read := reading then
      let files ← IO.ofExcept read.get
      for name in names do
        let some parsed := files.get? name | throw (IO.userError s!"missing parsed module {name}")
        let file ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
        let dependencies ← IO.ofExcept (file.dependencies.mapError fun why => s!"{name}: {why}")
        pending := dependencies ++ pending
        result := { result with usedBaseUrl := result.usedBaseUrl || parsed.usedBaseUrl }
        layer := layer.push file
  for name in hosts do
    result ← IO.ofExcept (result.pushHostModule name)
  return result

end Debundle.Checker

end
