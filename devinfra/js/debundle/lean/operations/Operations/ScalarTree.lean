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
def moves : List MoveOperation :=
  [⟨entry, pair, [0, 2], .declared []⟩, ⟨entry, middle, [1], .declared []⟩]

def requests := [(entry, [pair, middle])]
def expected := Operation.batch moves requests .checked
def ops := [expected]

def owners (p : Program) : List (String × List Nat × List String) :=
  p.modules.map fun m => (m.name, m.body.map (·.1), m.imports.map (·.source))

abbrev Shape := List (String × List Nat × List String)

def wanted : Shape :=
  [(entry, [3], [pair, middle]), (pair, [0, 2], []), (middle, [1], [])]

structure Plan (input : GraphInput) (log : List Operation) (expectedShape : Shape := wanted) where
  initial : GraphState
  final : GraphState
  initialized : GraphState.init [.ecmascript] entry input = .ok initial
  applied : applyAll (·.apply · []) initial log = .ok final
  shape : (owners final.checked.program).Perm expectedShape
  display : final.startupDisplay = []

/-- The legacy applyAll runs the production schedule checker. Its success is required
by the publication interface; no independent exchange theorem is extracted here. -/
def prepareFor (input : GraphInput) (log : List Operation) (expectedShape : Shape := wanted) :
    Except String (Plan input log expectedShape) := do
  match initialized : GraphState.init [.ecmascript] entry input with
  | .error why => throw why
  | .ok initial =>
    match applied : applyAll (·.apply · []) initial log with
    | .error why => throw (toString why)
    | .ok final =>
      let .isTrue shape := (inferInstance : Decidable ((owners final.checked.program).Perm expectedShape))
        | throw "unexpected owners or request order"
      let .isTrue display := decEq final.startupDisplay [] | throw "unexpected presentation"
      return ⟨initial, final, initialized, applied, shape, display⟩

structure Fixture where
  input : GraphInput
  parsed : inputGraph = .ok input
  plan : Plan input ops

def prepare : Except String Fixture := do
  match parsed : inputGraph with
  | .error why => throw why
  | .ok input => return ⟨input, parsed, ← prepareFor input ops⟩

variable {input : GraphInput} {log : List Operation} {shape : Shape}

def outputParts (state : GraphState) : Except String (List OutputPart) :=
  state.checked.parts.mapM fun part => do
    let programs ← ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      state.nodes part.file.source (some part.file.name) part.renames.display
    return { programs, source := part.file.source, sourceNodes := part.file.nodes, renames := part.renames }

def Plan.parts (p : Plan input log shape) : Except String (List OutputPart) :=
  outputParts p.final

/-- Check the freshly reread tree before the producer's rename. The caller may
join other evidence on this exact tree and refuse promotion. -/
def stage (p : Plan input log shape) (out work : System.FilePath)
    (verify : (tree : Readback) → GraphRealization.Checked input p.initial p.final tree → Except String α) :
    IO (Except String α) := do
  certifyOutput (← IO.ofExcept p.parts) out work fun tree => pure do
    let ⟨physical⟩ ← GraphRealization.check input p.initial p.final tree
    verify tree physical

theorem realized (p : Plan input log shape) {tree}
    (physical : GraphRealization.Checked input p.initial p.final tree) :
    GraphRealization.Realized input p.initial p.final log tree :=
  physical.strict p.initialized p.applied

end EsmSplit.Approaches.Operations.ScalarTree

end
