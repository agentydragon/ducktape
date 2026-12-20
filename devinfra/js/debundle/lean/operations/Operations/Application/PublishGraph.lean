module

public import Operations.Application.Startup
public import Operations.Application.Publish
public import Operations.PreviewReceipt
public import Operations.Graph.Output
public import Operations.Graph.Realization
public import Operations.Graph.Trace
public import Operations.SpecComments
public import Operations.UnitTrace

public section

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

namespace EsmSplit.Approaches.Operations

/-- The AST route has no files to reread. A physical result must retain
the readback of the same checked graph, including for a deployment replay. -/
inductive StartupEntry (context : CheckContext) : Bool → CoreJS.Program → Json → Prop where
  | ast (graph : ReportedGraph context) (matched : MatchedStartup graph.val.promises graph.val.installed
      graph.val.layout.installed graph.val.startupDisplay) :
      StartupEntry context false graph.val.checked.program context.normalStartup
  | staged (graph : ReportedGraph context) (selected : context.deployment.startup? = none)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (read : ∃ files, graph.val.PublishedStartup (output.val.decode keys emptyMap files)) :
      StartupEntry context true output.val.program context.normalStartup
  | replay (graph : ReportedGraph context) {d : WindowDeployment} (selected : context.deployment.startup? = some d)
      (startup : DeploymentStartup graph.val.promises d graph.val.installed graph.val.checked.program
        graph.val.templates graph.val.startupDisplay)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (both : ∃ files, let actual := output.val.decode keys emptyMap files
        graph.val.PublishedStartup actual ∧ startup.Verified actual) :
      StartupEntry context true output.val.program (startup.report (output.val.decode keys emptyMap) (by
        obtain ⟨files, _, verified⟩ := both
        exact ⟨files, verified⟩))

inductive PreviewEntry (context : CheckContext) : Bool → CoreJS.Program → Strength → Prop where
  | staged (graph : ReportedGraph context) (mode : context.placementOnly = true)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (files : ∃ files, graph.val.PublishedPreview (output.val.decode keys emptyMap files)) :
      PreviewEntry context true output.val.program graph.val.layout.strength

/-- Strict success requires its certificate. Preview has no way to request one. -/
structure Completion (context : CheckContext) (physical : Bool) where
  program : CoreJS.Program
  preview : Option { level : Strength // PreviewEntry context physical program level }
  startup : context.placementOnly = false → { json : Json // StartupEntry context physical program json }

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
def publishGraph (sink : ReportSink) (checked : ReportedGraph sink.toCheckContext) (input : GraphInput)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (parsed : Option NativeJs.ResolvedProgram := none)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop := fun _ _ => True)
    (selected : ∀ tree actual, actual = .ok checked.val.checked.program →
      (input.standIns = [] → GraphRealization.FullDecode input checked.val tree actual) → GraphReport sink.toCheckContext checked.val →
      Except String (PLift (selection tree actual ∧ checked.val.Readback sink.placementOnly actual)) := by
        exact fun _ _ read _ report => do
          let ⟨verified⟩ ← GraphState.checkReadback _ read report.matched
          return ⟨trivial, verified⟩)
    (delivery : ∀ {spec}, RegistrationConfig.Checked checked.val spec → Except String CoreJS.Program → Prop :=
      fun _ _ => True)
    (delivered : ∀ {spec} (v : RegistrationConfig.Checked checked.val spec) {actual},
      checked.val.Readback false actual → delivery v actual := by intros; trivial)
    (comments : SpecComments.Comments := {}) : IO (Completion sink.toCheckContext true) := do
  let state := checked.val
  let report := checked.property
  let ⟨family⟩ ← IO.ofExcept report.forFiles.get
  let parts ← IO.ofExcept (graphOutputParts state parsed comments)
  let output := graphOutput input state parts
  let absentKeys := input.absentKeys
  let emptyMap := input.emptyMap
  let layout := output.val
  let machine := report.preview.get
  let previewPost (actual : Except String CoreJS.Program) :=
    sink.placementOnly = true → machine.isSome = true → state.PublishedPreview actual
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : ∀ {actual}, state.Readback sink.placementOnly actual → post actual) :
      IO (PLift (∃ files, let actual := layout.decode absentKeys emptyMap files
        state.Readback sink.placementOnly actual ∧ post actual) ×
        Option { level : Strength // PreviewEntry sink.toCheckContext true layout.program level }) := do
    let ⟨both⟩ ← layout.publish out work maxImportDepth absentKeys emptyMap sink.frameMap
      (fun tree actual => ((state.Readback sink.placementOnly actual ∧ post actual) ∧ previewPost actual) ∧ selection tree actual)
      fun tree actual read => do
        let ⟨agreed, verified⟩ ← selected tree actual read.decoded (fun full => by
          simpa only [layout, output, graphOutput, state, OutputLayout.physical, absentKeys, emptyMap,
            GraphRealization.FullDecode, GraphRealization.physical, full, ↓reduceIte] using read) report
        return ⟨⟨⟨verified, verify verified⟩, fun mode hit =>
          (mode ▸ verified).publishPreview (machine.get hit).agreement⟩, agreed⟩
    let preview := if mode : sink.placementOnly then
      if hit : machine.isSome then
        some (show { level : Strength // PreviewEntry sink.toCheckContext true layout.program level } from
          ⟨state.layout.strength, .staged checked mode output absentKeys emptyMap (by
            obtain ⟨tree, _, ⟨_, retained⟩, _⟩ := both
            exact ⟨layout.restoredFiles tree, retained mode hit⟩)⟩)
      else none
    else none
    return (⟨by
      obtain ⟨tree, _, ⟨evidence, _⟩, _⟩ := both
      exact ⟨layout.restoredFiles tree, evidence⟩⟩, preview)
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
          exact ⟨files, (strict ▸ read).publishStartup (family strict), verified⟩)⟩⟩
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
        exact ⟨files, (strict ▸ read).publishStartup (family strict)⟩)⟩⟩

end EsmSplit.Approaches.Operations

end
