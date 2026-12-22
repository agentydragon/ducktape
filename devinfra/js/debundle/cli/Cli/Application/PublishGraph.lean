module

import Cli.Application.Profile
public import Cli.Application.Evidence
public import Cli.Application.Publish
public import Checker.PreviewReceipt
public import Checker.Graph.Output
public import Checker.Graph.Realization
public import Checker.Graph.Trace
public import Checker.SpecComments
public import Checker.UnitTrace

public section

open Debundle.Request Debundle.Checker EsmSplit

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

namespace Debundle.Cli

/-- The file claim for an unconditionally equivalent split. The same tree
must realize the requested moves and preserve public exports. -/
structure EquivalentPublication (input : GraphInput) (initial final : GraphState)
    (accepted : List Operation) (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  full : input.standIns = []
  decoded : actual = GraphRealization.decode input final tree
  realized : GraphRealization.Realized input initial final accepted tree
  exports : PreservesPublicExports initial.before.modules initial.installed final.layout.installed
  installed : reinstall actual final.templates = .ok final.layout.installed
  runs : ∀ output, reinstall actual final.templates = .ok output →
    CoreJS.Machine.Suspending.Equivalent .allOutcomes (fun _ => True) final.installed output

structure Completion where
  program : CoreJS.Program
  certified : ∃ input initial final accepted tree keys emptyMap, ∃ output : OutputLayout.For final,
    program = output.val.program ∧ EquivalentPublication input initial final accepted tree
      (output.val.decode keys emptyMap (output.val.restoredFiles tree))

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
def publishGraph (sink : ReportSink) (state : GraphState) (input : GraphInput)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (parsed : Option NativeJs.ResolvedProgram := none)
    (initial : GraphState) (accepted : List Operation)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop)
    (selected : ∀ tree actual, actual = .ok state.checked.program →
      (input.standIns = [] → GraphRealization.FullDecode input state tree actual) →
      Except String (PLift (selection tree actual ∧ state.Readback true actual)))
    (physical : ∀ tree actual, selection tree actual → input.standIns = [] →
      GraphRealization.Realized input initial state accepted tree ∧
      PreservesPublicExports initial.before.modules initial.installed state.layout.installed)
    (comments : SpecComments.Comments := {}) : IO Completion := do
  let .isTrue full := decEq input.standIns [] | throw (IO.userError "fully lowered input required")
  let .isTrue empty := decEq state.promises [] | throw (IO.userError "host promises are not permitted")
  let .isTrue level := decEq state.layout.strength .allOutcomes |
    throw (IO.userError "equivalence requires an all-outcomes proof")
  let some proof := (CheckedSchedule.mk ⟨(← IO.ofExcept state.originalLink).link,
      (← IO.ofExcept state.layout.link)⟩ state.layout.proof).preview? |
    throw (IO.userError "equivalence requires a machine proof")
  let parts ← IO.ofExcept (graphOutputParts state parsed comments)
  let output := graphOutput input state parts
  let layout := output.val
  let ⟨published⟩ ← timedStage "publish" fun _ =>
    layout.publish out work maxImportDepth input.absentKeys input.emptyMap sink.frameMap
      (EquivalentPublication input initial state accepted) fun tree actual read => do
        let ⟨agreed, verified⟩ ← selected tree actual read.decoded (fun h => by
          simpa only [layout, output, graphOutput, OutputLayout.physical,
            GraphRealization.FullDecode, GraphRealization.physical, h, ↓reduceIte] using read)
        have ⟨realized, exports⟩ := physical tree actual agreed full
        return ⟨⟨full, verified.decoded.trans realized.decoded.symm, realized, exports, verified.installed, by
          intro candidate installed
          have same := (verified.publishPreview proof.agreement).guarantee candidate installed
          rw [level, empty] at same
          exact fun w _ => same w (by simp [CoreJS.HostPromise.Worlds])⟩⟩
  return ⟨layout.program, by
    obtain ⟨tree, _, result⟩ := published
    exact ⟨input, initial, state, accepted, tree, input.absentKeys, input.emptyMap, output, rfl, result⟩⟩

end Debundle.Cli
end
