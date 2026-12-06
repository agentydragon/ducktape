import EsmSplit.ESTreeEmit
import OrderedPlan.Input
import OrderedPlan.TestSupport.CheckedArtifact
import OrderedPlan.TestSupport.SparseArtifact

/-! Test-only entry point for the checked construction and real file staging. -/

open Lean (Json toJson)
open EsmSplit EsmSplit.ModuleFiles EsmSplit.Approaches.OrderedPlan
open CoreJS (Guarantee)
open TestSupport

private def run (manifestPath out : System.FilePath) (requested : Guarantee) (checkOnly : Bool) :
    IO Unit := do
  let manifest ← readDeploymentManifest manifestPath
  let [chunk] := manifest.chunks | throw (IO.userError "the fixture requires one original module")
  let .authored spec :=
    chunk.placement | throw (IO.userError "the fixture requires an authored spec")
  unless javascriptSource chunk.sourceFile && (spec.modules.map Prod.fst).all (·.endsWith ".mjs") do
    throw (IO.userError "the fixture requires JavaScript input and .mjs output modules")
  let out ← IO.ofExcept (outputDirectory out)
  let timings := (← IO.getEnv "DEBUNDLE_LEAN_TIMINGS") == some "1"
  IO.FS.withTempDir fun work => do
      let input ← readBundle chunk.sourceFile work true timings
      let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes input.program input.source)
      let source ←
        timePhase timings "source_lowering" fun _ =>
            IO.ofExcept (CoreJS.LinkedInput.decodeSingletonSource input.program spec.entry)
      let sparse := (← IO.getEnv "DEBUNDLE_LEAN_TEST_SPARSE") == some "1"
      let (programs, check) : ESTree.Files × (Readback → IO (Except CertificationRefusal Unit)) ←
        if sparse then
          do
            let placement ←
              timePhase timings "checked_placement" fun _ =>
                  IO.ofExcept
                    (CoreJS.ResolvedPlacement.resolve source spec
                      (CoreJS.OrderPreservingSplit.requestedPlacement source))
            let built ←
              timePhase timings "checked_construction" fun _ =>
                  IO.ofExcept (CoreJS.SparseCheckedSplit.construct placement requested)
            let prepared ←
              timePhase timings "output_ast" fun _ =>
                  IO.ofExcept (SparseArtifact.prepare input.program input.source placement)
            pure
                (prepared.programs, fun readback =>
                  match SparseArtifact.verify input.program readback.files built prepared.plan with
                  | .ok _ => pure (.ok ())
                  | .error reason => pure (.error { reason }))
        else
          do
            let built ←
              timePhase timings "checked_construction" fun _ =>
                  IO.ofExcept (CoreJS.OrderPreservingSplit.checkedSplit source spec requested)
            let programs ←
              timePhase timings "output_ast" fun _ =>
                  IO.ofExcept (ESTreeEmit.programs nodes built.bundle built.plan input.source)
            pure
                (programs, fun readback =>
                  match CheckedArtifact.verify input.program readback.files built with
                  | .ok _ => pure (.ok ())
                  | .error reason => pure (.error { reason }))
      let part : OutputPart := { programs, source := input.source, input := input.input, work }
      let verified ←
        certifyOutput (α := Unit) [part] out work checkOnly timings check (some "checked_correspondence")
      IO.ofExcept (verified.mapError (·.reason))

def main (args : List String) : IO UInt32 := do
  let (level, args) := takeFlag "--require" args
  let requested := level.getD Guarantee.normalCompletion.label
  let checkOnly := args.contains "--check-output"
  let fields := [("requested", toJson requested)]
  try
    let [manifestPath, out] :=
      args.filter
        (· !=
          "--check-output") | throw (IO.userError "expected <deployment.json> <outdir> [--require LEVEL] [--check-output]")
    let guarantee ←
      match requested with
      | "all-outcomes" =>
        pure Guarantee.allOutcomes
      | "normal-completion" =>
        pure Guarantee.normalCompletion
      | _ =>
        throw (IO.userError "expected all-outcomes or normal-completion")
    run manifestPath out guarantee checkOnly
    IO.println
        (Json.mkObj
            (fields ++ [("status", toJson "certified"), ("guarantee", toJson requested)])).compress
    return 0
  catch e =>
    IO.println
        (Json.mkObj
            (fields ++
              [("status", toJson "rejected"), ("guarantee", .null),
                ("reason", toJson e.toString)])).compress
    return 1
