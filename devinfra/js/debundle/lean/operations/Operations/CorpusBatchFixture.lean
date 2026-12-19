module

public import EsmSplit.ModuleFiles
public import Operations.SelectorResolution
public import Operations.SelectorSpecTree
public import Operations.Resolved
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex

@[expose] public section

namespace EsmSplit.Approaches.Operations.CorpusBatchFixture

/-- Load one of the alternate entry files named by a single-chunk CLI fixture's manifest.
Use the CLI's native module loader, selector resolver and batch conversion. -/
def loadWithInput (root : System.FilePath) (entry config : String) (ps : List CoreJS.HostPromise)
    (profile : CoreJS.HostProfile := .openWorldReferences) :
    IO (GraphInput × GraphState × Resolved.ChunkPlacement × List Resolved.Step) := do
  let tree ← AuthoredSpec.loadTree (root / config) (root / "modules")
  let dir ← IO.ofExcept (AuthoredSpec.Yaml.getString tree.config.inputs "root")
  let manifest ← IO.ofExcept (AuthoredSpec.Yaml.getString tree.config.inputs "js_list_path")
  unless dir == "." && tree.config.mainChunkId == "main" && tree.modules.all (·.chunk == "main") do
    throw (IO.userError "expected one main chunk in the fixture root")
  let entries := (← IO.FS.readFile (root / manifest)).splitOn "\n"
  unless entries.contains entry do throw (IO.userError s!"{entry} missing from {manifest}")
  let path := root / entry
  let parsed ← EsmSplit.ModuleFiles.loadModule path
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program parsed.writtenImports parsed.constructorOffsets)
  unless (← IO.ofExcept file.dependencies).isEmpty do throw (IO.userError "expected standalone entry")
  let files ← IO.ofExcept (({ absentKeys := CoreJS.HostPromise.importMetaAbsentKeys ps, profile } : GraphInput).push file)
  let files := { files.finishLowering entry with repeatSelections := true }
  let modules := tree.modules.map fun m =>
    ({ path := m.path, canonicalPath := some m.canonicalPath, spec := m.contents } : SelectorCandidates.ModuleSpec)
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 file.source.toUTF8)
  let spec : SelectorCandidates.ChunkProgram := {
    chunk := "main", program := parsed.program, modules, sourceSha256 := some digest
    mode := (tree.config.unassignedMode.toList.lookup "main").getD .inlineInEntry
    importOrder := (tree.config.importOrder.toList.lookup "main").getD #[]
    chunkImports := tree.config.chunkImports.toList.lookup "main" }
  let origin ← IO.ofExcept (SelectorResolution.certifyWithOrigins files entry spec)
  let steps ← IO.ofExcept (Resolved.steps files [origin.checked.chunk] [⟨"main", entry⟩] [])
  return (files, ← IO.ofExcept (GraphState.init ps entry files), origin.checked.chunk, steps)

def load (root : System.FilePath) (entry config : String) (ps : List CoreJS.HostPromise)
    (profile : CoreJS.HostProfile := .openWorldReferences) :
    IO (GraphState × Operation) := do
  let (_, state, _, steps) ← loadWithInput root entry config ps profile
  return (state, Resolved.Step.batch steps)

end EsmSplit.Approaches.Operations.CorpusBatchFixture

end
