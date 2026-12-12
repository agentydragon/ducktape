import Operations.CallableReadback
import Operations.PhysicalContext
import Operations.PhysicalPresentation
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.Runtime.Web.Startup
import Operations.Graph
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.SyntaxMatch
import EsmSplit.ESTree.Node
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior ESTree

namespace EsmSplit.Approaches.Operations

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

  EsmSplit.Approaches.Operations.orderedReadbackTest
  EsmSplit.Approaches.Operations.hostApplyTest
