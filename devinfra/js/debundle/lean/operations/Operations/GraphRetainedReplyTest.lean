module

import Operations.GraphRetainedReply
import Operations.GraphRetainedReplyReadback
import Operations.GraphRealization
import Operations.NormalExport
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import Lean.Data.Json
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private abbrev replyWorldWithObserveReply (throwReply observeReply : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "register", state => some (.identity "register", state)
    | .binding "observe", state => some (.identity "observe", state)
    | _, _ => none
  talk := fun
    | .host "register" _ [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], state ++ ["register"])
    | .host "observe" _ [.prim (.bool true)] false, state =>
      (.done (.prim (.bool observeReply)), state ++ ["observe"])
    | .threw _, state =>
      if throwReply then (.throw (.prim (.str "registration failed")), state ++ ["callback-threw"])
      else (.done (.prim (.bool true)), state ++ ["callback-threw"])
    | _, state => (.unknown "unexpected retained-reply conversation", state)

private abbrev replyWorld (throwReply : Bool) : World :=
  replyWorldWithObserveReply throwReply true

private abbrev noReentryWorld : World where
  σ := List String
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "register", state => some (.identity "register", state)
    | _, _ => none
  talk := fun
    | .host "register" _ [.handle _] false, state =>
      (.done (.prim (.bool true)), state ++ ["register"])
    | _, state => (.unknown "unexpected non-reentrant registration", state)

private abbrev finiteReplyWorld (throwMiddle : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "first", state => some (.identity "first", state)
    | .binding "middle", state => some (.identity "middle", state)
    | .binding "last", state => some (.identity "last", state)
    | .binding "record", state => some (.identity "record", state)
    | _, _ => none
  talk := fun
    | .host "first" _ [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], state ++ ["first"])
    | .host "middle" _ [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], state ++ ["middle"])
    | .host "last" _ [.prim (.bool value)] false, state =>
      (.done (.prim (.bool value)), state ++ [if value then "last:true" else "last:false"])
    | .host "record" _ [.prim (.bool value)] false, state =>
      (.done (.prim .undef), state ++ [if value then "argument:true" else "argument:false"])
    | .threw _, state =>
      if throwMiddle && state.contains "middle" then
        (.throw (.prim (.str "middle failed")), state ++ ["middle-callback-threw"])
      else
        (.done (.prim (.bool true)), state ++
          [if state.contains "middle" then "middle-callback-threw" else "first-callback-threw"])
    | _, state => (.unknown "unexpected finite-reply conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private structure InitializedGraph where
  entry : String
  input : GraphInput
  state : GraphState
  initialized : GraphState.init [] entry input = .ok state

private def parseInitializedGraph (source : String) : IO InitializedGraph := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init [] file.name input with
  | .error why => throw (IO.userError (toString why))
  | .ok state => return ⟨file.name, input, state, initialized⟩


private def changedFalseBranch (candidate : Program) : Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "entry.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        match stmt with
        | .ite (.var "result") yes _ => (id, .ite (.var "result") yes (.expr .undef))
        | _ => (id, stmt) } }

private def changedThirdArgument (candidate : Program) : Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "entry.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        match stmt with
        | .decl .const name (.call callee [_]) =>
          if name == "lastResult" then (id, .decl .const name (.call callee [.bool false])) else (id, stmt)
        | _ => (id, stmt) } }

private def droppedLiveWrite (candidate : Program) : Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "callback.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        match stmt with
        | .funDecl (.mk name kind self params body) =>
          (id, .funDecl (.mk name kind self params (body.map fun inner =>
            match inner with
            | .expr (.assign (.var "live") _) => .expr .undef
            | _ => inner)))
        | _ => (id, stmt) } }

private def finiteReplySource : String :=
  "export let firstState = false; " ++
    "function firstCallback(next) { firstState = next; return firstLater; let firstLater = false; } " ++
    "const savedFirst = first; const spare = 1; export let argument = false; " ++
    "function middleCallback(next) { argument = next; record(argument); return middleLater; let middleLater = false; } " ++
    "const savedMiddle = middle; const spareTwo = 2; const savedLast = last; " ++
    "const firstResult = savedFirst(firstCallback); const betweenFirst = firstState; " ++
    "const middleResult = savedMiddle(middleCallback); const betweenMiddle = argument; " ++
    "export const lastResult = savedLast(argument); export const finalArgument = argument;"

private def retainedCrossingSource : String :=
  "export let live = false; export function writeLive(next) { live = next; } " ++
    "export let prefix = false; " ++
    "function markPrefix() { prefix = true; } const prefixResult = markPrefix(); " ++
    "function reader(next) { writeLive(next); return localLater; let localLater = false; } " ++
    "const savedRegister = register; export const sampled = live; " ++
    "export const result = savedRegister(reader); export const finalSample = sampled;"

private def finiteReplyOperations (entry : String) : List Operation :=
  [.move ⟨entry, "callback.mjs", [0, 1], .exact []⟩,
   .move ⟨entry, "saved.mjs", [2], .exact []⟩]

private def finiteReplyNormalHistory : List String :=
  ["first", "first-callback-threw", "middle", "argument:true", "middle-callback-threw", "last:true"]

private def finiteReplyThrowHistory : List String :=
  ["first", "first-callback-threw", "middle", "argument:true", "middle-callback-threw"]

private def finiteReplyObservationJson : Lean.Json :=
  Lean.Json.mkObj [
    ("normalHistory", .arr (finiteReplyNormalHistory.map Lean.Json.str).toArray),
    ("throwHistory", .arr (finiteReplyThrowHistory.map Lean.Json.str).toArray),
    ("normalExports", Lean.Json.mkObj [
      ("firstState", .bool true), ("argument", .bool true),
      ("lastResult", .bool true), ("finalArgument", .bool true)]),
    ("throwArgumentMutation", .bool true),
    ("throwLastResultInitialized", .bool false),
    ("throwReachedLastRequest", .bool false)]

private structure SuccessfulTraceResult (p : Program) (w : World) (units : List LinkedUnit)
    (state : State w) where
  rest : List LinkedUnit
  finalState : State w
  checkpoints : List (ReplyCheckpoint p [] callFn 96)
  trace : SuccessfulReplyPrefix p [] callFn 96 units state rest finalState checkpoints

private def traceSuccessfulRequests {p : Program} {w : World} (units : List LinkedUnit)
    (state : State w) (cursor : AfterPrefix p [] callFn 96 units state) (remaining : Nat) :
    IO (SuccessfulTraceResult p w units state) :=
  match remaining with
  | 0 => pure ⟨units, state, [], .stop cursor⟩
  | remaining + 1 =>
    match units with
    | [] => throw (IO.userError "the schedule ended before all requested replies")
    | unit :: rest => do
      match checked : directInitializer? state unit with
      | some site =>
        match response : callFn 98 site.callee .undef [site.argument]
            { state with region := site.id + 1 } with
        | .ok value next =>
          match resumed : site.pending.resume value next with
          | .ok () after => do
            let nextCursor : AfterPrefix p [] callFn 96 rest after := by
              apply cursor.resume checked
              simp only [OpenCall.invoke, TerminalCall.pending, M.bind_apply, response]
              exact resumed
            let tail ← traceSuccessfulRequests rest after nextCursor remaining
            pure ⟨tail.rest, tail.finalState,
              ⟨unit, rest, state, site, cursor, checked⟩ :: tail.checkpoints,
              .reply cursor checked response resumed tail.trace⟩
          | .throw _ _ => throw (IO.userError "a request continuation threw during its resumption")
          | .unknown _ _ => throw (IO.userError "a request continuation became unknown")
          | .fuel => throw (IO.userError "a request continuation exhausted evaluator fuel")
          | .violated _ => throw (IO.userError "a request continuation violated a premise")
        | .throw _ _ => throw (IO.userError "a request threw before the successful prefix ended")
        | .unknown _ _ => throw (IO.userError "a request became unknown before the successful prefix ended")
        | .fuel => throw (IO.userError "a request exhausted evaluator fuel")
        | .violated _ => throw (IO.userError "a request violated a premise")
      | none =>
        match ran : DirectCallSchedule.run callFn 100 [unit] state with
        | .ok () next => do
          let tail ← traceSuccessfulRequests rest next (cursor.runUnit ran) (remaining + 1)
          pure ⟨tail.rest, tail.finalState, tail.checkpoints, .runUnit cursor checked ran tail.trace⟩
        | .throw _ _ => throw (IO.userError "an ordinary evaluator unit threw in the prefix")
        | .unknown _ _ => throw (IO.userError "an ordinary evaluator unit became unknown")
        | .fuel => throw (IO.userError "an ordinary evaluator unit exhausted evaluator fuel")
        | .violated _ => throw (IO.userError "an ordinary evaluator unit violated a premise")
termination_by units.length
decreasing_by all_goals simp_wf

private structure ReachedRegistration (p : Program) (w : World) (display : Display) where
  site : TerminalCall
  suffix : List LinkedUnit
  atCall : State w
  hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 suffix) atCall
  callee : site.callee = .host "register"
  address : Addr
  argument : site.argument = .obj address
  route : hostFallback atCall "register" address
  object : Obj
  allocated : atCall.objAt address = some object

private structure DecodedBatchReadback (state : GraphState) where
  actual : Except String Program
  readback : state.Readback false actual

private def findRegistration {p : Program} {w : World} {display : Display}
    (linked : CheckedLink p w display) (root : linked.ready.region = 0) :
    (pre : List LinkedUnit) → (state : State w) →
      (prefixRun : DirectCallSchedule.run callFn 100 pre linked.ready = .ok () state) →
      (units : List LinkedUnit) →
      (cut : executableUnits linked = pre ++ units) → IO (ReachedRegistration p w display)
  | _, _, _, [], _ => throw (IO.userError "no reachable register(callback) initializer")
  | pre, state, prefixRun, unit :: rest, cut => do
    match checked : directInitializer? state unit with
    | some site =>
      if callee : site.callee = .host "register" then
        match argument : site.argument with
        | .obj address =>
          let atCall := { state with region := site.id + 1 }
          if route : hostFallback atCall "register" address then
            match allocated : atCall.objAt address with
            | some object =>
              have hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 rest) atCall := by
                obtain ⟨env, x, f, arg, callShape, suspended⟩ :=
                  suspend_checked (dispatch := callFn) (n := 96) prefixRun checked rest
                refine ⟨linked, pre, env, x, .var f, [.var arg], rest, root, ?_, suspended⟩
                change executableUnits linked = _
                rw [cut, callShape]
              return ⟨site, rest, atCall, hit, callee, address, argument, route, object, allocated⟩
            | none => throw (IO.userError "the callback object was not live")
          else throw (IO.userError "the registration did not take the retained host route")
        | _ => throw (IO.userError "the reached initializer did not pass a callback object")
    | none => pure ()
    match ran : DirectCallSchedule.run callFn 100 [unit] state with
    | .ok () next =>
      have nextPrefix : DirectCallSchedule.run callFn 100 (pre ++ [unit]) linked.ready = .ok () next := by
        rw [CoreJS.HoistedFunctionLink.run_append]
        simp only [M.bind_apply, prefixRun, ran]
      have nextCut : executableUnits linked = (pre ++ [unit]) ++ rest := by
        rw [cut]
        simp [List.append_assoc]
      findRegistration linked root (pre ++ [unit]) next nextPrefix rest nextCut
    | _ => throw (IO.userError "a unit before register(callback) did not complete")
termination_by _ _ _ units _ => units.length

private def reachRegistration (program : Program) {w : World} {display : Display} :
    IO (ReachedRegistration program w display) := do
  let checked ← IO.ofExcept (checkLink program)
  let linked := checked.forWorld w display
  if root : linked.ready.region = 0 then
    return ← findRegistration linked root [] linked.ready rfl (executableUnits linked) rfl
  else throw (IO.userError "the registration fixture did not link at its root")

private def crossingAfterRegistration? (program : Program) : Option Program := do
  let module ← program.modules.find? (·.name == program.entry)
  let sample ← module.body.find? fun (_, stmt) =>
    match stmt with
    | .decl .const "sampled" (.var "live") => true
    | _ => false
  let remaining := module.body.filter (·.1 != sample.1)
  let resultPosition ← remaining.findIdx? fun (_, stmt) =>
    match stmt with
    | .decl .const "result" (.call _ _) => true
    | _ => false
  let reordered := remaining.take (resultPosition + 1) ++ [sample] ++ remaining.drop (resultPosition + 1)
  let body := reordered
  let modules := program.modules.map fun current =>
    if current.name == program.entry then { current with body } else current
  return { program with modules }

private def checkActualWorld (graph : GraphState) (output : Program) (display : Display)
    (expectedCallbackName : Option String) (throwReply : Bool)
    (reached : ReachedRegistration graph.installed (replyWorld throwReply) display) : IO Unit := do
  if reached.suffix.isEmpty then throw (IO.userError "the reached host call has no suffix")
  let actual := runProgram (replyWorld throwReply) display 100 output
  let some cells := exports (replyWorld throwReply) output | throw (IO.userError "missing moved exports")
  let some live := cells.lookup "live" | throw (IO.userError "missing live-cell export")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing suffix export")
  let some observed := cells.lookup "observed" | throw (IO.userError "missing second-interaction export")
  let some original := exports (replyWorld throwReply) graph.installed
    | throw (IO.userError "missing source exports")
  unless original.lookup "live" == some live do
    throw (IO.userError "the callback write moved to a different public cell")
  let callbackNameCell ← match expectedCallbackName with
    | none => pure none
    | some _ =>
      let some address := cells.lookup "callbackName"
        | throw (IO.userError "missing callback-name export")
      pure (some address)
  -- Call the handed function again, after the successful suffix or the
  -- registration throw. Its TDZ failure comes after the write to live.
  let checkLater {w : World} (final : State w) : IO Unit := do
    let some callback := final.world.handed[0]? | throw (IO.userError "missing retained callback")
    unless callback == reached.address do
      throw (IO.userError "the retained handle points at another object")
    let .throw (.error .reference _) later := callFn 100 (.obj callback) .undef [.bool false] final
      | throw (IO.userError "later call did not reach the callback's TDZ")
    unless later.cellAt live == some ⟨some (.bool false), true⟩ &&
        later.cellAt seen == final.cellAt seen && later.cellAt observed == final.cellAt observed do
      throw (IO.userError "later callback lost the live cell or changed a snapshot")
  match throwReply, actual with
  | false, .ok () final =>
    unless (final.world.state : List String) == ["register", "callback-threw", "observe"] &&
        !final.world.handed.isEmpty do
      throw (IO.userError "the normal reply lost the reentrant and suffix interactions")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨some (.bool true), false⟩ &&
        final.cellAt observed == some ⟨some (.bool true), false⟩ &&
        final.cellAt reached.site.result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "normal reentry lost its live export, second interaction, or abrupt suffix")
    if let some expected := expectedCallbackName then
      checkLater final
      unless callbackNameCell.any (fun address => final.cellAt address == some ⟨some (.str expected), true⟩) do
        throw (IO.userError "normal callback did not observe its renamed function name")
    let mutant := changedFalseBranch output
    match runProgram (replyWorld throwReply) display 100 mutant with
    | .ok () next =>
      unless (next.world.state : List String) == (final.world.state : List String) &&
          !next.world.handed.isEmpty &&
          next.cellAt live == final.cellAt live && next.cellAt seen == final.cellAt seen &&
          next.cellAt observed == final.cellAt observed do
        throw (IO.userError "the unobserved false-branch edit changed the actual dialogue")
    | _ => throw (IO.userError "the unobserved false-branch edit changed the ending")
    match checkMoveSchedule [] graph.installed mutant true with
    | .error _ => pure ()
    | .ok _ => throw (IO.userError "the checked move accepted the changed false branch")
    match runProgram (replyWorldWithObserveReply false false) display 100 output with
    | .ok () ignoredReply =>
      unless (ignoredReply.world.state : List String) == (final.world.state : List String) &&
          !ignoredReply.world.handed.isEmpty &&
          ignoredReply.cellAt live == final.cellAt live &&
          ignoredReply.cellAt seen == final.cellAt seen &&
          ignoredReply.cellAt observed == final.cellAt observed do
        throw (IO.userError "changing the ignored observe reply altered interaction history or exports")
    | _ => throw (IO.userError "changing the ignored observe reply changed completion")
  | true, .throw (.str "registration failed") final =>
    unless (final.world.state : List String) == ["register", "callback-threw"] &&
        !final.world.handed.isEmpty &&
        final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨none, false⟩ &&
        final.cellAt observed == some ⟨none, false⟩ &&
        final.cellAt reached.site.result == some ⟨none, false⟩ do
      throw (IO.userError "the host throw lost reentrant state or ran the suffix")
    if let some expected := expectedCallbackName then
      checkLater final
      unless callbackNameCell.any (fun address => final.cellAt address == some ⟨some (.str expected), true⟩) do
        throw (IO.userError "throwing callback did not preserve its renamed function name")
    let mutant := droppedLiveWrite output
    match runProgram (replyWorld throwReply) display 100 mutant with
    | .throw (.str "registration failed") dropped =>
      unless (dropped.world.state : List String) == ["register", "callback-threw"] &&
          dropped.cellAt live == some ⟨some (.bool false), true⟩ &&
          dropped.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "the dropped callback write did not change the public readback")
    | _ => throw (IO.userError "the dropped callback write changed the abrupt completion")
    match checkMoveSchedule [] graph.installed mutant true with
    | .error _ => pure ()
    | .ok _ => throw (IO.userError "the checked move accepted a dropped callback write")
  | _, _ => throw (IO.userError "the moved graph reached the wrong retained-reply outcome")

private def checkStrictWorld (graph moved : GraphState) {ops : List Operation}
    (accepted : applyAll (·.apply · []) graph ops = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let display := moved.startupDisplay
  let reached ← reachRegistration graph.installed (w := replyWorld throwReply) (display := display)
  let _universal := GraphState.applyAll_retainedReplies accepted ordered display reached.hit
    reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved.layout.installed display none throwReply reached

private def printedBatchReadback {ps entry input} {graph moved : GraphState}
    (initialized : GraphState.init ps entry input = .ok graph)
    {ops : List Operation} {moves : List MoveOperation} {imports : List (String × List String)}
    {renamed : RenameOperation}
    {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
      ((moved, levels), refused))
    (acceptedSubset : acceptedOperations ops refused = [.batch moves imports, .rename renamed])
    (ordered : (moved.layout.proof matches .ordered _) = true)
    (admitted : HostPromise.Worlds ps (replyWorld false)) :
    IO (DecodedBatchReadback moved) := do
  let checked := moved.checked
  have kept : acceptedOperations ops refused = [] ++ .batch moves imports :: [.rename renamed] := by
    simpa using acceptedSubset
  let mut outputParts : List ModuleFiles.OutputPart := []
  for part in checked.parts do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      checked.nodes part.file.source (some part.file.name) part.renames.display)
    outputParts := outputParts ++ [{
      programs
      source := part.file.source
      sourceNodes := part.file.nodes
      constructorOffsets := part.file.constructorOffsets
      writtenImports := part.file.writtenImports
      standIn := part.standIn
      renames := part.renames
    }]
  unless checked.parts.any (fun part => part.renames.contains (renamed.binding, renamed.to)) do
    throw (IO.userError "the emitted readback did not preserve the accepted rename")
  unless checked.program.modules.any (·.name == "callback.mjs") &&
      checked.program.modules.any (·.name == "saved.mjs") do
    throw (IO.userError "the batch fixture did not produce its two emitted modules")
  let some tmp ← IO.getEnv "TEST_TMPDIR" | throw (IO.userError "missing test directory")
  let root := System.FilePath.mk tmp
  let outputDir := root / "retained-batch-readback"
  let workDir := root / "retained-batch-readback-work"
  let links := GraphState.applyKeepGoing_orderedLinks run ordered
  have graphFrame : moved.promises = graph.promises ∧ moved.installed = graph.installed := by
    obtain ⟨prior, checked, prefixRun, batchAccepted, suffix, _, _, _⟩ :=
      GraphState.applyKeepGoing_batchAt initialized run kept
    have priorSame : prior = graph := by
      rw [applyAll_nil] at prefixRun
      cases prefixRun
      rfl
    have acceptedOnGraph : graph.apply (.batch moves imports) [] = .ok checked := by
      simpa [priorSame] using batchAccepted
    have frame := GraphState.apply_batch_frame acceptedOnGraph
    have renameFrame := GraphState.applyAll_rename_frame suffix
    exact ⟨
      renameFrame.1.trans frame.1,
      renameFrame.2.1.trans frame.2⟩
  have promisesPreserved := graphFrame.1
  have baselinePreserved := graphFrame.2
  have initialPromises : graph.promises = ps := GraphState.init_promises initialized
  have movedAdmitted : HostPromise.Worlds moved.promises (replyWorld false) := by
    rw [promisesPreserved, initialPromises]
    exact admitted
  let result ← ModuleFiles.certifyOutput (α := DecodedBatchReadback moved)
      outputParts outputDir workDir fun printed => do
    IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
    let actual := GraphRealization.decode input moved printed
    let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
    let ⟨installed⟩ ← IO.ofExcept (moved.checkInstallation actual)
    let otherCandidate := changedFalseBranch checked.program
    if (ConstructedOutput.checkDecodedOutput actual otherCandidate).isOk then
      throw (IO.userError "the printed readback accepted a different candidate program")
    if (moved.checkInstallation (.ok otherCandidate)).isOk then
      throw (IO.userError "template reinstallation accepted a different candidate program")
    let display := moved.startupDisplay
    let wrongCellCandidate : Program := { checked.program with modules := checked.program.modules.map fun m =>
      { m with exports := m.exports.map fun (publicName, localName) =>
        (publicName, if publicName == "seen" then "observed" else localName) } }
    match runProgram (replyWorld false) display 100 moved.layout.installed with
    | .ok () equalValues =>
      let some cells := exports (replyWorld false) moved.layout.installed
        | throw (IO.userError "missing same-valued exports in the constructed output")
      let some seen := cells.lookup "seen" | throw (IO.userError "missing seen export")
      let some observed := cells.lookup "observed" | throw (IO.userError "missing observed export")
      unless seen != observed &&
          equalValues.cellAt seen == some ⟨some (.bool true), false⟩ &&
          equalValues.cellAt observed == some ⟨some (.bool true), false⟩ do
        throw (IO.userError "the same-valued export controls did not use distinct cells")
    | _ => throw (IO.userError "the constructed output did not complete for export-cell controls")
    if (ConstructedOutput.checkDecodedOutput actual wrongCellCandidate).isOk then
      throw (IO.userError "the printed readback accepted a same-valued but wrong export cell")
    if (moved.checkInstallation (.ok wrongCellCandidate)).isOk then
      throw (IO.userError "template reinstallation accepted a same-valued but wrong export cell")
    let printedCallback ← IO.FS.readFile (printed.directory / "callback.mjs")
    let wrongSpelling := printedCallback.replace "reader" "wrongReader"
    unless wrongSpelling != printedCallback do
      throw (IO.userError "the emitted callback did not contain the accepted rename spelling")
    let wrongParsed ← IO.ofExcept (NativeJs.resolveSource wrongSpelling)
    let wrongTree := { printed with files := printed.files.insert "callback.mjs" wrongParsed.program }
    let wrongDecoded := GraphRealization.decode input moved wrongTree
    if (ConstructedOutput.checkDecodedOutput wrongDecoded checked.program).isOk then
      throw (IO.userError "the printed readback accepted a mismatched callback spelling")
    if (moved.checkInstallation wrongDecoded).isOk then
      throw (IO.userError "template reinstallation accepted a mismatched callback spelling")
    match normal : runProgram (replyWorld false) display 100 graph.installed with
    | .ok () final =>
      have allOutcomes : ScheduleEquivalent .allOutcomes (HostPromise.Worlds moved.promises)
          graph.installed moved.layout.installed := by
        intro world _ display fuel
        exact links.equalRuns world display fuel
      let matched0 : StartupMatch graph.installed moved.layout.installed (replyWorld false) display 100 final :=
        certifiedStartup allOutcomes movedAdmitted normal
      let matched : StartupMatch moved.installed moved.layout.installed (replyWorld false) display 100 final :=
        Eq.mp (congrArg (fun source =>
          StartupMatch source moved.layout.installed (replyWorld false) display 100 final)
          baselinePreserved.symm) matched0
      let startup : MatchedStartup moved.promises moved.installed moved.layout.installed display :=
        ⟨replyWorld false, 100, final, movedAdmitted, matched⟩
      let readback := moved.readback (placementOnly := false) decoded installed (fun _ => startup)
      return .ok ⟨actual, readback⟩
    | _ => throw (IO.userError "the original graph did not complete in the normal reply world")
  match result with
  | .error why => throw (IO.userError (toString why))
  | .ok readback => return readback

private def checkKeepGoingWorld {ps entry input} (graph moved : GraphState)
    (initialized : GraphState.init ps entry input = .ok graph)
    {ops pre post : List Operation} {moves : List MoveOperation} {imports : List (String × List String)}
    {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
      ((moved, levels), refused))
    (kept : acceptedOperations ops refused = pre ++ .batch moves imports :: post)
    (ordered : (moved.layout.proof matches .ordered _) = true)
    (readback : DecodedBatchReadback moved)
    (throwReply : Bool) : IO Unit := do
  let display := moved.startupDisplay
  let reached ← reachRegistration graph.installed (w := replyWorld throwReply) (display := display)
  let _batchReadback := GraphState.applyKeepGoing_batchReadback_retainedReplies initialized run
    kept ordered readback.readback reached.hit reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved.layout.installed display (some "reader") throwReply reached

private def checkFiniteReplyPrefix : IO Unit := do
  let graph ← parseGraph finiteReplySource
  let ops := finiteReplyOperations graph.entry
  match accepted : applyAll (·.apply · []) graph ops with
  | .error refusal => throw (IO.userError (toString refusal))
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      let original ← IO.ofExcept graph.originalLink
      let normalWorld := finiteReplyWorld false
      let linked := original.link.forWorld normalWorld []
      if root : linked.ready.region = 0 then
        let units := executableUnits linked
        let cursor : AfterPrefix graph.installed [] callFn 96 units linked.ready := .start linked root
        let traceResult ← traceSuccessfulRequests units linked.ready cursor 3
        unless traceResult.checkpoints.length == 3 do
          throw (IO.userError "the finite prefix did not record all three requests")
        match checkpointOrder : traceResult.checkpoints with
        | [firstCheckpoint, middleCheckpoint, lastCheckpoint] =>
          unless firstCheckpoint.site.callee == .host "first" &&
              middleCheckpoint.site.callee == .host "middle" &&
              lastCheckpoint.site.callee == .host "last" do
            throw (IO.userError "the trace did not preserve the three request sites in order")
          unless lastCheckpoint.site.argument == .bool true do
            throw (IO.userError "the last argument did not read the middle callback's live mutation")
          unless firstCheckpoint.site.id + 1 < middleCheckpoint.site.id &&
              middleCheckpoint.site.id + 1 < lastCheckpoint.site.id do
            throw (IO.userError "ordinary evaluator units were not interspersed between the requests")
          let transferred := GraphState.applyAll_successfulReplyPrefix accepted ordered traceResult.trace
          let _firstContract := transferred.1 firstCheckpoint (by rw [checkpointOrder]; simp)
          let _middleContract := transferred.1 middleCheckpoint (by rw [checkpointOrder]; simp)
          let _lastContract := transferred.1 lastCheckpoint (by rw [checkpointOrder]; simp)

          let output := moved.layout.installed
          let .ok () sourceFinal := runProgram normalWorld [] 100 graph.installed
            | throw (IO.userError "the original finite-reply graph did not complete")
          let .ok () movedFinal := runProgram normalWorld [] 100 output
            | throw (IO.userError "the moved finite-reply graph did not complete")
          let expectedLog := finiteReplyNormalHistory
          unless (sourceFinal.world.state : List String) == expectedLog &&
              (movedFinal.world.state : List String) == expectedLog do
            throw (IO.userError "the normal three-request run lost ordered callback effects")
          let some cells := exports normalWorld output | throw (IO.userError "missing finite-reply exports")
          let some firstStateCell := cells.lookup "firstState" | throw (IO.userError "missing first callback state")
          let some argumentCell := cells.lookup "argument" | throw (IO.userError "missing live argument export")
          let some lastResultCell := cells.lookup "lastResult" | throw (IO.userError "missing last result export")
          let some finalArgumentCell := cells.lookup "finalArgument" | throw (IO.userError "missing final argument export")
          unless movedFinal.cellAt firstStateCell == some ⟨some (.bool true), true⟩ &&
              movedFinal.cellAt argumentCell == some ⟨some (.bool true), true⟩ &&
              movedFinal.cellAt lastResultCell == some ⟨some (.bool true), false⟩ &&
              movedFinal.cellAt finalArgumentCell == some ⟨some (.bool true), false⟩ do
            throw (IO.userError "the normal run lost the middle mutation or last reply")

          let throwingWorld := finiteReplyWorld true
          match runProgram throwingWorld [] 100 graph.installed,
              runProgram throwingWorld [] 100 output with
          | .throw (.str "middle failed") sourceThrow, .throw (.str "middle failed") movedThrow =>
            let expectedThrowLog := finiteReplyThrowHistory
            unless (sourceThrow.world.state : List String) == expectedThrowLog &&
                (movedThrow.world.state : List String) == expectedThrowLog do
              throw (IO.userError "the middle throw changed host history or reached the third request")
            let some throwCells := exports throwingWorld output
              | throw (IO.userError "missing finite-reply exports in middle-throw run")
            let some mutatedArgument := throwCells.lookup "argument"
              | throw (IO.userError "missing live argument export in middle-throw run")
            let some unrunLast := throwCells.lookup "lastResult"
              | throw (IO.userError "missing third request result in middle-throw run")
            unless movedThrow.cellAt mutatedArgument == some ⟨some (.bool true), true⟩ &&
                movedThrow.cellAt unrunLast == some ⟨none, false⟩ do
              throw (IO.userError "the middle throw lost the callback mutation or initialized the third result")
          | _, _ => throw (IO.userError "the middle callback did not throw before the third request")

          let mutant := changedThirdArgument output
          match runProgram normalWorld [] 100 mutant with
          | .ok () changed =>
            unless (changed.world.state : List String).getLast? == some "last:false" do
              throw (IO.userError "the changed third argument did not alter the observed request")
          | _ => throw (IO.userError "the changed third argument did not produce a comparable run")
          match checkMoveSchedule [] graph.installed mutant true with
          | .error _ => pure ()
          | .ok _ => throw (IO.userError "the strict checker accepted a changed third request argument")
        | _ => throw (IO.userError "the finite prefix had the wrong checkpoint count")
      else throw (IO.userError "the finite-reply source did not link at its root")
    else throw (IO.userError "the strict finite-reply moves lost ordered links")

private def publicValue {w : World} (program : Program) (state : State w) (name : String) :
    Option Val := do
  let cells ← exports w program
  let address ← cells.lookup name
  (state.cellAt address).bind Binding.value

private def checkRetainedCrossingCut : IO Unit := do
  let graph ← parseGraph retainedCrossingSource
  let some crossed := crossingAfterRegistration? graph.installed
    | throw (IO.userError "could not advance the sampled initializer past registration")
  let display := graph.startupDisplay
  unless exportsMatch noReentryWorld graph.installed crossed do
    throw (IO.userError "the crossing changed public export addresses in the no-reentry world")
  unless exportsMatch (replyWorld false) graph.installed crossed do
    throw (IO.userError "the crossing changed public export addresses in the reentrant world")
  unless exportsMatch (replyWorld true) graph.installed crossed do
    throw (IO.userError "the crossing changed public export addresses in the throwing world")

  -- One ordinary recording without reentry has equal exported values. It is
  -- deliberately only a near miss; the admitted reentrant world below is the
  -- distinguishing observation.
  let _noReentryAdmitted : HostPromise.Worlds [] noReentryWorld := by
    simp [HostPromise.Worlds]
  let sourceQuietReach ← reachRegistration graph.installed (w := noReentryWorld) (display := display)
  let crossedQuietReach ← reachRegistration crossed (w := noReentryWorld) (display := display)
  let admitted : ∀ w, HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
  match (runProgram noReentryWorld display 128 graph.installed,
      runProgram noReentryWorld display 128 crossed) with
  | (.ok () sourceFinal, .ok () crossedFinal) =>
    unless sourceFinal.world.state == ["register"] && crossedFinal.world.state == ["register"] &&
        sourceFinal.world.handed[0]? == some sourceQuietReach.address &&
        crossedFinal.world.handed[0]? == some crossedQuietReach.address &&
        publicValue graph.installed sourceFinal "prefix" == some (.bool true) &&
        publicValue crossed crossedFinal "prefix" == some (.bool true) &&
        publicValue graph.installed sourceFinal "live" == some (.bool false) &&
        publicValue crossed crossedFinal "live" == some (.bool false) &&
        publicValue graph.installed sourceFinal "sampled" == some (.bool false) &&
        publicValue crossed crossedFinal "sampled" == some (.bool false) &&
        publicValue graph.installed sourceFinal "result" == some (.bool true) &&
        publicValue crossed crossedFinal "result" == some (.bool true) do
      throw (IO.userError "the no-reentry near miss did not preserve the public recording")
  | _ => throw (IO.userError "the no-reentry near miss did not complete")
  if (NormalExport.refute? (admitted noReentryWorld) display graph.installed crossed "sampled" 128).isSome then
    throw (IO.userError "the quiet recording incorrectly refuted normal equivalence for sampled")

  let _reentryAdmitted : HostPromise.Worlds [] (replyWorld false) := by
    simp [HostPromise.Worlds]
  let sourceReach ← reachRegistration graph.installed (w := replyWorld false) (display := display)
  let crossedReach ← reachRegistration crossed (w := replyWorld false) (display := display)
  let .error refusal := checkMoveSchedule [] graph.installed crossed true
    | throw (IO.userError "the checker accepted advancing a live read across retained registration")
  unless refusal.scheduleFailure.isSome do
    throw (IO.userError "the crossing refusal omitted its linked schedule evidence")
  match (runProgram (replyWorld false) display 128 graph.installed,
      runProgram (replyWorld false) display 128 crossed) with
  | (.ok () sourceFinal, .ok () crossedFinal) =>
    unless sourceFinal.world.state == ["register", "callback-threw"] &&
        crossedFinal.world.state == ["register", "callback-threw"] &&
        sourceFinal.world.handed[0]? == some sourceReach.address &&
        crossedFinal.world.handed[0]? == some crossedReach.address &&
        publicValue graph.installed sourceFinal "prefix" == some (.bool true) &&
        publicValue crossed crossedFinal "prefix" == some (.bool true) &&
        publicValue graph.installed sourceFinal "live" == some (.bool true) &&
        publicValue crossed crossedFinal "live" == some (.bool true) &&
        publicValue graph.installed sourceFinal "sampled" == some (.bool false) &&
        publicValue crossed crossedFinal "sampled" == some (.bool true) &&
        publicValue graph.installed sourceFinal "result" == some (.bool true) &&
        publicValue crossed crossedFinal "result" == some (.bool true) do
      throw (IO.userError "reentry did not distinguish the public live-read initializer")
  | _ => throw (IO.userError "the reentrant registration did not complete normally")
  let some mismatch := NormalExport.refute? (admitted (replyWorld false)) display
      graph.installed crossed "sampled" 128
    | throw (IO.userError "the reentrant reply did not refute normal equivalence for sampled")
  unless mismatch.left.world.state == ["register", "callback-threw"] &&
      mismatch.right.world.state == mismatch.left.world.state &&
      mismatch.before == .bool false && mismatch.after == .bool true do
    throw (IO.userError "the sampled refutation did not preserve the shared interaction history and values")
  let _normal : ¬ ScheduleEquivalent .normalCompletion (HostPromise.Worlds []) graph.installed crossed :=
    mismatch.notNormalEquivalent
  let _allOutcomes : ¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds []) graph.installed crossed :=
    mismatch.notAllOutcomes

  -- The host can also throw after the same real callback write. The original
  -- has an initialized public sample; the crossed candidate leaves that cell
  -- in its TDZ, while both preserve the host's ordered state and callback.
  let sourceThrowReach ← reachRegistration graph.installed (w := replyWorld true) (display := display)
  let crossedThrowReach ← reachRegistration crossed (w := replyWorld true) (display := display)
  let some sourceThrowExports := exports (replyWorld true) graph.installed
    | throw (IO.userError "the source exports did not resolve in the throwing world")
  let some crossedThrowExports := exports (replyWorld true) crossed
    | throw (IO.userError "the crossed exports did not resolve in the throwing world")
  let some sourceSampled := sourceThrowExports.lookup "sampled"
    | throw (IO.userError "the source exported sampled cell is missing")
  let some crossedSampled := crossedThrowExports.lookup "sampled"
    | throw (IO.userError "the crossed exported sampled cell is missing")
  let some sourceResult := sourceThrowExports.lookup "result"
    | throw (IO.userError "the source exported result cell is missing")
  let some crossedResult := crossedThrowExports.lookup "result"
    | throw (IO.userError "the crossed exported result cell is missing")
  let some sourcePrefix := sourceThrowExports.lookup "prefix"
    | throw (IO.userError "the source exported prefix cell is missing")
  let some crossedPrefix := crossedThrowExports.lookup "prefix"
    | throw (IO.userError "the crossed exported prefix cell is missing")
  unless sourceSampled == crossedSampled && sourceResult == crossedResult && sourcePrefix == crossedPrefix do
    throw (IO.userError "the throw witness changed public cell addresses")
  match (runProgram (replyWorld true) display 128 graph.installed,
      runProgram (replyWorld true) display 128 crossed) with
  | (.throw (.str "registration failed") sourceThrow,
      .throw (.str "registration failed") crossedThrow) =>
    unless sourceThrow.world.state == ["register", "callback-threw"] &&
        crossedThrow.world.state == ["register", "callback-threw"] &&
        sourceThrow.world.handed[0]? == some sourceThrowReach.address &&
        crossedThrow.world.handed[0]? == some crossedThrowReach.address &&
        publicValue graph.installed sourceThrow "live" == some (.bool true) &&
        publicValue crossed crossedThrow "live" == some (.bool true) &&
        sourceThrow.cellAt sourceSampled == some ⟨some (.bool false), false⟩ &&
        crossedThrow.cellAt crossedSampled == some ⟨none, false⟩ &&
        sourceThrow.cellAt sourceResult == some ⟨none, false⟩ &&
        crossedThrow.cellAt crossedResult == some ⟨none, false⟩ &&
        sourceThrow.cellAt sourcePrefix == some ⟨some (.bool true), true⟩ &&
        crossedThrow.cellAt crossedPrefix == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the host throw lost the crossing's public-cell distinction or callback write")
  | _ => throw (IO.userError "the throwing registration did not preserve its abrupt completion")

  -- Positive control: move only the callback writer into another owner. It
  -- calls the entry module's setter, so the public live binding stays in the
  -- entry module while the callback is still handed and reentered normally.
  let some entryModule := graph.installed.modules.find? (·.name == graph.entry)
    | throw (IO.userError "missing the entry module for the positive control")
  let some (readerUnit, _) := entryModule.body.find? fun (_, stmt) =>
      match stmt with
      | .funDecl fn => fn.name == "reader"
      | _ => false
    | throw (IO.userError "missing the callback writer unit")
  let writerMove : Operation := .move ⟨graph.entry, "callback.mjs", [readerUnit], .exact [graph.entry]⟩
  match accepted : graph.apply writerMove [] with
  | .error refusal => throw (IO.userError s!"the separate-owner positive control was refused: {refusal.reason}")
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      let _retainedTransfer := GraphState.apply_retainedReplies accepted ordered
        sourceReach.hit sourceReach.callee sourceReach.argument sourceReach.route sourceReach.allocated
      let some outputEntry := moved.layout.installed.modules.find? (·.name == graph.entry)
        | throw (IO.userError "the positive control lost its entry owner")
      let some outputCallback := moved.layout.installed.modules.find? (·.name == "callback.mjs")
        | throw (IO.userError "the positive control lost its callback owner")
      let entryOwnsLive := outputEntry.body.any fun (_, stmt) =>
        match stmt with
        | .decl .let_ "live" _ => true
        | _ => false
      let entryOwnsSetter := outputEntry.body.any fun (_, stmt) =>
        match stmt with
        | .funDecl fn => fn.name == "writeLive"
        | _ => false
      let callbackOwnsWriter := outputCallback.body.any fun (_, stmt) =>
        match stmt with
        | .funDecl fn => fn.name == "reader"
        | _ => false
      unless entryOwnsLive && entryOwnsSetter && callbackOwnsWriter &&
          outputCallback.imports.any (·.source == graph.entry) do
        throw (IO.userError "the positive control did not keep the writer and live cell in distinct owners")
      let movedReach ← reachRegistration moved.layout.installed
        (w := replyWorld false) (display := display)
      match (runProgram (replyWorld false) display 128 graph.installed,
          runProgram (replyWorld false) display 128 moved.layout.installed) with
      | (.ok () sourceFinal, .ok () movedFinal) =>
        unless sourceFinal.world.state == ["register", "callback-threw"] &&
            movedFinal.world.state == ["register", "callback-threw"] &&
            sourceFinal.world.handed[0]? == some sourceReach.address &&
            movedFinal.world.handed[0]? == some movedReach.address &&
            publicValue graph.installed sourceFinal "prefix" == some (.bool true) &&
            publicValue moved.layout.installed movedFinal "prefix" == some (.bool true) &&
            publicValue graph.installed sourceFinal "live" == some (.bool true) &&
            publicValue moved.layout.installed movedFinal "live" == some (.bool true) &&
            publicValue graph.installed sourceFinal "sampled" == some (.bool false) &&
            publicValue moved.layout.installed movedFinal "sampled" == some (.bool false) do
          throw (IO.userError "the separate-owner callback did not preserve the reentrant prefix and public cells")
      | _ => throw (IO.userError "the separate-owner positive control changed normal completion")
    else throw (IO.userError "the separate-owner positive control did not preserve ordered replies")

private def writeFiniteReplyEvidence (outputDir : String) : IO Unit := do
  checkFiniteReplyPrefix
  checkRetainedCrossingCut
  let root := System.FilePath.mk outputDir
  let originalEntry := root / "original" / "entry.mjs"
  IO.FS.createDirAll (originalEntry.parent.getD root)
  IO.FS.writeFile originalEntry finiteReplySource
  IO.FS.writeFile (root / "observations.json") finiteReplyObservationJson.compress

def test : IO Unit := do
  let graph ← parseGraph
    ("export let live = false; " ++
      "export let callbackName = ''; " ++
      "function read(next) { callbackName = read.name; live = next; return localLater; let localLater = false; } " ++
      "const savedRegister = register; const spare = 1; const result = savedRegister(read); " ++
      "export const seen = live; export const observed = live; " ++
      "const ignoredReply = observe(live); " ++
      "if (result) live; else throw 'false reply';")
  let callbackMove : Operation := .move ⟨graph.entry, "callback.mjs", [0, 1, 2], .exact []⟩
  let savedMove : Operation := .move ⟨graph.entry, "saved.mjs", [3], .exact []⟩
  let strictOps := [callbackMove, savedMove]
  match accepted : applyAll (·.apply · []) graph strictOps with
  | .error refusal => throw (IO.userError (toString refusal))
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkStrictWorld graph moved accepted ordered false
      checkStrictWorld graph moved accepted ordered true
    else throw (IO.userError "the strict operation sequence lost ordered links")

  let middleRefusedMove : Operation := .move ⟨graph.entry, "refused.json", [4], .exact []⟩
  let surroundingOps := [callbackMove, middleRefusedMove, savedMove]
  let surroundingStep := leveled (fun state : GraphState => state.layout.strength) (·.apply · [])
  match surroundingRun : applyKeepGoing surroundingStep (graph, #[]) surroundingOps with
  | ((surrounding, levels), refused) =>
    match refused with
    | [refusal] =>
      unless refusal.operation == 2 && levels.size == 2 do
        throw (IO.userError "keep-going did not retain the accepted moves around its refusal")
      let acceptedOps := acceptedOperations surroundingOps refused
      unless acceptedOps.length == 2 &&
          acceptedOps[0]?.map Operation.targets == some ["callback.mjs"] &&
          acceptedOps[1]?.map Operation.targets == some ["saved.mjs"] do
        throw (IO.userError "keep-going changed the accepted move/refusal/move sequence")
      if ordered : (surrounding.layout.proof matches .ordered _) = true then
        for throwReply in [false, true] do
          let display := surrounding.startupDisplay
          let reached ← reachRegistration graph.installed (w := replyWorld throwReply) (display := display)
          let _replies := GraphState.applyKeepGoing_retainedReplies surroundingRun ordered display
            reached.hit reached.callee reached.argument reached.route reached.allocated
          checkActualWorld graph surrounding.layout.installed display none throwReply reached
      else throw (IO.userError "the accepted moves around the refusal lost ordered links")
    | _ => throw (IO.userError "keep-going did not preserve its middle refusal")

  let initializedGraph ← parseInitializedGraph
    ("export let live = false; " ++
      "export let callbackName = ''; " ++
      "function read(next) { callbackName = read.name; live = next; return localLater; let localLater = false; } " ++
      "const savedRegister = register; const spare = 1; const result = savedRegister(read); " ++
      "export const seen = live; export const observed = live; const ignoredReply = observe(live); " ++
      "if (result) live; else throw 'false reply';")
  let graph := initializedGraph.state
  let batchMoves : List MoveOperation := [
    ⟨graph.entry, "callback.mjs", [0, 1, 2], .exact []⟩,
    ⟨graph.entry, "saved.mjs", [3], .exact []⟩,
  ]
  let batchOp : Operation := .batch batchMoves []
  let refusedMove : Operation := .move ⟨graph.entry, "refused.json", [4], .exact []⟩
  let acceptedRename : RenameOperation := ⟨"callback.mjs", "read", "reader"⟩
  let renameOp : Operation := .rename acceptedRename
  let keepGoingOps := [batchOp, refusedMove, renameOp]
  let step := leveled (fun state : GraphState => state.layout.strength) (·.apply · [])
  match run : applyKeepGoing step (graph, #[]) keepGoingOps with
  | ((moved, levels), refused) =>
    match refusedShape : refused with
    | [refusal] =>
      if rejectedAt : refusal.operation = 2 then
        unless levels.size == 2 do
          throw (IO.userError "keep-going did not retain the accepted batch and rename around its refusal")
        let acceptedOps := acceptedOperations keepGoingOps refused
        unless acceptedOps.length == 2 &&
            acceptedOps[0]?.map Operation.targets == some ["callback.mjs", "saved.mjs"] &&
            acceptedOps[0]?.map Operation.modules == some [graph.entry, graph.entry] &&
            acceptedOps[1]?.map Operation.targets == some [] &&
            acceptedOps[1]?.map Operation.modules == some ["callback.mjs"] do
          throw (IO.userError "keep-going did not retain exactly its accepted batch and rename")
        match acceptedShape : acceptedOps with
        | [.batch moves imports, .rename renamed] =>
          unless renamed == acceptedRename do
            throw (IO.userError "keep-going retained a different callback rename")
          have kept : acceptedOperations keepGoingOps refused = [] ++ .batch moves imports :: [.rename renamed] := by
            simpa [acceptedOps] using acceptedShape
          match applyAll (·.apply · []) graph (acceptedOps ++ [refusedMove]) with
          | .error refusal =>
            unless refusal.operation == 3 do
              throw (IO.userError "the skipped request was refused at the wrong operation index")
          | .ok _ => throw (IO.userError "the skipped request succeeded when replayed as accepted")
          if ordered : (moved.layout.proof matches .ordered _) = true then
            have acceptedSubset :
                acceptedOperations keepGoingOps refused = [.batch moves imports, .rename renamed] := by
              simpa [acceptedOps] using acceptedShape
            have admitted : HostPromise.Worlds [] (replyWorld false) := by
              simp [HostPromise.Worlds]
            let readback ← printedBatchReadback initializedGraph.initialized run acceptedSubset ordered admitted
            checkKeepGoingWorld graph moved initializedGraph.initialized run kept ordered readback false
            checkKeepGoingWorld graph moved initializedGraph.initialized run kept ordered readback true
          else throw (IO.userError "the keep-going accepted batch lost ordered links")
        | _ => throw (IO.userError "the accepted-operation selector lost the batch after the refusal")
      else throw (IO.userError "keep-going refused a different operation")
    | _ => throw (IO.userError "keep-going did not record its single refused request")

  checkFiniteReplyPrefix
  checkRetainedCrossingCut

end EsmSplit.Approaches.Operations

public def main (args : List String) : IO Unit := do
  match args with
  | [] => EsmSplit.Approaches.Operations.test
  | [outputDir] => EsmSplit.Approaches.Operations.writeFiniteReplyEvidence outputDir
  | _ => throw (IO.userError "expected no arguments or one evidence output directory")
