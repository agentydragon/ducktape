module

import Cli.Application.Profile
public import Cli.Application.Startup
public import Cli.Application.Publish
public import Checker.Graph.Output
public import Checker.Graph.Realization
public import Checker.Graph.Trace
public import Checker.SpecComments
public import Checker.UnitTrace

public section

open Debundle.Request Debundle.Checker EsmSplit

open Lean (Json)

namespace Debundle.Cli

/-- The files that were written hold the requested moves, keep each original
module's public exports, and start up like the original in every world that
meets the assumptions named by `--host-promise`. Without `placementOnly` they
also start up normally. -/
structure Publication (placementOnly : Bool) (input : GraphInput) (initial final : GraphState)
    (accepted : List Operation) (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  full : input.standIns = []
  decoded : actual = GraphRealization.decode input final tree
  realized : GraphRealization.Realized input initial final accepted tree
  exports : PreservesPublicExports initial.before.modules initial.installed final.layout.installed
  published : final.Published placementOnly actual

/-- The AST route has no files to reread. A physical result must retain
the readback of the same checked graph, including for a deployment replay. -/
inductive StartupEntry (context : CheckContext) : Bool → CoreJS.Program → Json → Prop where
  | ast (graph : ReportedGraph context) (matched : MatchedStartup graph.val.promises graph.val.installed
      graph.val.layout.installed graph.val.startupDisplay) :
      StartupEntry context false graph.val.checked.program context.normalStartup
  | staged (graph : ReportedGraph context) (selected : context.deployment.startup? = none)
      (output : OutputLayout.For graph.val) (keys : List CoreJS.SharedMeta) (emptyMap staticResolve : Bool)
      (read : ∃ files input initial ops tree,
        Publication false input initial graph.val ops tree (output.val.decode keys emptyMap staticResolve files)) :
      StartupEntry context true output.val.program context.normalStartup
  | replay (graph : ReportedGraph context) {d : WindowDeployment} (selected : context.deployment.startup? = some d)
      (startup : DeploymentStartup graph.val.promises d graph.val.installed graph.val.checked.program
        graph.val.templates graph.val.startupDisplay)
      (output : OutputLayout.For graph.val) (keys : List CoreJS.SharedMeta) (emptyMap staticResolve : Bool)
      (both : ∃ files, let actual := output.val.decode keys emptyMap staticResolve files
        (∃ input initial ops tree, Publication false input initial graph.val ops tree actual) ∧ startup.Verified actual) :
      StartupEntry context true output.val.program (startup.report (output.val.decode keys emptyMap staticResolve) (by
        obtain ⟨files, _, verified⟩ := both
        exact ⟨files, verified⟩))

/-- Without a startup check. A stand-in input has no file-level placement claim,
so only `--equivalence-only`, which refuses stand-ins, promises one. -/
inductive PreviewEntry (context : CheckContext) : CoreJS.Program → Prop where
  | staged (graph : ReportedGraph context) (output : OutputLayout.For graph.val) (keys : List CoreJS.SharedMeta) (emptyMap staticResolve : Bool)
      (files : ∃ files, let actual := output.val.decode keys emptyMap staticResolve files
        graph.val.Published true actual ∧ (context.goal = .equivalence →
          ∃ input initial ops tree, Publication true input initial graph.val ops tree actual)) :
      PreviewEntry context output.val.program

/-- Strict success requires its certificate. Other goals have no way to request one. -/
structure Completion (context : CheckContext) (physical : Bool) where
  program : CoreJS.Program
  preview : context.goal.skipStartup = true → physical = true → PreviewEntry context program
  startup : context.goal.skipStartup = false → { json : Json // StartupEntry context physical program json }

/-- All consumers use the same staged tree and the same finished decoder result. -/
private structure StageEvidence (state : GraphState) (placementOnly : Bool)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop)
    (post : Except String CoreJS.Program → Prop)
    (tree : ModuleFiles.Readback) (actual : Except String CoreJS.Program) : Prop where
  agreed : selection tree actual
  published : state.Published placementOnly actual
  verified : post actual

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
def publishGraph (sink : ReportSink) (checked : ReportedGraph sink.toCheckContext) (input : GraphInput)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (parsed : Option NativeJs.ResolvedProgram := none)
    (initial : GraphState) (accepted : List Operation)
    (selection : ModuleFiles.Readback → Except String CoreJS.Program → Prop)
    (selected : ∀ tree actual, actual = .ok checked.val.checked.program →
      (input.standIns = [] → GraphRealization.FullDecode input checked.val tree actual) → GraphReport sink.toCheckContext checked.val →
      Except String (PLift (selection tree actual ∧ checked.val.Readback sink.goal.skipStartup actual)))
    (physical : ∀ tree actual, selection tree actual → input.standIns = [] →
      GraphRealization.Realized input initial checked.val accepted tree ∧
      PreservesPublicExports initial.before.modules initial.installed checked.val.layout.installed)
    (comments : SpecComments.Comments := {}) : IO (Completion sink.toCheckContext true) := do
  let ⟨complete⟩ ← show IO (PLift (sink.goal ≠ .preview → input.standIns = [])) from do
    if full : input.standIns = [] then return ⟨fun _ => full⟩
    if preview : sink.goal = .preview then return ⟨fun other => (other preview).elim⟩
    throw (IO.userError s!"{sink.goal.label} publication requires fully lowered input")
  let state := checked.val
  let report := checked.property
  let parts ← IO.ofExcept (graphOutputParts state parsed comments)
  let output := graphOutput input state parts
  let sharedMeta := input.sharedMeta
  let emptyMap := input.emptyMap
  let staticResolve := input.staticResolve
  let layout := output.val
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : ∀ {actual}, state.Readback sink.goal.skipStartup actual → post actual) :
      IO (PLift (∃ files, let actual := layout.decode sharedMeta emptyMap staticResolve files
        state.Published sink.goal.skipStartup actual ∧ (sink.goal ≠ .preview →
          ∃ tree, Publication sink.goal.skipStartup input initial state accepted tree actual) ∧ post actual)) := do
    let ⟨both⟩ ← timedStage "publish" fun _ => layout.publish out work maxImportDepth sharedMeta emptyMap staticResolve sink.frameMap
      (StageEvidence state sink.goal.skipStartup selection post)
      fun tree actual read => do
        let ⟨agreed, verified⟩ ← selected tree actual read.decoded (fun full => by
          simpa only [layout, output, graphOutput, state, OutputLayout.physical, sharedMeta, emptyMap, staticResolve,
            GraphRealization.FullDecode, GraphRealization.physical, full, ↓reduceIte] using read) report
        return ⟨agreed, verified.publish, verify verified⟩
    return ⟨by
      obtain ⟨tree, _, evidence⟩ := both
      refine ⟨layout.restoredFiles tree, evidence.published, ?_, evidence.verified⟩
      intro certified
      obtain ⟨realized, exports⟩ := physical _ _ evidence.agreed (complete certified)
      exact ⟨tree, complete certified, evidence.published.decoded.trans realized.decoded.symm, realized, exports,
        evidence.published⟩⟩
  have strictGoal (strict : sink.goal.skipStartup = false) : sink.goal ≠ .preview := fun h => by
    rw [h] at strict; contradiction
  have preview {post : Except String CoreJS.Program → Prop} (staged : ∃ files, let actual := layout.decode sharedMeta emptyMap staticResolve files
      state.Published sink.goal.skipStartup actual ∧ (sink.goal ≠ .preview →
        ∃ tree, Publication sink.goal.skipStartup input initial state accepted tree actual) ∧ post actual)
      (mode : sink.goal.skipStartup = true) : PreviewEntry sink.toCheckContext layout.program :=
    .staged checked output sharedMeta emptyMap staticResolve (by
      obtain ⟨files, published, whole, _⟩ := staged
      rw [mode] at published whole
      refine ⟨files, published, fun equivalence => ?_⟩
      obtain ⟨tree, publication⟩ := whole (by rw [equivalence]; decide)
      exact ⟨input, initial, accepted, tree, publication⟩)
  match selectedDeployment : sink.deployment.startup? with
  | some d =>
    have deploymentIsWindow : sink.deployment = .window d :=
      Deployment.startup_eq_window selectedDeployment
    have source : Option (ReferenceExecution state.promises state.installed state.startupDisplay
        ((CoreJS.HostPromise.premisesFor state.promises).startupWorld d.world) referenceFuel) := by
      simpa [SourceRun, Deployment.world, deploymentIsWindow] using checked.source
    let startup ← state.boundedDeploymentStartup d sink.budgetMs source
    let ⟨published⟩ ← stage startup.Verified fun read => startup.readback read.decoded
    return ⟨layout.program, fun mode _ => preview (post := startup.Verified) published mode, fun strict =>
      ⟨startup.report (layout.decode sharedMeta emptyMap staticResolve) (by
        obtain ⟨files, _, _, verified⟩ := published
        exact ⟨files, verified⟩),
        .replay checked selectedDeployment startup output sharedMeta emptyMap staticResolve (by
          obtain ⟨files, _, whole, verified⟩ := published
          obtain ⟨tree, publication⟩ := whole (strictGoal strict)
          exact ⟨files, ⟨input, initial, accepted, tree, strict ▸ publication⟩, verified⟩)⟩⟩
  | none =>
    let ⟨published⟩ ← stage (fun _ => True) fun _ => trivial
    return ⟨layout.program, fun mode _ => preview (post := fun _ => True) published mode, fun strict =>
      ⟨sink.toCheckContext.normalStartup, .staged checked selectedDeployment output sharedMeta emptyMap staticResolve (by
        obtain ⟨files, _, whole, _⟩ := published
        obtain ⟨tree, publication⟩ := whole (strictGoal strict)
        exact ⟨files, input, initial, accepted, tree, strict ▸ publication⟩)⟩⟩

end Debundle.Cli

end
