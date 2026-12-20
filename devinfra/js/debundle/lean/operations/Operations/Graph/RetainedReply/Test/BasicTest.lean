module

import Operations.Startup.Transfer
import Operations.Graph.RetainedReply.Readback
import Operations.Graph.Realization
import Operations.NormalExport
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.CoreJS.Modules.CheckedLink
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
        | .funDecl (.mk name kind self params body site) =>
          (id, .funDecl (.mk name kind self params (body.map fun inner =>
            match inner with
            | .expr (.assign (.var "live") _) => .expr .undef
            | _ => inner) site))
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
  let modules := program.modules.map fun current =>
    if current.name == program.entry then { current with body := reordered } else current
  return { program with modules }

private def publicValue {w : World} (program : Program) (state : State w) (name : String) :
    Option Val :=
  (NormalExport.address w program name).bind (NormalExport.value state)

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

private structure DecodedBatchReadback (state : GraphState) where
  actual : Except String Program
  readback : state.Readback false actual

private def checkActualWorld (graph : GraphState) (output : Program) (display : Display)
    (expectedCallbackName : Option String) (throwReply : Bool) : IO Unit := do
  let actual := Machine.runProgram (replyWorld throwReply) display 100 output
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
  let checkLater {w : World} (final : State w) : IO Unit := do
    let some callback := final.world.handed[0]? | throw (IO.userError "missing retained callback")
    let some (.closure ..) := (final.objAt callback).bind (·.code)
      | throw (IO.userError "the retained handle is not callable")
    let .throw (.error .reference _) later := Machine.call 100 (.obj callback) .undef [.bool false] final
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
        final.cellAt observed == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "normal reentry lost its live export, second interaction, or abrupt suffix")
    if let some expected := expectedCallbackName then
      checkLater final
      unless callbackNameCell.any (fun address => final.cellAt address == some ⟨some (.str expected), true⟩) do
        throw (IO.userError "normal callback did not observe its renamed function name")
    let mutant := changedFalseBranch output
    match Machine.runProgram (replyWorld throwReply) display 100 mutant with
    | .ok () next =>
      unless (next.world.state : List String) == (final.world.state : List String) &&
          !next.world.handed.isEmpty &&
          next.cellAt live == final.cellAt live && next.cellAt seen == final.cellAt seen &&
          next.cellAt observed == final.cellAt observed do
        throw (IO.userError "the unobserved false-branch edit changed the actual dialogue")
    | _ => throw (IO.userError "the unobserved false-branch edit changed the ending")
    match Machine.runProgram (replyWorldWithObserveReply false false) display 100 output with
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
        final.cellAt observed == some ⟨none, false⟩ do
      throw (IO.userError "the host throw lost reentrant state or ran the suffix")
    if let some expected := expectedCallbackName then
      checkLater final
      unless callbackNameCell.any (fun address => final.cellAt address == some ⟨some (.str expected), true⟩) do
        throw (IO.userError "throwing callback did not preserve its renamed function name")
    let mutant := droppedLiveWrite output
    match Machine.runProgram (replyWorld throwReply) display 100 mutant with
    | .throw (.str "registration failed") dropped =>
      let checkSite {w : World} (state : State w) : IO Unit := do
        let some callback := state.world.handed[0]? | throw (IO.userError "missing retained callback")
        let some (.closure f _ _) := (state.objAt callback).bind (·.code)
          | throw (IO.userError "expected a retained closure")
        unless f.sourceSite == some (2, 1) do
          throw (IO.userError "the dropped-write control changed the retained callback source site")
      checkSite final
      checkSite dropped
      unless (dropped.world.state : List String) == ["register", "callback-threw"] &&
          dropped.cellAt live == some ⟨some (.bool false), true⟩ &&
          dropped.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "the dropped callback write did not change the public readback")
    | _ => throw (IO.userError "the dropped callback write changed the abrupt completion")
  | _, _ => throw (IO.userError "the moved graph reached the wrong retained-reply outcome")

private def checkStrictWorld (graph moved : GraphState) {ops : List Operation}
    (accepted : applyAll (·.apply · []) graph ops = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let display := moved.startupDisplay
  have _links := GraphState.applyAll_orderedLinks accepted ordered
  checkActualWorld graph moved.layout.installed display none throwReply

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
  let _links := GraphState.applyKeepGoing_orderedLinks run ordered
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
    match Machine.runProgram (replyWorld false) display 100 moved.layout.installed with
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
    let .isTrue strength := (inferInstance : Decidable (moved.layout.strength = .allOutcomes))
      | throw (IO.userError "the ordered batch lost all-outcomes strength")
    let (_, ⟨startup⟩) ← IO.ofExcept (moved.checkSavedStartup movedAdmitted strength)
    let readback := moved.readback (placementOnly := false) decoded installed (fun _ => startup)
    return .ok ⟨actual, readback⟩
  match result with
  | .error why => throw (IO.userError (toString why))
  | .ok readback => return readback

private def checkKeepGoingWorld (graph moved : GraphState)
    {ops : List Operation} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
      ((moved, levels), refused))
    (ordered : (moved.layout.proof matches .ordered _) = true)
    (readback : DecodedBatchReadback moved)
    (throwReply : Bool) : IO Unit := do
  let display := moved.startupDisplay
  have _links := GraphState.applyKeepGoing_orderedLinks run ordered
  match readback.actual with
  | .error why => throw (IO.userError s!"printed batch readback failed: {why}")
  | .ok output => checkActualWorld graph output display (some "reader") throwReply

private def checkFiniteReplyPrefix : IO Unit := do
  let graph ← parseGraph finiteReplySource
  let ops := finiteReplyOperations graph.entry
  match accepted : applyAll (·.apply · []) graph ops with
  | .error refusal => throw (IO.userError (toString refusal))
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      have _links := GraphState.applyAll_orderedLinks accepted ordered
      let normalWorld := finiteReplyWorld false
      let output := moved.layout.installed
      let .ok () sourceFinal := Machine.runProgram normalWorld [] 100 graph.installed
        | throw (IO.userError "the original finite-reply graph did not complete")
      let .ok () movedFinal := Machine.runProgram normalWorld [] 100 output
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
      match Machine.runProgram throwingWorld [] 100 graph.installed,
          Machine.runProgram throwingWorld [] 100 output with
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
      match Machine.runProgram normalWorld [] 100 mutant with
      | .ok () changed =>
        unless (changed.world.state : List String).getLast? == some "last:false" do
          throw (IO.userError "the changed third argument did not alter the observed request")
      | _ => throw (IO.userError "the changed third argument did not produce a comparable run")
    else throw (IO.userError "the strict finite-reply moves lost ordered links")

/-- A callback that writes a live export before throwing distinguishes a
sample read before registration from the same read crossed past registration.
The source and crossed programs both run on the production machine. -/
private def checkRetainedCrossingMachine : IO Unit := do
  let graph ← parseGraph retainedCrossingSource
  let some crossed := crossingAfterRegistration? graph.installed
    | throw (IO.userError "could not move the live sample past registration")
  let display := graph.startupDisplay

  match Machine.runProgram noReentryWorld display 128 graph.installed,
      Machine.runProgram noReentryWorld display 128 crossed with
  | .ok () source, .ok () candidate =>
    unless (source.world.state : List String) == ["register"] &&
        (candidate.world.state : List String) == ["register"] &&
        publicValue graph.installed source "sampled" == some (.bool false) &&
        publicValue crossed candidate "sampled" == some (.bool false) do
      throw (IO.userError "the no-reentry control did not preserve the sampled value")
  | _, _ => throw (IO.userError "the no-reentry crossing control did not complete")

  match Machine.runProgram (replyWorld false) display 128 graph.installed,
      Machine.runProgram (replyWorld false) display 128 crossed with
  | .ok () source, .ok () candidate =>
    unless (source.world.state : List String) == ["register", "callback-threw"] &&
        (candidate.world.state : List String) == ["register", "callback-threw"] &&
        publicValue graph.installed source "prefix" == some (.bool true) &&
        publicValue crossed candidate "prefix" == some (.bool true) &&
        publicValue graph.installed source "live" == some (.bool true) &&
        publicValue crossed candidate "live" == some (.bool true) &&
        publicValue graph.installed source "result" == some (.bool true) &&
        publicValue crossed candidate "result" == some (.bool true) &&
        publicValue graph.installed source "sampled" == some (.bool false) &&
        publicValue crossed candidate "sampled" == some (.bool true) &&
        publicValue graph.installed source "finalSample" == some (.bool false) &&
        publicValue crossed candidate "finalSample" == some (.bool true) do
      throw (IO.userError "the reentrant machine run did not expose the crossed live read")
  | _, _ => throw (IO.userError "the reentrant crossing programs did not complete")

  match Machine.runProgram (replyWorld true) display 128 graph.installed,
      Machine.runProgram (replyWorld true) display 128 crossed with
  | .throw (.str "registration failed") source, .throw (.str "registration failed") candidate =>
    unless (source.world.state : List String) == ["register", "callback-threw"] &&
        (candidate.world.state : List String) == ["register", "callback-threw"] &&
        publicValue graph.installed source "prefix" == some (.bool true) &&
        publicValue crossed candidate "prefix" == some (.bool true) &&
        publicValue graph.installed source "live" == some (.bool true) &&
        publicValue crossed candidate "live" == some (.bool true) &&
        publicValue graph.installed source "sampled" == some (.bool false) &&
        publicValue crossed candidate "sampled" == none &&
        publicValue graph.installed source "result" == none &&
        publicValue crossed candidate "result" == none do
      throw (IO.userError "the host throw lost the crossed read's initialized-state difference")
  | _, _ => throw (IO.userError "the throwing crossing programs changed the abrupt completion")

private def writeFiniteReplyEvidence (outputDir : String) : IO Unit := do
  checkFiniteReplyPrefix
  checkRetainedCrossingMachine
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
          have _links := GraphState.applyKeepGoing_orderedLinks surroundingRun ordered
          checkActualWorld graph surrounding.layout.installed display none throwReply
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
    ⟨graph.entry, "callback.mjs", [0, 1, 2], .declared []⟩,
    ⟨graph.entry, "saved.mjs", [3], .declared []⟩,
  ]
  let batchOp : Operation := .batch batchMoves [(graph.entry, ["callback.mjs", "saved.mjs"])]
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
        | [.batch moves imports .checked, .rename renamed] =>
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
            checkKeepGoingWorld graph moved run ordered readback false
            checkKeepGoingWorld graph moved run ordered readback true
          else throw (IO.userError "the keep-going accepted batch lost ordered links")
        | _ => throw (IO.userError "the accepted-operation selector lost the batch after the refusal")
      else throw (IO.userError "keep-going refused a different operation")
    | _ => throw (IO.userError "keep-going did not record its single refused request")

  checkFiniteReplyPrefix
  checkRetainedCrossingMachine

end EsmSplit.Approaches.Operations

public def main (args : List String) : IO Unit := do
  match args with
  | [] => EsmSplit.Approaches.Operations.test
  | [outputDir] => EsmSplit.Approaches.Operations.writeFiniteReplyEvidence outputDir
  | _ => throw (IO.userError "expected no arguments or one evidence output directory")
