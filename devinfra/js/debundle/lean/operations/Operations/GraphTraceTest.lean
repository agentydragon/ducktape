import Operations.CallableReadback
import Operations.PhysicalContext
import Operations.PhysicalPresentation
import EsmSplit.CoreJS.LinkedInput
import Operations.Deployment
import Operations.Graph
import Operations.GraphTrace
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.SyntaxMatch
import EsmSplit.ESTree.Node
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior ESTree

namespace EsmSplit.Approaches.Operations

private def declarationNode (name : String) (init : Option ESTree.Expr) : ESTree.TopLevel :=
  { span := none
    item := .statement (.declaration (.variable
      { kind := .let_
        declarations := #[{
          span := none
          id := .identifier { name, declares := true }
          init
        }] })) }

private def completedNode : ESTree.TopLevel := declarationNode "completed" none

private def failedNode : ESTree.TopLevel :=
  declarationNode "failed" (some (.identifier { name := "missing" }))

private def sourceModule : CoreJS.Module :=
  { name := "trace.mjs"
    imports := []
    body := [
      (0, .decl .let_ "completed" .undef),
      (1, .decl .let_ "failed" (.var "missing")),
    ]
    exports := [] }

private def graphInput : GraphInput := Id.run do
  let nodes := #[completedNode, failedNode]
  let source := "let completed; let failed = missing;"
  let file : GraphModule :=
    { name := "trace.mjs"
      ast := { body := nodes, sourceType := .module, sourceText := some source }
      source
      nodes }
  return { files := #[(file, sourceModule, [])] }

def test : IO Unit := do
  let graph ← IO.ofExcept (GraphState.init [] "trace.mjs" graphInput)
  let .ok original := graph.originalLink | throw (IO.userError "failed to link trace fixture")
  let link := original.link
  let units := linkedUnitsOf link
  let traced := traceUnits 1000 0 units link.ready
  let report ← IO.ofExcept (graph.reportTrace units traced)
  match traced with
  | .normal .. => throw (IO.userError "trace unexpectedly completed past its failing source unit")
  | .stopped count _ failed _ =>
    unless report.count == count && report.count == 1 do
      throw (IO.userError "trace did not retain the completed unit count")
    unless report.completed.size == 1 do
      throw (IO.userError "trace did not record exactly the completed prefix")
    let some completed := report.completed[0]? | throw (IO.userError "missing completed source unit")
    unless completed.id == GraphUnitId.ofNat 0 && completed.module == "trace.mjs" &&
        completed.ordinal == FileUnitOrdinal.ofNat 0 && completed.declarations == ["completed"] &&
        completed.node == completedNode do
      throw (IO.userError "completed source unit did not retain its source identity")
    let some failure := report.failed | throw (IO.userError "trace omitted the failing source unit")
    unless failure.id == GraphUnitId.ofNat failed.id && failure.id == GraphUnitId.ofNat 1 &&
        failure.module == "trace.mjs" && failure.ordinal == FileUnitOrdinal.ofNat 1 &&
        failure.declarations == ["failed"] && failure.node == failedNode do
      throw (IO.userError "failing source unit did not retain its module and node identity")

private def publicationTest : IO Unit := do
  let name := "main.js"
  let file ← IO.ofExcept (GraphModule.fromAST name {body := #[], sourceType := .module, sourceText := some ""})
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] name input)
  let deployment : WindowDeployment := {window := {}, startup := {}, checkStartup := true, json := .null}
  let startup ← IO.ofExcept (state.checkDeploymentStartup deployment)
  unless (SyntaxMatch.programEq startup.candidate state.installed).isSome do
    throw (IO.userError "wrong installed program in the deployment startup witness")
  let refuse (state : GraphState) (reason : String) : IO Unit := do
    match state.checkDeploymentStartup deployment with
    | .error actual => unless actual == reason do throw (IO.userError actual)
    | .ok _ => throw (IO.userError s!"expected refusal: {reason}")
  refuse {state with parts := state.parts.map fun p => {p with standIn := true}}
    "deployment startup requires a fully lowered graph"
  refuse {state with parts := state.parts.map fun p => {p with modules := []}}
    "published layout differs from the checked installed program"

/-- The byte-derived suffix and its resolved binding both participate in
ordered readback, even when the modeled initializer cannot return. -/
private def orderedReadbackTest : IO Unit := do
  let first := "const reply = supply();"
  let tail := "export const result = reply * 2;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource (first ++ tail))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let state ← IO.ofExcept ((initial.apply (.move ⟨"entry.mjs", "provider.mjs", [0], .declared []⟩) []).mapError (·.reason))
  let some ordered := state.checked.ordered | throw (IO.userError "missing ordered-link evidence")
  let provider ← IO.ofExcept (NativeJs.resolveSource (first ++ "export {reply};"))
  let read (entry : String) : Except String Unit := do
    let parsed ← NativeJs.resolveSource entry
    let files := (∅ : ESTree.Files).insert "entry.mjs" parsed.program |>.insert "provider.mjs" provider.program
    let original : LinkedInput.OriginalUnits := .single "entry.mjs" state.nodes
    let ⟨same⟩ ← ConstructedOutput.checkConstructedOutput files state.checked.program .openWorldReferences
      (sourceNodes := some original) (pinned := ["entry.mjs"])
    have _ := ordered.readback same
    return ()
  let request := "import {reply} from './provider.mjs';"
  let _ ← IO.ofExcept (read (request ++ tail))
  if (read (request ++ (tail.replace "* 2" "* 3"))).isOk then
    throw (IO.userError "readback certified a different use of the reply")
  if (read ((request.replace "reply}" "other as reply}") ++ tail)).isOk then
    throw (IO.userError "readback certified a different live-cell import")

/-- Exercise a host target directly; its owning realm supplies `push`, but
no test needs to promise a separate property lookup for `push.apply`. -/
private def hostApplyTest : IO Unit := do
  let world := Startup.world
  let target := WVal.host "Array.prototype.push"
  let receiver := WVal.handle 1
  let list := WVal.handle 2
  let (.get (.handle 2) (.prim (.str "length")), pending) :=
    world.talk (.host Function.prototypeApplyHandle target [receiver, list] false) world.init |
    throw (IO.userError "apply did not recognize the standard Array.push identity")
  let (.throw (.prim (.str "getter threw")), after) :=
    world.talk (.threw (.prim (.str "getter threw"))) pending |
    throw (IO.userError "apply swallowed the argument list's throwing getter")
  let (.call (.host "Array.prototype.push") (.handle 1) [], _) :=
    world.talk (.host Function.prototypeApplyHandle target [receiver] false) after |
    throw (IO.userError "apply did not recover for the next call")

/-- The native Node test supplies both physical module trees. The placement
numbers the declaration slots; all names are freshly lowered from each tree. -/
def physicalBindingProbe (original emitted : System.FilePath) (displayFile : Option System.FilePath) : IO Unit := do
  let placement : CallableReadback.Placement := [("entry.mjs", [1]), ("lib.mjs", [4, 5, 6])]
  let read (root : System.FilePath) := do
    let mut bytes : PhysicalContext.Sources := {}
    for (name, _) in placement do bytes := bytes.insert name (← IO.FS.readFile (root / name))
    return bytes
  let originalBytes ← read original
  let emittedBytes ← read emitted
  let decode files := LinkedInput.decodePhysicalNames files "entry.mjs" placement ["entry.mjs", "lib.mjs"] [] false
  if let some file := displayFile then
    let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile file))
    let display : PhysicalPresentation.Display ← IO.ofExcept (Lean.fromJson? json)
    let physical files := (decode files).map fun p => (p,p)
    let ⟨_presentation⟩ ← IO.ofExcept (PhysicalPresentation.checkReadback originalBytes emittedBytes physical physical display)
    return
  let left ← IO.ofExcept (PhysicalContext.parse originalBytes)
  let right ← IO.ofExcept (PhysicalContext.parse emittedBytes)
  let a ← IO.ofExcept (decode left)
  let b ← IO.ofExcept (decode right)
  let rows ← IO.ofExcept (PhysicalContext.checkedSites left right a b a b)
  let ⟨_cells⟩ ← IO.ofExcept rows.checkBindings
  pure ()

/-- The fixture retains the entry namespace and, for a move, places its sole executable
unit in a worker. Both byte trees use their own concrete name decoder. -/
def importSyntaxProbe (original emitted : System.FilePath) (home : String) : IO Unit := do
  let read (root : System.FilePath) (names : List String) := do
    let mut bytes : PhysicalContext.Sources := {}
    for name in names do bytes := bytes.insert name (← IO.FS.readFile (root / name))
    return bytes
  let originalPlacement : CallableReadback.Placement := [("entry.mjs", [0])]
  let emittedPlacement := if home == "entry.mjs" then originalPlacement else [("entry.mjs", []), (home, [0])]
  let originalBytes ← read original ["entry.mjs"]
  let emittedBytes ← read emitted (emittedPlacement.map Prod.fst)
  let decode (placement : CallableReadback.Placement) (files : Files) := do
    let p ← LinkedInput.decodePhysicalNames files "entry.mjs" placement ["entry.mjs"] [] false
    return (p,p)
  let ⟨_readback⟩ ← IO.ofExcept (PhysicalPresentation.checkReadback originalBytes emittedBytes
    (decode originalPlacement) (decode emittedPlacement) [] .resolvedTargets)
  pure ()

end EsmSplit.Approaches.Operations

def main (args : List String) : IO Unit := do
  if let ["--physical-import-syntax", before, after, home] := args then
    return ← EsmSplit.Approaches.Operations.importSyntaxProbe before after home
  if let ["--physical-bindings", before, after] := args then
    return ← EsmSplit.Approaches.Operations.physicalBindingProbe before after none
  if let ["--physical-presentation", before, after, table] := args then
    return ← EsmSplit.Approaches.Operations.physicalBindingProbe before after (some table)

  EsmSplit.Approaches.Operations.test
  EsmSplit.Approaches.Operations.publicationTest
  EsmSplit.Approaches.Operations.orderedReadbackTest
  EsmSplit.Approaches.Operations.hostApplyTest
