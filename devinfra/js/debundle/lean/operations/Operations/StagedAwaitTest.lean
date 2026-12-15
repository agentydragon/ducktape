module

import Operations.GraphReadbackTrace
import Operations.GraphRealization
import Operations.StartupTransfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def observe {p : Program} {w : World} {d : Display} (link : CheckedLink p w d)
    (live : Addr) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let trace := machineTrace 256 0 (unitsOf link.linked) link.ready
  let .normal _ paused := trace | throw (IO.userError "startup stopped")
  let [.reaction _ none (some _) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "expected a suspended await")
  let .ok .undef _ := readCell live paused | throw (IO.userError "live written before drain")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing promise")
  let out := trace.finish 256
  unless OrderedMachine.observed cells live result promise (.num 42) (.num 42) out do
    throw (IO.userError "wrong live cell, resumed write or settlement")
  let .ok () final := out | throw (IO.userError "job drain stopped")
  unless final.jobs.isEmpty do throw (IO.userError "residual jobs after drain")

/-- Both moves preserve the schedule. Only the literal initializer can
transfer directly across the scope change. The fallback cannot suspend. -/
private def check (literal : Bool) : IO Unit := do
  let seed := if literal then "40" else "39 + 1"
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
      have holds : Strength.Holds .allOutcomes (HostPromise.Worlds next.promises)
          graph.installed next.layout.installed := by
        have h := exactRun ▸ next.layout.holds
        exact GraphState.applyKeepGoing_baseline run ▸ h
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
            observe source live
            let checkpoint := checkBeforeJobs holds allowed source target 248
            unless literal do
              observe target live
              if (transferUnits next.promises source target 248).isSome then
                throw (IO.userError "unexpected direct transfer for binary initializer")
              let .fuel := Machine.runUnits .shared 256 (unitsOf source.linked) source.ready
                | throw (IO.userError "the shared machine did not stop at suspension")
              let .error "source leaves the shared machine fragment" := checkpoint
                | throw (IO.userError "accepted suspension via shared fallback")
              return
            let ⟨same⟩ ← IO.ofExcept checkpoint
            match traced : machineTrace 256 0 (unitsOf source.linked) source.ready with
            | .stopped .. => throw (IO.userError "source stopped")
            | .normal _ paused =>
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
                  let actual ← IO.ofExcept (GraphRealization.decode input next tree)
                  let program ← IO.ofExcept (LinkedInput.installTemplates actual next.templates)
                  let link ← IO.ofExcept (checkLink program)
                  observe (link.forWorld world next.startupDisplay) live
                  return .ok ()
                IO.ofExcept verdict

public def main : IO Unit := do
  check true
  check false
