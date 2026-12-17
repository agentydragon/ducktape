module

import Operations.InstalledReader
import Operations.StartupTransfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations EsmSplit.ModuleFiles

/-- Both variants start normally, leave the writer in the queue, and
update live. Only the reader of the equal-valued twin misses the write. -/
private def replay {p : Program} {w : World} {d : Display} (link : CheckedLink p w d)
    (stale : Bool) : IO Unit := do
  let exports ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some a := exports.lookup "read" | throw (IO.userError "missing read")
  let some b := exports.lookup "write" | throw (IO.userError "missing write")
  let .ok () s := beforeJobs w d 256 p | throw (IO.userError "module evaluation stopped")
  let .ok (.obj reader) _ := readCell a s | throw (IO.userError "missing exported reader")
  let .ok (.obj writer) _ := readCell b s | throw (IO.userError "missing exported writer")
  let [.reaction .fulfill (some _) (some (.obj handler)) (.num 2)] := s.jobs.toList
    | throw (IO.userError "missing queued write")
  let some (.closure _ closed _) := (s.objAt writer).bind Obj.code | throw (IO.userError "missing closure")
  let some live := closed.vars.lookup "live" | throw (IO.userError "missing writer capture")
  let ⟨captured, _⟩ ← IO.ofExcept (InstalledReader.readerCell s reader)
  unless handler == writer && (captured != live) == stale do
    throw (IO.userError "unexpected handler or capture")
  let .ok (.num 1) _ := Machine.call 7 (.obj reader) .undef [] s | throw (IO.userError "wrong initial read")
  let .fuel := Machine.drainJobs 256 0 s | throw (IO.userError "missing job budget went unnoticed")
  let .ok () t := Machine.runProgram w d 256 p | throw (IO.userError "startup stopped")
  let .ok (.num 2) _ := readCell live t | throw (IO.userError "writer missed its capture")
  let .ok value _ := Machine.call 7 (.obj reader) .undef [] t | throw (IO.userError "post-job read stopped")
  unless value == Val.num (if stale then 1 else 2) do throw (IO.userError "wrong post-job read")

private def stage (root : System.FilePath) (other : Option Readback) : IO Readback := do
  let stale := other.isNone
  let text := "let live = 1; let twin = 1; const read = () => " ++ (if stale then "twin" else "live") ++
    "; function write(value) { live = value; } const done = Promise.resolve(2).then(write); export { read, write };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let ops := [Operation.move ⟨entry.name, "pair.mjs", [0, 1, 2, 3, 4], .exact []⟩,
    .rename ⟨"pair.mjs", "read", "readCurrent"⟩, .rename ⟨"pair.mjs", "write", "setCurrent"⟩]
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let promises := [HostPromise.ecmascript]
  let ⟨admitted⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.ecmascript.satisfied_specialize ECMAScriptStartup.world) promises)
  match initialized : GraphState.init promises entry.name input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    match accepted : applyAll (·.apply · []) graph ops with
    | .error why => throw (IO.userError (toString why))
    | .ok next =>
      unless next.layout.strength == .allOutcomes && ["readCurrent", "setCurrent"].all
          (fun name => next.startupDisplay.any (·.2 == name)) do
        throw (IO.userError "missing exact move or rename")
      let parts ← next.checked.parts.mapM fun part => do
        let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          next.nodes part.file.source (some part.file.name) part.renames.display)
        pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
                renames := part.renames } : OutputPart)
      let verdict ← certifyOutput parts (root / "out") (root / "work") fun tree => do
        let ⟨physical⟩ ← IO.ofExcept (GraphRealization.check input graph next tree)
        have files := physical.strict initialized accepted
        let ⟨output, installed, _⟩ ← IO.ofExcept files.output
        let target := (← IO.ofExcept (checkLink output)).forWorld world next.startupDisplay
        replay target stale
        match other with
        | none =>
          let .error "different writer cell" := InstalledReader.check target entry.name "read" "write"
              255 (.num 1) (.num 2) | throw (IO.userError "accepted an unrelated writer capture")
          pure ()
        | some redirected =>
          let .error "pair.mjs: emitted syntax differs from original closure unit 2" :=
              GraphRealization.check input graph next redirected
            | throw (IO.userError "expected the reread checker to reject a different reader")
          have allowed : HostPromise.Worlds next.promises world := by
            rw [(GraphState.applyAll_context accepted).2.2, GraphState.init_promises initialized]
            exact admitted
          let links ← IO.ofExcept (checkProbePair next.installed next.layout.installed)
          let source := links.before.forWorld world next.startupDisplay
          let candidate := links.after.forWorld world next.startupDisplay
          let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs allowed source candidate 248
            (some ⟨links, next.layout.proof⟩))
          match found : next.before.modules.find? (·.name == entry.name) with
          | none => throw (IO.userError "missing original module")
          | some original =>
            let ⟨_, _, _, ⟨run⟩⟩ ← IO.ofExcept (InstalledReader.check source original.name "read" "write"
              255 (.num 1) (.num 2))
            have moved := InstalledReader.Run.transfer files installed source target same
              (List.mem_of_find?_eq_some found) run
            have _normal := moved.completed
            have _reads := moved.delivery.reads 0
            replay source false
        return .ok tree
      IO.ofExcept verdict

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let redirected ← stage (root / "redirected") none
  discard <| stage (root / "original") (some redirected)
