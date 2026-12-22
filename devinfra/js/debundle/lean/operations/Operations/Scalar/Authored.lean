module

public import Operations.Scalar.Tree
public import Operations.Selector.Resolution
public import Operations.Selector.SpecTree
public import Operations.Resolved
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex
public import NativeJs.Input

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarAuthored

open CoreJS

open ScalarTree

/-- Snapshot the source and parsed YAML once. Module paths and chunk request order
come from the production filesystem loader; the selector sees the source AST used
to construct the graph. This focused adapter accepts one main chunk. -/
structure Frozen where
  text : String
  tree : AuthoredSpec.TreeData

def load (root : System.FilePath) (modules := "modules") : IO Frozen := do
  let tree ← AuthoredSpec.loadTree (root / "config.yaml") (root / modules)
  let inputRoot ← IO.ofExcept (AuthoredSpec.Yaml.getString tree.config.inputs "root")
  let list ← IO.ofExcept (AuthoredSpec.Yaml.getString tree.config.inputs "js_list_path")
  unless inputRoot == "." && list == "js-files.txt" do
    throw (IO.userError "unexpected configured source root or list")
  if (← IO.ofExcept (AuthoredSpec.Yaml.find? tree.config.inputs "embedded_loaders_path")).isSome then
    throw (IO.userError "embedded loaders are outside this capture")
  return ⟨← capture (root / inputRoot) (root / list), tree.toTreeData⟩
where
  /-- The configured JS list's single source text. Lines are `path` or
  `path<TAB>source path`; blank and `#` lines are skipped. -/
  capture (inputRoot list : System.FilePath) : IO String := do
    let lines : List String := ((← IO.FS.readFile list).splitOn "\n").map (·.trimAscii.toString)
    let entries ← (lines.filter fun l => !l.isEmpty && !l.startsWith "#").mapM fun l =>
      match l.splitOn "\t" with
        | [p] => pure (p, p)
        | [p, s] => pure (p, s)
        | _ => throw (IO.userError "JS list entry must have at most two tab-separated paths")
    let texts ← entries.mapM fun (p, _) => do
      unless p.endsWith ".js" do throw (IO.userError s!"Expected a .js path in JS list: {p}")
      try IO.FS.readFile (inputRoot / p)
      catch e => throw (IO.userError s!"reading {inputRoot / p}: {e}")
    let [((p, s), text)] := entries.zip texts | throw (IO.userError "expected exactly one configured source")
    unless p == "main.js" && s == "main.js" do throw (IO.userError "expected configured main.js")
    return text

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
  converted : Resolved.steps input [origin.checked.chunk] [] = .ok steps
  inventory : SelectorResolution.executable input entry = [0, 1, 2, 3]
  remaining : origin.checked.remaining = [3]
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
    let .isTrue inventory := decEq (SelectorResolution.executable input entry) [0, 1, 2, 3]
      | throw "wrong executable inventory"
    let .isTrue remaining := decEq origin.checked.remaining [3]
      | throw "wrong unclaimed units"
    let .isTrue owners := decEq ((List.range 4).map (SelectorResolution.row chunk)) slots
      | throw "wrong selector owners"
    let .isTrue names := (inferInstance : Decidable ((SelectorResolution.placedMembers chunk).Perm spelling))
      | throw "wrong source or readable spelling"
    match converted : Resolved.steps input [chunk] [] with
    | .error why => throw why
    | .ok steps =>
      let ⟨batch⟩ ← checkBatch (Resolved.Step.batch steps)
      return ⟨input, spec, parsed, origin, steps, converted, inventory, remaining, owners, names, batch⟩

/-- A consumer running the actual resolved log can use the fixed-layout staging
theorem on the same input and operation, without selecting a second plan. -/
theorem Handoff.fixedLog {f} (h : Handoff f) :
    [Resolved.Step.batch h.steps] = ScalarTree.ops := by rw [h.batch]; rfl

def Handoff.prepare {f} (h : Handoff f) :
    Except String (ScalarTree.Plan h.input [Resolved.Step.batch h.steps]) :=
  ScalarTree.prepareFor h.input [Resolved.Step.batch h.steps]

theorem Handoff.realized {f} (h : Handoff f) (p : ScalarTree.Plan h.input [Resolved.Step.batch h.steps])
    {tree} (physical : GraphRealization.Checked h.input p.initial p.final tree) :
    GraphRealization.Realized h.input p.initial p.final ScalarTree.ops tree :=
  h.fixedLog ▸ ScalarTree.realized p physical

end EsmSplit.Approaches.Operations.ScalarAuthored

end
