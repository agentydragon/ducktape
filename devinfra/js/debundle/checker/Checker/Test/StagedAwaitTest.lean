module

import Checker.Graph.Readback.Trace
import Checker.Graph.Realization
import Checker.SuspendExchange
import Checker.Startup.Transfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input
import EsmSplit.CoreJS.KeyLookup

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def observe {w : World} (cells : EntryExports.Bindings) (live : Addr) (paused : State w) :
    IO {ids : Addr × Addr //
      SuspendExchange.waiting paused ids.1 ids.2 false = true ∧
      OrderedMachine.observed cells live ids.1 ids.2 (.num 42) (.num 42)
        (Machine.drainJobs 256 256 paused) = true} := do
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let [.reaction _ none (some _) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "expected a suspended await")
  let .ok .undef _ := readCell live paused | throw (IO.userError "live written before drain")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing promise")
  let .fuel := Machine.drainJobs 256 0 paused
    | throw (IO.userError "completed a pending await without a job budget")
  let .isTrue saved := (inferInstance : Decidable (SuspendExchange.waiting paused result promise false = true))
    | throw (IO.userError "wrong saved handler")
  let out := Machine.drainJobs 256 256 paused
  let .isTrue done := (inferInstance : Decidable
      (OrderedMachine.observed cells live result promise (.num 42) (.num 42) out = true))
    | throw (IO.userError "wrong live cell, resumed write or settlement")
  let .ok () final := out | throw (IO.userError "job drain stopped")
  unless final.jobs.isEmpty do throw (IO.userError "residual jobs after drain")
  return ⟨(result, promise), saved, done⟩

/-- Both initializers transfer across the scope change with the
continuation still in the job queue. -/
private def check (seed : String) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("const seed = " ++ seed ++ "; export var live; " ++
     "async function start() { const delta = await Promise.resolve(2); live = seed + delta; return live; } " ++
     "export const result = start();"))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let promises := [HostPromise.ecmascript]
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨admitted⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) promises)
  let move := Operation.move ⟨entry.name, "seed.mjs", [0], .exact []⟩
  match initialized : GraphState.init promises entry.name input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match run : applyKeepGoing step (graph, #[]) [move] with
    | (_, bad :: _) => throw (IO.userError bad.refusal.reason)
    | ((next, _), []) =>
      let .isTrue exactRun := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
        | throw (IO.userError "missing all-outcomes proof")
      have allowed : HostPromise.Worlds next.promises world := by
        rw [(GraphState.applyKeepGoing_context run).2, GraphState.init_promises initialized]
        exact admitted
      let source := (← IO.ofExcept (checkLink graph.installed)).forWorld world next.startupDisplay
      let target := (← IO.ofExcept (checkLink next.layout.installed)).forWorld world next.startupDisplay
      match found : graph.before.modules.find? (·.name == entry.name) with
      | none => throw (IO.userError "missing entry")
      | some original =>
        match resolved : EntryExports.resolve original.name source.linked with
        | .error why => throw (IO.userError why)
        | .ok cells =>
          match lookup : cells.lookup "live" with
          | none => throw (IO.userError "missing live binding")
          | some live =>
            let pair : CheckedProbePair next.installed next.layout.installed :=
              ⟨(← IO.ofExcept next.originalLink).link, ← IO.ofExcept next.layout.link⟩
            let some ⟨family⟩ := (⟨pair, next.layout.proof⟩ : CheckedSchedule _ _ _).checkedFor?
              | throw (IO.userError "missing all-budget machine evidence")
            have baseline := GraphState.applyKeepGoing_baseline run
            have same := baseline ▸ family.before world allowed next.startupDisplay 256
            match traced : machineTrace 256 0 (unitsOf source.linked) source.ready with
            | .stopped .. => throw (IO.userError "source stopped")
            | .normal _ paused =>
              let ⟨ids, saved, done⟩ ← observe cells live paused
              let parts ← next.checked.parts.mapM fun part => do
                let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
                  next.nodes part.file.source (some part.file.name) part.renames.display)
                pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
                        renames := part.renames } : EsmSplit.ModuleFiles.OutputPart)
              IO.FS.withTempDir fun root => do
                let verdict ← EsmSplit.ModuleFiles.certifyOutput parts (root / "out") (root / "work") fun tree => do
                  let ⟨checked⟩ ← IO.ofExcept (GraphRealization.check input graph next tree)
                  have trace : (machineTrace 256 0 (unitsOf source.linked) source.ready).thenRun (pure ()) =
                      .ok () paused := by rw [traced]; rfl
                  have ⟨_installed, _readback⟩ := GraphState.applyKeepGoing_startupReadback
                    initialized run checked.decoded source target (fuel := 256) same
                    (ending := .ok ()) (final := paused) trace (original := original)
                    (List.mem_of_find?_eq_some found) (cells := cells) resolved (CoreJS.lookup_mem lookup)
                  have units : SuspendExchange.startup source 256 = SuspendExchange.startup target 256 := by
                    simpa only [beforeJobs, M.bind_apply, source.equation, target.equation, SuspendExchange.startup]
                      using same
                  have _delivery := SuspendExchange.staged initialized run exactRun checked.decoded source target
                    units (List.mem_of_find?_eq_some found) resolved (machineTrace_normal traced) saved done
                  -- Independently execute the program reconstructed from the physical output.
                  let actual ← IO.ofExcept (GraphRealization.decode input next tree)
                  let program ← IO.ofExcept (LinkedInput.installTemplates actual next.templates)
                  let link := (← IO.ofExcept (checkLink program)).forWorld world next.startupDisplay
                  let published ← IO.ofExcept (EntryExports.resolve program.entry link.linked)
                  let .normal _ ended := machineTrace 256 0 (unitsOf link.linked) link.ready
                    | throw (IO.userError "installed program stopped")
                  discard <| observe published live ended
                  return .ok ()
                IO.ofExcept verdict

public def main : IO Unit := do
  check "40"
  check "39 + 1"
