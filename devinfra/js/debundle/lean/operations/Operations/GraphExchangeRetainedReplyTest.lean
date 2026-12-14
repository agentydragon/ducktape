module

import Operations.GraphExchangeRetainedReply
import Operations.GraphRealization
import Operations.GraphTrace
import Operations.NormalExport
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.DirectCallSchedule
import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.StateMatch
import EsmSplit.CoreJS.SyntaxMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def terminalCallEq? (a b : TerminalCall) : Option (PLift (a = b)) := do
  let ⟨idEq⟩ ← SyntaxMatch.scalarEq a.id b.id
  let ⟨calleeEq⟩ ← SyntaxMatch.scalarEq a.callee b.callee
  let ⟨argumentEq⟩ ← SyntaxMatch.scalarEq a.argument b.argument
  let ⟨resultEq⟩ ← SyntaxMatch.scalarEq a.result b.result
  return ⟨by
    cases a with
    | mk id callee argument result =>
      cases b with
      | mk id' callee' argument' result' => simp_all⟩

private abbrev exchangeWorldWithReply (throwReply returnedValue : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "register", state => some (.identity "register", state)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], state ++ ["register"])
    | .value (.prim (.str "renamedReader")), state =>
      if throwReply then
        (.throw (.prim (.str "registration failed")), state ++ ["host-throw"])
      else
          (.done (.prim (.bool returnedValue)), state ++ ["callback-return"])
    | _, state => (.unknown "unexpected exchange reply", state)

private abbrev exchangeWorld (throwReply : Bool) : World := exchangeWorldWithReply throwReply true

private def actualExchangeReply (throwReply : Bool) {k : Nat}
    (handed : State (exchangeWorld throwReply)) :
    IO (Σ next : State (exchangeWorld throwReply), PLift
      (RetainedReply k 97 (.host "register" (.prim .undef) [.handle k] false) handed
        (if throwReply then .error (.str "registration failed") else .ok (.bool true)) next)) := by
  cases throwReply with
  | false =>
    exact do
      let initial : Told := .host "register" (.prim .undef) [.handle k] false
      let entered := { handed with world := { handed.world with state := handed.world.state ++ ["register"] } }
      have ask : talk initial handed =
          .ok (.call (.handle k) (.prim .undef) [.prim (.bool true)]) entered := by
        rfl
      let call := attempt (perform (callFn 96) (construct 96) hostCode []
        (.call (.handle k) (.prim .undef) [.prim (.bool true)])) entered
      match called : call with
      | .ok result next =>
        match reported : toldOf result next with
        | .ok (.value (.prim (.str "renamedReader"))) sent =>
          match answer : talk (.value (.prim (.str "renamedReader"))) sent with
          | .ok (.done raw) middle =>
            match decoded : fromW raw middle with
            | .ok (.bool true) final =>
              let rest : RetainedReply k 96 (.value (.prim (.str "renamedReader"))) sent
                  (.ok (.bool true)) final := .done answer decoded
              pure ⟨final, ⟨.call ask called reported rest⟩⟩
            | _ => throw (IO.userError "the real host completion did not decode to true")
          | _ => throw (IO.userError "the real normal host reply was not done")
        | _ => throw (IO.userError "the callback did not report the final renamed function name")
      | _ => throw (IO.userError "the retained callback invocation did not complete")
  | true =>
    exact do
      let initial : Told := .host "register" (.prim .undef) [.handle k] false
      let entered := { handed with world := { handed.world with state := handed.world.state ++ ["register"] } }
      have ask : talk initial handed =
          .ok (.call (.handle k) (.prim .undef) [.prim (.bool true)]) entered := by
        rfl
      let call := attempt (perform (callFn 96) (construct 96) hostCode []
        (.call (.handle k) (.prim .undef) [.prim (.bool true)])) entered
      match called : call with
      | .ok result next =>
        match reported : toldOf result next with
        | .ok (.value (.prim (.str "renamedReader"))) sent =>
          match answer : talk (.value (.prim (.str "renamedReader"))) sent with
          | .ok (.throw raw) middle =>
            match decoded : fromW raw middle with
            | .ok (.str "registration failed") final =>
              let rest : RetainedReply k 96 (.value (.prim (.str "renamedReader"))) sent
                  (.error (.str "registration failed")) final := .threw answer decoded
              pure ⟨final, ⟨.call ask called reported rest⟩⟩
            | _ => throw (IO.userError "the real host throw did not decode to registration failed")
          | _ => throw (IO.userError "the real throwing host reply was not thrown")
        | _ => throw (IO.userError "the callback did not report the final renamed function name")
      | _ => throw (IO.userError "the retained callback invocation did not complete")

private def sourceText : String :=
  "const left = 11; const right = 22; export let prefix = false; " ++
  "function markPrefix() { prefix = true; } markPrefix(); export let live = false; " ++
  "function reader(next) { live = next; return reader.name; } " ++
  "const savedRegister = register; export const result = savedRegister(reader); " ++
  "export const seen = live; export const callbackName = reader.name; " ++
  "export const branch = result ? live : left;"

private structure InitializedGraph where
  entry : String
  input : GraphInput
  state : GraphState
  initialized : GraphState.init [] entry input = .ok state

private def parseGraph : IO InitializedGraph := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init [] file.name input with
  | .error why => throw (IO.userError why)
  | .ok state => return ⟨file.name, input, state, initialized⟩

private structure StagedGraphReadback (state : GraphState) where
  actual : Except String Program
  decoded : actual = .ok state.checked.program
  installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok state.layout.installed

private def printGraph (input : GraphInput) (state : GraphState) : IO (StagedGraphReadback state) := do
  let checked := state.checked
  let mut outputParts : List EsmSplit.ModuleFiles.OutputPart := []
  for part in checked.parts do
    let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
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
  unless checked.parts.any (fun part => part.renames.contains ("reader", "renamedReader")) do
    throw (IO.userError "the final accepted rename was not emitted")
  IO.FS.withTempDir fun root => do
    let outputDir := root / "out"
    let workDir := root / "work"
    let saved ← IO.mkRef (none : Option (StagedGraphReadback state))
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit)
        outputParts outputDir workDir fun printed => do
      IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
      unless printed.files.size == 2 && (printed.files.get? "entry.mjs").isSome &&
          (printed.files.get? "right.mjs").isSome do
        throw (IO.userError "the emitted exchange did not contain both checked modules")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      saved.set (some ⟨actual, decoded, installed⟩)
      pure (.ok ())
    let some staged ← saved.get | throw (IO.userError "the output checker did not run")
    match result with
    | .ok () => pure staged
    | .error why => throw (IO.userError s!"emitted exchange failed certification: {why}")

private structure ReachedRegistration (p : Program) (w : World) (display : Display) where
  probe : CheckedLink p World.probe []
  linked : CheckedLink p w display
  linkedFromProbe : linked = probe.forWorld w display
  prefixUnits : List LinkedUnit
  prefixState : State w
  prefixRun : runUnits 100 prefixUnits linked.ready = .ok () prefixState
  unit : LinkedUnit
  suffix : List LinkedUnit
  site : TerminalCall
  checked : directInitializer? prefixState unit = some site
  atCall : State w
  region : atCall = { prefixState with region := site.id + 1 }
  hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 suffix) atCall
  callee : site.callee = .host "register"
  address : Addr
  argument : site.argument = .obj address
  route : hostFallback atCall "register" address
  object : Obj
  allocated : atCall.objAt address = some object

private def findRegistration {p : Program} {w : World} {display : Display}
    (probe : CheckedLink p World.probe []) (linked : CheckedLink p w display)
    (linkedFromProbe : linked = probe.forWorld w display) (root : linked.ready.region = 0) :
    (pre : List LinkedUnit) → (state : State w) →
      (prefixRun : runUnits 100 pre linked.ready = .ok () state) →
      (units : List LinkedUnit) →
      (cut : executableUnits linked = pre ++ units) → IO (ReachedRegistration p w display)
  | _, _, _, [], _ => throw (IO.userError "the linked schedule has no register(callback) request")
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
              have directPrefix : DirectCallSchedule.run callFn 100 pre linked.ready = .ok () state := by
                simpa only [DirectCallSchedule.run_callFn] using prefixRun
              have hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 rest) atCall := by
                obtain ⟨env, x, f, arg, callShape, suspended⟩ :=
                  suspend_checked (dispatch := callFn) (n := 96) directPrefix checked rest
                refine ⟨linked, pre, env, x, .var f, [.var arg], rest, root, ?_, suspended⟩
                change executableUnits linked = _
                rw [cut, callShape]
              return ⟨probe, linked, linkedFromProbe, pre, state, prefixRun, unit, rest, site, checked,
                atCall, rfl, hit, callee, address, argument, route, object, allocated⟩
            | none => throw (IO.userError "the callback object was not live at registration")
          else throw (IO.userError "register did not use the retained host route")
        | _ => throw (IO.userError "register did not receive the callback object")
    | none => pure ()
    match ran : runUnits 100 [unit] state with
    | .ok () next => do
      have nextPrefix : runUnits 100 (pre ++ [unit]) linked.ready = .ok () next := by
        rw [runUnits_append]
        simp only [M.bind_apply, prefixRun, ran]
      have nextCut : executableUnits linked = (pre ++ [unit]) ++ rest := by
        rw [cut]
        simp [List.append_assoc]
      findRegistration probe linked linkedFromProbe root (pre ++ [unit]) next nextPrefix rest nextCut
    | .throw _ _ => throw (IO.userError "a prefix unit threw before registration")
    | .unknown _ _ => throw (IO.userError "a prefix unit became unknown before registration")
    | .fuel => throw (IO.userError "a prefix unit exhausted evaluator fuel")
    | .violated _ => throw (IO.userError "a prefix unit violated a premise")
termination_by _ _ _ units _ => units.length

private def reachRegistration {p : Program} {w : World} {display : Display}
    (probe : CheckedLink p World.probe []) : IO (ReachedRegistration p w display) := do
  let linked := probe.forWorld w display
  if root : linked.ready.region = 0 then
    return ← findRegistration probe linked rfl root [] linked.ready rfl (executableUnits linked) rfl
  else throw (IO.userError "the linked program did not start in region zero")

private def samePrefixState {source candidate : Program} {w : World} {display : Display}
    (sourceReach : ReachedRegistration source w display)
    (candidateReach : ReachedRegistration candidate w display) :
    IO (PLift (sourceReach.prefixState = candidateReach.prefixState)) := do
  let some ⟨ready⟩ := StateMatch.probe sourceReach.probe.ready candidateReach.probe.ready
    | throw (IO.userError "the checked links did not have a shared pre-prefix state")
  let .ok ⟨runs⟩ := ExactProjectedSwap.checkSchedule sourceReach.probe.ready
      sourceReach.prefixUnits candidateReach.prefixUnits
    | throw (IO.userError "the actual prefixes were not an exact supported transposition")
  have leftRun : runUnits 100 sourceReach.prefixUnits
      (linkState w display sourceReach.probe.ready) = .ok () sourceReach.prefixState := by
    have run := sourceReach.prefixRun
    rw [sourceReach.linkedFromProbe] at run
    change runUnits 100 sourceReach.prefixUnits
      (linkState w display sourceReach.probe.ready) = .ok () sourceReach.prefixState at run
    exact run
  have rightRun : runUnits 100 candidateReach.prefixUnits
      (linkState w display sourceReach.probe.ready) = .ok () candidateReach.prefixState := by
    have run := candidateReach.prefixRun
    rw [candidateReach.linkedFromProbe] at run
    change runUnits 100 candidateReach.prefixUnits
      (linkState w display candidateReach.probe.ready) = .ok () candidateReach.prefixState at run
    rw [← congrArg (linkState w display) ready] at run
    exact run
  let sameState : sourceReach.prefixState = candidateReach.prefixState := by
    have equal := runs w display 100
    rw [leftRun, rightRun] at equal
    injection equal with sameState
  return ⟨sameState⟩

private def matchedExchangeTransfer {source candidate : Program} {w : World} (display : Display)
    (sourceReach : ReachedRegistration source w display)
    (candidateReach : ReachedRegistration candidate w display) :
    IO (MatchedRetainedReplyTransfer (source := source) (candidate := candidate)
      display 96 sourceReach.site sourceReach.suffix sourceReach.atCall "register"
      sourceReach.address sourceReach.object) := do
  let ⟨samePrefix⟩ ← samePrefixState sourceReach candidateReach
  let some ⟨sameSuffix⟩ := sameUnits? sourceReach.suffix candidateReach.suffix
    | throw (IO.userError "the callbacks had different captured suffix schedules")
  let some ⟨siteEq⟩ := terminalCallEq? sourceReach.site candidateReach.site
    | throw (IO.userError "the exchanged prefix did not reach the same callback request")
  have atCallEq : sourceReach.atCall = candidateReach.atCall := by
    rw [sourceReach.region, candidateReach.region, samePrefix, siteEq]
  have candidateHit : Reaches candidate display callFn 98 sourceReach.site.id
      (sourceReach.site.withRest callFn 96 candidateReach.suffix) sourceReach.atCall := by
    have hit := candidateReach.hit
    rw [← siteEq, ← atCallEq] at hit
    exact hit
  let transfer := matchedReaches_retainedReplyData sourceReach.hit candidateHit sameSuffix
    sourceReach.callee sourceReach.argument sourceReach.route sourceReach.allocated
  let theoremTransfer := matchedReaches_retainedReplies sourceReach.hit candidateHit sameSuffix
    sourceReach.callee sourceReach.argument sourceReach.route sourceReach.allocated
  let _sameContract : transfer.toRetainedReplyTransfer = theoremTransfer :=
    Subsingleton.elim _ _
  pure transfer

private def checkNormalReplies (display : Display)
    (sourceReach : ReachedRegistration source (exchangeWorld false) display)
    (candidateReach : ReachedRegistration candidate (exchangeWorld false) display) : IO Unit := do
  let transfer ← matchedExchangeTransfer display sourceReach candidateReach
  let ⟨replyState, ⟨reply⟩⟩ ← actualExchangeReply false (k := transfer.slot) transfer.handed
  let ⟨_resumed, _written, _preserved, normalSuffix, _throwSuffix⟩ :=
    transfer.normal (.bool true) replyState reply
  let start : State (exchangeWorld false) :=
    { replyState.assign sourceReach.site.result (.bool true) with region := 0 }
  match suffix : runUnits 100 sourceReach.suffix start with
  | .ok () final =>
    let sameFinal := normalSuffix final suffix
    match sourceResult : runProgram (exchangeWorld false) display 100 source with
    | .ok () sourceFinal =>
      have sourceAgrees := sameFinal.1
      have sourceState : sourceFinal = final := by
        have sameOutcome := sourceResult.symm.trans sourceAgrees
        cases sameOutcome
        rfl
      match candidateResult : runProgram (exchangeWorld false) display 100 candidate with
      | .ok () candidateFinal =>
        have candidateAgrees := sameFinal.2
        have candidateState : candidateFinal = final := by
          have sameOutcome := candidateResult.symm.trans candidateAgrees
          cases sameOutcome
          rfl
        let _bothSame : sourceFinal = candidateFinal := sourceState.trans candidateState.symm
        pure ()
      | _ => throw (IO.userError "the candidate did not complete at the theorem's reply fuel")
    | _ => throw (IO.userError "the source did not complete at the theorem's reply fuel")
  | _ => throw (IO.userError "the callback suffix did not complete at the theorem's reply fuel")

private def checkThrowReplies (display : Display)
    (sourceReach : ReachedRegistration source (exchangeWorld true) display)
    (candidateReach : ReachedRegistration candidate (exchangeWorld true) display) : IO Unit := do
  let transfer ← matchedExchangeTransfer display sourceReach candidateReach
  let ⟨replyState, ⟨reply⟩⟩ ← actualExchangeReply true (k := transfer.slot) transfer.handed
  let sameThrow := transfer.thrown (.str "registration failed") replyState reply
  match sourceResult : runProgram (exchangeWorld true) display 100 source with
  | .throw (.str "registration failed") sourceFinal =>
    have sourceAgrees := sameThrow.1
    have sourceState : sourceFinal = replyState := by
      have sameOutcome := sourceResult.symm.trans sourceAgrees
      cases sameOutcome
      rfl
    match candidateResult : runProgram (exchangeWorld true) display 100 candidate with
    | .throw (.str "registration failed") candidateFinal =>
      have candidateAgrees := sameThrow.2
      have candidateState : candidateFinal = replyState := by
        have sameOutcome := candidateResult.symm.trans candidateAgrees
        cases sameOutcome
        rfl
      let _bothSame : sourceFinal = candidateFinal := sourceState.trans candidateState.symm
      pure ()
    | _ => throw (IO.userError "the candidate changed the retained throw at the theorem's fuel")
  | _ => throw (IO.userError "the source changed the retained throw at the theorem's fuel")

private def checkReplies (throwReply : Bool) (display : Display)
    (sourceReach : ReachedRegistration source (exchangeWorld throwReply) display)
    (candidateReach : ReachedRegistration candidate (exchangeWorld throwReply) display) : IO Unit := by
  cases throwReply with
  | false => exact checkNormalReplies display sourceReach candidateReach
  | true => exact checkThrowReplies display sourceReach candidateReach

private def checkRetainedSecondUse {throwReply : Bool} (final : State (exchangeWorld throwReply))
    (live snapshot branch : Addr) : IO Unit := do
  match fromW (.handle 0) final with
  | .ok (.obj callback) resolved =>
    match callFn 100 (.obj callback) .undef [.bool false] resolved with
    | .ok (.str "renamedReader") after =>
      unless after.cellAt live == some ⟨some (.bool false), true⟩ &&
          after.cellAt snapshot == some ⟨some (.bool true), false⟩ &&
          after.cellAt branch == some ⟨some (.bool true), false⟩ &&
          after.world.state == final.world.state do
        throw (IO.userError "the second retained-handle call changed the snapshot or host history")
    | _ => throw (IO.userError "the retained callback handle did not accept its second false call")
  | _ => throw (IO.userError "the retained callback handle did not resolve to the handed object")

private def checkWorld (source candidate : Program) (display : Display) (throwReply : Bool)
    (sourceReach : ReachedRegistration source (exchangeWorld throwReply) display)
    (candidateReach : ReachedRegistration candidate (exchangeWorld throwReply) display) : IO Unit := do
  let some sourceExports := exports (exchangeWorld throwReply) source
    | throw (IO.userError "source linking omitted its exports")
  let some candidateExports := exports (exchangeWorld throwReply) candidate
    | throw (IO.userError "decoded candidate linking omitted its exports")
  let some candidateLive := candidateExports.lookup "live"
    | throw (IO.userError "decoded candidate omitted public live")
  let some prefixCell := candidateExports.lookup "prefix"
    | throw (IO.userError "decoded candidate omitted the effectful prefix cell")
  let some result := candidateExports.lookup "result" | throw (IO.userError "missing result export")
  let some seen := candidateExports.lookup "seen" | throw (IO.userError "missing public suffix read")
  let some name := candidateExports.lookup "callbackName" | throw (IO.userError "missing accepted callback name")
  let some branch := candidateExports.lookup "branch" | throw (IO.userError "missing missed-branch export")
  unless sourceExports.lookup "live" == some candidateLive do
    throw (IO.userError "the callback write no longer targets the source public live cell")
  unless sourceExports.lookup "prefix" == some prefixCell do
    throw (IO.userError "the effectful prefix moved to a different public cell")
  checkReplies throwReply display sourceReach candidateReach
  match (runProgram (exchangeWorld throwReply) display 128 source,
      runProgram (exchangeWorld throwReply) display 128 candidate) with
  | (.ok () sourceFinal, .ok () candidateFinal) =>
    unless sourceFinal.world.state == candidateFinal.world.state &&
        sourceFinal.world.state == ["register", "callback-return"] do
      throw (IO.userError "the normal retained callback dialogue changed")
    unless sourceFinal.world.handed[0]? == some sourceReach.address &&
        candidateFinal.world.handed[0]? == some candidateReach.address do
      throw (IO.userError "the host did not retain the callback reached by each actual request")
    unless sourceReach.address == candidateReach.address do
      throw (IO.userError "the exchanged request handed out a different callback object")
    unless candidateFinal.cellAt candidateLive == some ⟨some (.bool true), true⟩ &&
        candidateFinal.cellAt prefixCell == some ⟨some (.bool true), true⟩ &&
        candidateFinal.cellAt result == some ⟨some (.bool true), false⟩ &&
        candidateFinal.cellAt seen == some ⟨some (.bool true), false⟩ &&
        candidateFinal.cellAt name == some ⟨some (.str "renamedReader"), false⟩ &&
        candidateFinal.cellAt branch == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal callback write, public reads, or final name changed")
    checkRetainedSecondUse candidateFinal candidateLive seen branch
  | (.throw (.str "registration failed") sourceFinal,
      .throw (.str "registration failed") candidateFinal) =>
    unless sourceFinal.world.state == candidateFinal.world.state &&
        sourceFinal.world.state == ["register", "host-throw"] do
      throw (IO.userError "the throwing retained callback dialogue changed")
    unless sourceFinal.world.handed[0]? == some sourceReach.address &&
        candidateFinal.world.handed[0]? == some candidateReach.address &&
        sourceReach.address == candidateReach.address do
      throw (IO.userError "the host throw lost the callback handoff")
    unless candidateFinal.cellAt candidateLive == some ⟨some (.bool true), true⟩ &&
        candidateFinal.cellAt prefixCell == some ⟨some (.bool true), true⟩ &&
        candidateFinal.cellAt result == some ⟨none, false⟩ &&
        candidateFinal.cellAt seen == some ⟨none, false⟩ &&
        candidateFinal.cellAt name == some ⟨none, false⟩ &&
        candidateFinal.cellAt branch == some ⟨none, false⟩ do
      throw (IO.userError "the host throw lost the callback write or ran its unreachable suffix")
  | _ => throw (IO.userError "the decoded exchange changed normal/throw completion")

private def checkMissedBranch (graph : GraphState) (display : Display) : IO Unit := do
  let some unit := graph.before.modules.find? (fun m => m.name == graph.entry) >>= fun module =>
      module.body.find? fun (_, stmt) => stmt.bindings.any (fun (name, _) => name == "branch")
    | throw (IO.userError "missing conditional public branch")
  let mutant : Program := { graph.installed with modules := graph.installed.modules.map fun m =>
    if m.name != graph.entry then m else { m with body := m.body.map fun (id, stmt) =>
      if id != unit.1 then (id, stmt) else
      match stmt with
      | .decl .const name (.cond test yes _) => (id, .decl .const name (.cond test yes .undef))
      | _ => (id, stmt) } }
  match runProgram (exchangeWorld false) display 128 graph.installed with
  | .ok () original =>
    match runProgram (exchangeWorld false) display 128 mutant with
    | .ok () changed =>
      unless original.world.state == changed.world.state && original.out == changed.out do
        throw (IO.userError "the false-branch mutation was not missed by the exercised true branch")
    | _ => throw (IO.userError "the missed-branch control changed the exercised outcome")
  | _ => throw (IO.userError "the missed-branch control changed the exercised outcome")
  let admitted : ∀ w, HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
  if (NormalExport.refute? (admitted (exchangeWorld false)) display graph.installed mutant "branch" 128).isSome then
    throw (IO.userError "the matching normal reply incorrectly distinguished branch")
  let alternateWorld := exchangeWorldWithReply false false
  let check := NormalExport.refute? (admitted alternateWorld) display graph.installed mutant
  for name in ["result", "missing"] do
    if (check name 128).isSome then
      throw (IO.userError s!"the unchanged or absent export {name} distinguished the mutation")
  let some mismatch := check "branch" 128
    | throw (IO.userError "the other normal reply did not distinguish the public branch cell")
  unless (mismatch.left.world.state : List String) == ["register", "callback-return"] &&
      mismatch.right.world.state == mismatch.left.world.state &&
      mismatch.before == .num 11 && mismatch.after == .undef do
    throw (IO.userError "expected branch to change from 11 to undefined after the same retained reply")
  let _normal : ¬ ScheduleEquivalent .normalCompletion (HostPromise.Worlds []) graph.installed mutant :=
    mismatch.notNormalEquivalent
  let _exact : ¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds []) graph.installed mutant :=
    mismatch.notAllOutcomes
  match checkMoveSchedule [] graph.installed mutant true with
  | .error refusal =>
    unless refusal.scheduleFailure.isSome do
      throw (IO.userError "the move checker refused the false-arm mutation without schedule evidence")
  | .ok _ => throw (IO.userError "the move checker accepted the changed conditional branch")

def test : IO Unit := do
  let ⟨entry, input, graph, initialized⟩ ← parseGraph
  let some sourceModule := graph.before.modules.find? (·.name == entry)
    | throw (IO.userError "missing source entry module")
  let some (rightUnit, _) := sourceModule.body.find? fun (_, stmt) =>
      stmt.bindings.any (fun (name, _) => name == "right")
    | throw (IO.userError "missing the independent right initializer")
  let move : MoveOperation := ⟨entry, "right.mjs", [rightUnit], .exact []⟩
  let rename : RenameOperation := ⟨entry, "reader", "renamedReader"⟩
  let ops := [.move move, .rename rename]
  match kept : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops with
  | ((moved, levels), refused) =>
    let accepted : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
        ((moved, levels), refused) := kept
    unless refused.isEmpty do
      throw (IO.userError s!"the genuine initializer exchange was refused: {refused}")
    unless moved.layout.strength == .allOutcomes do
      throw (IO.userError "the initializer transposition did not retain all-outcomes strength")
    if moved.layout.proof matches .ordered _ then
      throw (IO.userError "the fixture did not produce a genuinely exchanged schedule")
    unless moved.startupDisplay.any (fun (_, name) => name == "renamedReader") do
      throw (IO.userError "the final accepted callback name was not used for startup")
    let staged ← printGraph input moved
    let originalLink ← IO.ofExcept graph.originalLink
    let sourceLink := originalLink.link
    let candidateLink ← IO.ofExcept (checkLink moved.layout.installed)
    let sourceUnits := executableUnits sourceLink
    let candidateUnits := executableUnits candidateLink
    unless sourceUnits.map LinkedUnit.id != candidateUnits.map LinkedUnit.id do
      throw (IO.userError "the module move did not transpose linked initializer order")
    match ExactProjectedSwap.checkScheduleSteps sourceLink.ready sourceUnits candidateUnits with
    | .error why => throw (IO.userError s!"the full actual exchange was not checked: {why.reason}")
    | .ok (steps, _) =>
      unless steps > 0 do throw (IO.userError "the exact schedule check recorded no transposition")
    let display := moved.startupDisplay
    let pair ← IO.ofExcept (checkProbePair graph.installed moved.layout.installed)
    let sourceNormalReach ← reachRegistration pair.before
    let candidateNormalReach ← reachRegistration pair.after
    checkWorld graph.installed moved.layout.installed display false sourceNormalReach candidateNormalReach
    let sourceThrowReach ← reachRegistration pair.before
    let candidateThrowReach ← reachRegistration pair.after
    checkWorld graph.installed moved.layout.installed display true sourceThrowReach candidateThrowReach
    checkMissedBranch graph display
    let world := exchangeWorld false
    match normal : runProgram world moved.startupDisplay 128 moved.installed with
    | .ok () final =>
      have context := GraphState.applyKeepGoing_context accepted
      have initialPromises := GraphState.init_promises initialized
      let admitted : HostPromise.Worlds moved.promises world := by
        rw [context.2, initialPromises]
        simp [HostPromise.Worlds]
      let .isTrue strength := (inferInstance : Decidable (moved.layout.strength = .allOutcomes))
        | throw (IO.userError "the accepted exchange lost exact all-outcomes proof")
      have sourceHolds : Strength.Holds .allOutcomes (HostPromise.Worlds moved.promises)
          moved.installed moved.layout.installed := strength ▸ moved.layout.holds
      let matched := certifiedStartup sourceHolds admitted normal
      let startup : MatchedStartup moved.promises moved.installed moved.layout.installed moved.startupDisplay :=
        ⟨world, 128, final, admitted, matched⟩
      let _readback := moved.readback (placementOnly := false)
        staged.decoded staged.installed (fun _ => startup)
      pure ()
    | _ => throw (IO.userError "the source did not provide the readback startup witness")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
