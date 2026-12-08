import Operations.Graph
import EsmSplit.ModuleFiles

open EsmSplit.ModuleFiles

namespace EsmSplit.Approaches.Operations

/-- Read a layer of newly encountered dependencies at a time. Requests come
from the parsed modules. A shared dependency or cycle never causes a reread.
The frontend parses the next layer while this one decodes; a decoding refusal
stops it. With `standIns`, a dependency that no operation names as its source
is summarized and uses a stand-in, with concrete rows for a recognized field helper. The frontend refuses a
module whose bytes differ from its SHA-256 in `digests`. -/
def discover (entry : GraphModule) (deps : List String) (root work : System.FilePath)
    (standIns : Bool) (sources : List String) (digests : List (String × String)) (absentKeys : List String)
    (emptyMap := false) (collectConstructorOffsets := false) :
    IO GraphInput := do
  let mut result : GraphInput := { absentKeys, emptyMap }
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
      else some <$> startReadModules root work names digests collectConstructorOffsets
    let summarizing ← if summarized.isEmpty then pure none
      else some <$> startSummarizeModules root work summarized
    let cancel := do
      if let some read := reading then read.cancel
      if let some read := summarizing then read.cancel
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
        let summaries ← read.finishSummaries
        for name in summarized do
          let some summary := summaries[name]? |
            throw (IO.userError s!"missing summarized module {name}")
          let summary ← IO.ofExcept (summary.mapError fun why => s!"{name}: {why}")
          let (next, dependencies) ← IO.ofExcept (result.pushStandIn name summary)
          result := next
          pending := dependencies ++ pending
      catch error =>
        if let some read := reading then read.cancel
        throw error
    if let some read := reading then
      let files ← read.finish
      for name in names do
        let some parsed := files.get? name | throw (IO.userError s!"missing parsed module {name}")
        let file ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
        let dependencies ← IO.ofExcept (file.dependencies.mapError fun why => s!"{name}: {why}")
        pending := dependencies ++ pending
        layer := layer.push file
  return result

end EsmSplit.Approaches.Operations
