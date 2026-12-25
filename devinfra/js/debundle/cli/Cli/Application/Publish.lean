module

import Checker.FrameMap
public import Checker.Graph.Output
public import Checker.Graph.Realization

public section

open Debundle.Checker

open Lean (Json)
open EsmSplit.ModuleFiles

namespace Debundle.Cli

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

def _root_.Debundle.Checker.OutputLayout.publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (sharedMeta : List CoreJS.SharedMeta)
    (emptyMap staticResolve : Bool) (frameMap : Option (IO.Ref (Option Json)))
    (post : Readback → Except String CoreJS.Program → Prop)
    (checkReadback : (tree : Readback) → (actual : Except String CoreJS.Program) →
      GraphRealization.VerifiedDecode tree (layout.physical sharedMeta emptyMap staticResolve (layout.restoredFiles tree))
        layout.standIns layout.program layout.literalWriter actual →
      Except String (PLift (post tree actual))) :
    IO (PLift (∃ tree, LiteralWriterRoute.Accounted tree.writtenImports (layout.physical sharedMeta emptyMap staticResolve (layout.restoredFiles tree)) layout.program layout.literalWriter ∧ post tree
      (CoreJS.ConstructedOutput.decodeConstructedOutput (layout.restoredFiles tree) layout.program layout.profile
        (some layout.nodes) layout.pinned layout.standIns sharedMeta emptyMap staticResolve))) := do
  let program := layout.program
  let parts := layout.parts
  let nodes := layout.nodes
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let check (tree : Readback) (actual : Except String CoreJS.Program)
      (read : GraphRealization.VerifiedDecode tree (layout.physical sharedMeta emptyMap staticResolve (layout.restoredFiles tree))
        layout.standIns program layout.literalWriter actual) :
      Except String (PLift (∃ t, LiteralWriterRoute.Accounted t.writtenImports
        (layout.physical sharedMeta emptyMap staticResolve (layout.restoredFiles t)) program layout.literalWriter ∧
        post t (layout.decode sharedMeta emptyMap staticResolve (layout.restoredFiles t)))) := do
    let ⟨evidence⟩ ← checkReadback tree actual read
    return ⟨tree, read.writes, (congrArg (post tree) read.finished).mp evidence⟩
  let result ← layout.stage out work sharedMeta emptyMap staticResolve check frameMap.isSome fun tree files => do
    if let some sink := frameMap then
      sink.set (some (← FrameMap.build parts nodes layout.pinned program tree files staticResolve))
  IO.ofExcept result

end Debundle.Cli

end
