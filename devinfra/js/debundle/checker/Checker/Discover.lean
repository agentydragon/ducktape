module

public import Checker.Graph.Input
public import EsmSplit.ModuleFiles

public section


open EsmSplit.ModuleFiles

namespace Debundle.Checker

/-- Read a layer of newly encountered dependencies at a time. Requests come
from the parsed modules. A shared dependency or cycle never causes a reread.
The frontend parses the next layer while this one decodes; a decoding refusal
stops it. With `standIns`, a dependency that no operation names as its source
is summarized and uses a stand-in, with concrete rows for a recognized field helper. -/
def discover (entry : GraphModule) (deps : List String) (root : System.FilePath)
    (standIns : Bool) (sources absentKeys : List String)
    (emptyMap := false) (staticResolve := false) (collectConstructorOffsets := false) (profile : CoreJS.HostProfile := .openWorldReferences) :
    IO GraphInput := do
  let mut result : GraphInput := { absentKeys, emptyMap, staticResolve, profile }
  let mut seen := ({} : Std.HashSet String).insert entry.name
  let mut layer := #[entry]
  let mut pending := deps
  repeat
    let mut names := #[]
    let mut summarized := #[]
    for name in pending do
      unless seen.contains name do
        seen := seen.insert name
        if standIns && !sources.contains name then summarized := summarized.push name
        else names := names.push name
    let reading ← if names.isEmpty then pure none
      else some <$> startReadModules root names collectConstructorOffsets staticResolve
    let summarizing ← if summarized.isEmpty then pure none
      else some <$> startSummarizeModules root summarized
    let cancel := do
      if let some read := reading then IO.cancel read
      if let some read := summarizing then IO.cancel read
    try
      for file in layer do
        result ← IO.ofExcept (result.push file)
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
          let some summary := summaries[name]? |
            throw (IO.userError s!"missing summarized module {name}")
          let (next, dependencies) ← IO.ofExcept (result.pushStandIn name summary)
          result := next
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
        layer := layer.push file
  return result.finishLowering entry.name

end Debundle.Checker

end
