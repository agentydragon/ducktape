module

public import Operations.AlignedScalarFixture
public import Operations.GraphRealization
public import Operations.GraphTrace
public import NativeJs.Input

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarTree

open CoreJS ModuleFiles

def entry := "main.mjs"
def pair := "main/pair.mjs"
def middle := "main/middle.mjs"

def inputGraph : Except String GraphInput := do
  let src ← NativeJs.resolveSource AlignedScalarFixture.sourceText
  ({} : GraphInput).push (← GraphModule.fromAST entry src.program)

/-- Hardcoded non-renaming batch: the original entry keeps the result and requests
the pair before the middle module. Neither generated module requests any imports. -/
def ops : List Operation :=
  [.batch [⟨entry, pair, [0, 2], .declared []⟩, ⟨entry, middle, [1], .declared []⟩]
    [(entry, [pair, middle])] .checked]

def owners (p : Program) : List (String × List Nat × List String) :=
  p.modules.map fun m => (m.name, m.body.map (·.1), m.imports.map (·.source))

def wanted : List (String × List Nat × List String) :=
  [(entry, [3], [pair, middle]), (pair, [0, 2], []), (middle, [1], [])]

structure Plan where
  input : GraphInput
  initial : GraphState
  final : GraphState
  parsed : inputGraph = .ok input
  initialized : GraphState.init [.ecmascript] entry input = .ok initial
  applied : applyAll (·.apply · []) initial ops = .ok final
  shape : (owners final.checked.program).Perm wanted
  display : final.startupDisplay = []

/-- The legacy applyAll runs the production schedule checker. Its success is required
by the publication interface; no independent exchange theorem is extracted here. -/
def prepare : Except String Plan := do
  match parsed : inputGraph with
  | .error why => throw why
  | .ok input =>
    match initialized : GraphState.init [.ecmascript] entry input with
    | .error why => throw why
    | .ok initial =>
      match applied : applyAll (·.apply · []) initial ops with
      | .error why => throw (toString why)
      | .ok final =>
        let .isTrue shape := (inferInstance : Decidable ((owners final.checked.program).Perm wanted))
          | throw "unexpected owners or request order"
        let .isTrue display := decEq final.startupDisplay [] | throw "unexpected presentation"
        return ⟨input, initial, final, parsed, initialized, applied, shape, display⟩

def Plan.parts (p : Plan) : Except String (List OutputPart) :=
  p.final.checked.parts.mapM fun part => do
    let programs ← ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display
    return { programs, source := part.file.source, sourceNodes := part.file.nodes, renames := part.renames }

/-- Check the freshly reread tree before the producer's rename. The caller may
join other evidence on this exact tree and refuse promotion. -/
def stage (p : Plan) (out work : System.FilePath)
    (verify : (tree : Readback) → GraphRealization.Checked p.input p.initial p.final tree → Except String α) :
    IO (Except String α) := do
  certifyOutput (← IO.ofExcept p.parts) out work fun tree => pure do
    let ⟨physical⟩ ← GraphRealization.check p.input p.initial p.final tree
    verify tree physical

theorem realized (p : Plan) {tree}
    (physical : GraphRealization.Checked p.input p.initial p.final tree) :
    GraphRealization.Realized p.input p.initial p.final ops tree :=
  physical.strict p.initialized p.applied

end EsmSplit.Approaches.Operations.ScalarTree

end
