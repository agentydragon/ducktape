module

import Operations.FrameMap
public import Operations.Graph.Output
public import Operations.Graph.Realization

public section

open Lean (Json)
open EsmSplit.ModuleFiles

namespace EsmSplit.Approaches.Operations

/-- The modules on the ES module linker's depth-first stack at its deepest, entry first
(the walk of `Program.evalOrder`). Linking and evaluating need host stack for this many
nested modules; the model has no stack limit. -/
private partial def deepestImportChain (program : CoreJS.Program) : List String :=
  let rec visit (m : String) (stack : List String) : StateM (Std.HashSet String × List String) Unit := do
    if (← get).1.contains m then return
    let stack := m :: stack
    modify fun (entered, best) => (entered.insert m, if stack.length > best.length then stack else best)
    for dep in ((program.find m).map (·.imports.map (·.source))).getD [] do
      visit dep stack
  ((visit program.entry []).run ({}, [])).2.2.reverse

/-- Refuse an output whose import depth exceeds `limit` (`--max-import-depth`). An emit-time
check outside the proof: it states a host requirement, not a modeled behavior. -/
private def checkImportDepth (program : CoreJS.Program) : Option Nat → Except String Unit
  | none => pure ()
  | some limit =>
    let chain := deepestImportChain program
    if chain.length ≤ limit then pure ()
    else throw s!"output import depth {chain.length} exceeds --max-import-depth {limit}: {" → ".intercalate chain}"

@[expose] def OutputLayout.physical (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodePhysical files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

@[expose] def OutputLayout.decode (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

def OutputLayout.publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (frameMap : Option (IO.Ref (Option Json)))
    (post : Readback → Except String CoreJS.Program → Prop)
    (checkReadback : (tree : Readback) → (actual : Except String CoreJS.Program) →
      GraphRealization.VerifiedDecode tree (layout.physical absentKeys emptyMap (layout.restoredFiles tree))
        layout.standIns layout.program layout.literalWriter actual →
      Except String (PLift (post tree actual))) :
    IO (PLift (∃ tree, LiteralWriterRoute.Accounted tree.writtenImports (layout.physical absentKeys emptyMap (layout.restoredFiles tree)) layout.program layout.literalWriter ∧ post tree
      (CoreJS.ConstructedOutput.decodeConstructedOutput (layout.restoredFiles tree) layout.program layout.profile
        (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap))) := do
  let program := layout.program
  let parts := layout.parts
  let nodes := layout.nodes
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let result ← certifyOutput parts out work
    (collectConstructorOffsets := frameMap.isSome)
    fun readback => do
      let files := layout.restoredFiles readback
      let verified : Except String (PLift (∃ tree, LiteralWriterRoute.Accounted tree.writtenImports (layout.physical absentKeys emptyMap (layout.restoredFiles tree)) layout.program layout.literalWriter ∧ post tree (layout.decode absentKeys emptyMap (layout.restoredFiles tree)))) := do
        let raw := layout.physical absentKeys emptyMap files
        let ⟨actual, read⟩ ← GraphRealization.verifyDecode readback raw layout.standIns program layout.literalWriter
        let ⟨evidence⟩ ← checkReadback readback actual read
        return ⟨readback, read.writes, (congrArg (post readback) read.finished).mp evidence⟩
      if verified.isOk then
        if let some sink := frameMap then sink.set (some (← FrameMap.build parts nodes layout.pinned program readback files))
      pure verified
  IO.ofExcept result

end EsmSplit.Approaches.Operations

end
