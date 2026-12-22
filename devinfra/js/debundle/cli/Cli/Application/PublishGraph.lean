module

import Cli.Application.Profile
public import Cli.Application.Startup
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

/-- Strict publication ties the physical sites, baseline public cells and
all-budget agreement to one staged readback, including deployment replay. -/
structure CertifiedPublication (input : GraphInput) (initial final : GraphState)
    (accepted : List Operation) (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  full : input.standIns = []
  decoded : actual = GraphRealization.decode input final tree
  realized : GraphRealization.Realized input initial final accepted tree
  exports : PreservesPublicExports initial.before.modules initial.installed final.layout.installed
  startup : final.PublishedStartup actual

/-- The AST route has no files to reread. A physical result must retain
the readback of the same checked graph, including for a deployment replay. -/
inductive StartupEntry (context : CheckContext) : Bool → CoreJS.Program → Json → Prop where
  | ast (graph : ReportedGraph context) (matched : MatchedStartup graph.val.promises graph.val.installed
      graph.val.layout.installed graph.val.startupDisplay) :
      StartupEntry context false graph.val.checked.program context.normalStartup
  | staged (graph : ReportedGraph context) (selected : context.deployment.startup? = none)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (read : ∃ files input initial ops tree,
        CertifiedPublication input initial graph.val ops tree (output.val.decode keys emptyMap files)) :
      StartupEntry context true output.val.program context.normalStartup
  | replay (graph : ReportedGraph context) {d : WindowDeployment} (selected : context.deployment.startup? = some d)
      (startup : DeploymentStartup graph.val.promises d graph.val.installed graph.val.checked.program
        graph.val.templates graph.val.startupDisplay)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (both : ∃ files, let actual := output.val.decode keys emptyMap files
        (∃ input initial ops tree, CertifiedPublication input initial graph.val ops tree actual) ∧ startup.Verified actual) :
      StartupEntry context true output.val.program (startup.report (output.val.decode keys emptyMap) (by
        obtain ⟨files, _, verified⟩ := both
        exact ⟨files, verified⟩))

/-- The file claim for an unconditionally equivalent split. The same tree
must realize the requested moves and preserve public exports. -/
structure EquivalentPublication (input : GraphInput) (initial final : GraphState)
    (accepted : List Operation) (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  full : input.standIns = []
  decoded : actual = GraphRealization.decode input final tree
  realized : GraphRealization.Realized input initial final accepted tree
  exports : PreservesPublicExports initial.before.modules initial.installed final.layout.installed
  runs : ∀ output, reinstall actual final.templates = .ok output →
    CoreJS.Machine.Suspending.Equivalent .allOutcomes (fun _ => True) final.installed output

inductive PreviewEntry (context : CheckContext) : Bool → CoreJS.Program → Strength → Prop where
  | staged (graph : ReportedGraph context) (mode : context.placementOnly = true)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (files : ∃ files, let actual := output.val.decode keys emptyMap files
        graph.val.PublishedPreview actual ∧ (context.equivalenceOnly = true →
          ∃ input initial ops tree, EquivalentPublication input initial graph.val ops tree actual)) :
      PreviewEntry context true output.val.program graph.val.layout.strength

/-- Strict success requires its certificate. Preview has no way to request one. -/
structure Completion (context : CheckContext) (physical : Bool) where
  program : CoreJS.Program
  preview : Option { level : Strength // PreviewEntry context physical program level }
  startup : context.placementOnly = false → { json : Json // StartupEntry context physical program json }

/-- All consumers use the same staged tree and the same finished decoder result. -/
private structure StageEvidence (state : GraphState) (placementOnly : Bool)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop)
    (post preview : Except String CoreJS.Program → Prop)
    (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  agreed : selection tree actual
  read : state.Readback placementOnly actual
  verified : post actual
  retained : preview actual

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
def publishGraph (sink : ReportSink) (checked : ReportedGraph sink.toCheckContext) (input : GraphInput)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (parsed : Option NativeJs.ResolvedProgram := none)
    (initial : GraphState) (accepted : List Operation)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop)
    (selected : ∀ tree actual, actual = .ok checked.val.checked.program →
      (input.standIns = [] → GraphRealization.FullDecode input checked.val tree actual) → GraphReport sink.toCheckContext checked.val →
      Except String (PLift (selection tree actual ∧ checked.val.Readback sink.placementOnly actual)))
    (physical : ∀ tree actual, selection tree actual → input.standIns = [] →
      GraphRealization.Realized input initial checked.val accepted tree ∧
      PreservesPublicExports initial.before.modules initial.installed checked.val.layout.installed)
    (delivery : ∀ {spec}, RegistrationConfig.Checked checked.val spec → Except String CoreJS.Program → Prop :=
      fun _ _ => True)
    (delivered : ∀ {spec} (v : RegistrationConfig.Checked checked.val spec) {actual},
      checked.val.Readback false actual → delivery v actual := by intros; trivial)
    (comments : SpecComments.Comments := {}) : IO (Completion sink.toCheckContext true) := do
  let ⟨complete⟩ ← show IO (PLift (sink.placementOnly = false → input.standIns = [])) from do
    if full : input.standIns = [] then return ⟨fun _ => full⟩
    if preview : sink.placementOnly then return ⟨by simp [preview]⟩
    throw (IO.userError "certified publication requires fully lowered input")
  let state := checked.val
  let report := checked.property
  let ⟨family⟩ ← IO.ofExcept report.forFiles.get
  let parts ← IO.ofExcept (graphOutputParts state parsed comments)
  let output := graphOutput input state parts
  let absentKeys := input.absentKeys
  let emptyMap := input.emptyMap
  let layout := output.val
  let machine := report.preview.get
  let ⟨required⟩ ← show IO (PLift (sink.equivalenceOnly = true →
      input.standIns = [] ∧ state.promises = [] ∧ state.layout.strength = .allOutcomes)) from do
    if enabled : sink.equivalenceOnly then
      unless sink.placementOnly do throw (IO.userError "expected non-startup publication")
      if full : input.standIns = [] then
        if empty : state.promises = [] then
          if exactLevel : state.layout.strength = .allOutcomes then
            unless machine.isSome do throw (IO.userError "equivalence requires a machine proof")
            return ⟨fun _ => ⟨full, empty, exactLevel⟩⟩
          throw (IO.userError "equivalence requires an all-outcomes proof")
        throw (IO.userError "equivalence requires an unconditional proof")
      throw (IO.userError "equivalence requires fully lowered input")
    else return ⟨fun h => False.elim (enabled h)⟩
  let previewPost (actual : Except String CoreJS.Program) :=
    sink.placementOnly = true → machine.isSome = true → state.PublishedPreview actual
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : ∀ {actual}, state.Readback sink.placementOnly actual → post actual) :
      IO (PLift (∃ files, let actual := layout.decode absentKeys emptyMap files
        (sink.placementOnly = false → ∃ tree, CertifiedPublication input initial state accepted tree actual) ∧ post actual) ×
        Option { level : Strength // PreviewEntry sink.toCheckContext true layout.program level }) := do
    let ⟨both⟩ ← timedStage "publish" fun _ => layout.publish out work maxImportDepth absentKeys emptyMap sink.frameMap
      (StageEvidence state sink.placementOnly selection post previewPost)
      fun tree actual read => do
        let ⟨agreed, verified⟩ ← selected tree actual read.decoded (fun full => by
          simpa only [layout, output, graphOutput, state, OutputLayout.physical, absentKeys, emptyMap,
            GraphRealization.FullDecode, GraphRealization.physical, full, ↓reduceIte] using read) report
        return ⟨agreed, verified, verify verified, fun mode hit =>
          (mode ▸ verified).publishPreview (machine.get hit).agreement⟩
    let preview := if mode : sink.placementOnly then
      if hit : machine.isSome then
        some (show { level : Strength // PreviewEntry sink.toCheckContext true layout.program level } from
          ⟨state.layout.strength, .staged checked mode output absentKeys emptyMap (by
            obtain ⟨tree, _, evidence⟩ := both
            have saved := evidence.retained mode hit
            refine ⟨layout.restoredFiles tree, saved, ?_⟩
            intro enabled
            obtain ⟨full, empty, exactLevel⟩ := required enabled
            obtain ⟨realized, exports⟩ := physical _ _ evidence.agreed full
            refine ⟨input, initial, accepted, tree, full, saved.decoded.trans realized.decoded.symm,
              realized, exports, ?_⟩
            intro candidate installed
            have same := saved.guarantee candidate installed
            rw [exactLevel, empty] at same
            exact fun w _ => same w (by simp [CoreJS.HostPromise.Worlds]))⟩)
      else none
    else none
    return (⟨by
      obtain ⟨tree, _, evidence⟩ := both
      refine ⟨layout.restoredFiles tree, ?_, evidence.verified⟩
      intro strict
      obtain ⟨realized, exports⟩ := physical _ _ evidence.agreed (complete strict)
      exact ⟨tree, complete strict, evidence.read.decoded.trans realized.decoded.symm, realized, exports,
        (strict ▸ evidence.read).publishStartup (family strict)⟩⟩, preview)
  match selectedDeployment : sink.deployment.startup? with
  | some d =>
    have deploymentIsWindow : sink.deployment = .window d :=
      Deployment.startup_eq_window selectedDeployment
    have source : Option (DeploymentSource state.promises state.installed state.layout.installed state.startupDisplay
        ((CoreJS.HostPromise.premisesFor state.promises).startupWorld d.world)) := by
      simpa [Deployment.world, deploymentIsWindow] using checked.source
    let startup ← state.boundedDeploymentStartup d sink.budgetMs source (machine.bind PreviewProof.family?)
    let (⟨published⟩, preview) ← stage startup.Verified fun read => startup.readback read.decoded
    return ⟨layout.program, preview, fun strict =>
      ⟨startup.report (layout.decode absentKeys emptyMap) (by
        obtain ⟨files, _, verified⟩ := published
        exact ⟨files, verified⟩),
        .replay checked selectedDeployment startup output absentKeys emptyMap (by
          obtain ⟨files, read, verified⟩ := published
          exact ⟨files, ⟨input, initial, accepted, read strict⟩, verified⟩)⟩⟩
  | none =>
    let post := fun actual => sink.placementOnly = false → ∀ config, sink.callback = some config →
      config.propagate = false → ∃ v : RegistrationConfig.Checked state config, v.Output actual ∧ delivery v actual
    let (⟨published⟩, preview) ← stage post fun verified => by
      intro certified config selectedConfig _
      obtain ⟨v, _⟩ := report.registered config selectedConfig
      exact ⟨v, v.readback (certified ▸ verified), delivered v (certified ▸ verified)⟩
    return ⟨layout.program, preview, fun strict =>
      ⟨sink.toCheckContext.normalStartup, .staged checked selectedDeployment output absentKeys emptyMap (by
        obtain ⟨files, read, _⟩ := published
        exact ⟨files, input, initial, accepted, read strict⟩)⟩⟩

end Debundle.Cli

end
