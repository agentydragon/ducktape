module

public import Operations.SelectorResolution
public import Operations.SelectorSpecTree
public import Operations.Resolved
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex
public import NativeJs.Input

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarAuthored

open CoreJS

def entry := "main.mjs"
def pair := "main/pair.mjs"
def middle := "main/middle.mjs"

def moves : List MoveOperation :=
  [⟨entry, pair, [0, 2], .declared []⟩, ⟨entry, middle, [1], .declared []⟩]

def requests := [(entry, [pair, middle])]
def expected := Operation.batch moves requests .checked

/-- Snapshot the source and parsed YAML once. Module paths and chunk request order
come from the production filesystem loader; the selector sees the source AST used
to construct the graph. This focused adapter accepts one main chunk. -/
structure Frozen where
  text : String
  tree : AuthoredSpec.Tree

def load (root : System.FilePath) (modules := "modules") : IO Frozen := do
  return ⟨← IO.FS.readFile (root / entry), ← AuthoredSpec.loadTree (root / "config.yaml") (root / modules)⟩

def inputs (f : Frozen) : Except String (GraphInput × SelectorCandidates.ChunkProgram) := do
  let t := f.tree
  unless t.config.mainChunkId == "main" && t.modules.all (·.chunk == "main") do throw "expected one main chunk"
  let src ← NativeJs.resolveSource f.text
  let input ← ({} : GraphInput).push (← GraphModule.fromAST entry src.program (some src.writtenImports.toList))
  let modules := t.modules.map fun m =>
    ({ path := m.path, canonicalPath := some m.canonicalPath, spec := m.contents } : SelectorCandidates.ModuleSpec)
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 f.text.toUTF8)
  return (input, { chunk := "main", program := src.program, modules, sourceSha256 := some digest
                   mode := (t.config.unassignedMode.toList.lookup "main").getD .inlineInEntry
                   importOrder := (t.config.importOrder.toList.lookup "main").getD #[]
                   chunkImports := t.config.chunkImports.toList.lookup "main" })

def slots := [some (0, some "pair"), some (1, some "middle"), some (2, some "pair"), some (3, none)]
def spelling : List SelectorResolution.MemberClaim := [⟨0, "a", "a"⟩, ⟨1, "b", "b"⟩, ⟨2, "c", "c"⟩]

structure Handoff (f : Frozen) where
  input : GraphInput
  spec : SelectorCandidates.ChunkProgram
  parsed : inputs f = .ok (input, spec)
  origin : SelectorResolution.WithOrigins input entry spec
  steps : List Resolved.Step
  converted : Resolved.steps input [origin.checked.chunk] [] [] = .ok steps
  owners : (List.range 4).map (SelectorResolution.row origin.checked.chunk) = slots
  names : (SelectorResolution.placedMembers origin.checked.chunk).Perm spelling
  batch : Resolved.Step.batch steps = expected

def checkBatch (op : Operation) : Except String (PLift (op = expected)) := by
  cases op with
  | batch ms req order =>
    exact if m : ms = moves then
      if r : req = requests then
        if b : order = .checked then .ok ⟨by rw [m, r, b]; rfl⟩ else .error "unexpected batch mode"
      else .error "unexpected request order"
    else .error "unexpected moves"
  | _ => exact .error "expected batch"

def resolve (f : Frozen) : Except String (Handoff f) := do
  match parsed : inputs f with
  | .error why => throw why
  | .ok (input, spec) =>
    let origin ← SelectorResolution.certifyWithOrigins input entry spec
    let chunk := origin.checked.chunk
    let .isTrue owners := decEq ((List.range 4).map (SelectorResolution.row chunk)) slots
      | throw "wrong selector owners"
    let .isTrue names := (inferInstance : Decidable ((SelectorResolution.placedMembers chunk).Perm spelling))
      | throw "wrong source or readable spelling"
    match converted : Resolved.steps input [chunk] [] [] with
    | .error why => throw why
    | .ok steps =>
      let ⟨batch⟩ ← checkBatch (Resolved.Step.batch steps)
      return ⟨input, spec, parsed, origin, steps, converted, owners, names, batch⟩

/-- A consumer running the actual resolved log can use the fixed-layout staging
theorem on the same input and operation, without selecting a second plan. -/
theorem Handoff.fixedLog {f} (h : Handoff f) :
    [Resolved.Step.batch h.steps] = [expected] := by rw [h.batch]

end EsmSplit.Approaches.Operations.ScalarAuthored

end
