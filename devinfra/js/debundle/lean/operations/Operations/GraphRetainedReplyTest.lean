module

import Operations.GraphRetainedReply
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTree.Print
import EsmSplit.ESTreeEmit
import Lean.Data.Json
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private abbrev replyWorld (throwReply : Bool) : World where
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
      (.done (.prim (.bool true)), state ++ ["observe"])
    | .threw _, state =>
      if throwReply then (.throw (.prim (.str "registration failed")), state ++ ["callback-threw"])
      else (.done (.prim (.bool true)), state ++ ["callback-threw"])
    | _, state => (.unknown "unexpected retained-reply conversation", state)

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

private def finiteReplySource : String :=
  "export let firstState = false; " ++
    "function firstCallback(next) { firstState = next; return firstLater; let firstLater = false; } " ++
    "const savedFirst = first; const spare = 1; export let argument = false; " ++
    "function middleCallback(next) { argument = next; record(argument); return middleLater; let middleLater = false; } " ++
    "const savedMiddle = middle; const spareTwo = 2; const savedLast = last; " ++
    "const firstResult = savedFirst(firstCallback); const betweenFirst = firstState; " ++
    "const middleResult = savedMiddle(middleCallback); const betweenMiddle = argument; " ++
    "export const lastResult = savedLast(argument); export const finalArgument = argument;"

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

private structure ReachedRegistration (p : Program) (w : World) where
  site : TerminalCall
  suffix : List LinkedUnit
  atCall : State w
  hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 suffix) atCall
  callee : site.callee = .host "register"
  address : Addr
  argument : site.argument = .obj address
  route : hostFallback atCall "register" address
  object : Obj
  allocated : atCall.objAt address = some object

private def findRegistration {p : Program} {w : World}
    (linked : CheckedLink p w []) (root : linked.ready.region = 0) :
    (pre : List LinkedUnit) → (state : State w) →
      (prefixRun : DirectCallSchedule.run callFn 100 pre linked.ready = .ok () state) →
      (units : List LinkedUnit) →
      (cut : executableUnits linked = pre ++ units) → IO (ReachedRegistration p w)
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
              have hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 rest) atCall := by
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

private def reachRegistration (graph : GraphState) (throwReply : Bool) :
    IO (ReachedRegistration graph.installed (replyWorld throwReply)) := do
  let original ← IO.ofExcept graph.originalLink
  let world := replyWorld throwReply
  let linked := original.link.forWorld world []
  if root : linked.ready.region = 0 then
    return ← findRegistration linked root [] linked.ready rfl (executableUnits linked) rfl
  else throw (IO.userError "the source graph did not link at its root")

private def checkActualWorld (graph moved : GraphState) (throwReply : Bool)
    (reached : ReachedRegistration graph.installed (replyWorld throwReply)) : IO Unit := do
  let output := moved.layout.installed
  if reached.suffix.isEmpty then throw (IO.userError "the reached host call has no suffix")
  let actual := runProgram (replyWorld throwReply) [] 100 output
  let some cells := exports (replyWorld throwReply) output | throw (IO.userError "missing moved exports")
  let some live := cells.lookup "live" | throw (IO.userError "missing live-cell export")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing suffix export")
  let some observed := cells.lookup "observed" | throw (IO.userError "missing second-interaction export")
  match throwReply, actual with
  | false, .throw (.str "normal reply") final =>
    unless (final.world.state : List String) == ["register", "callback-threw", "observe"] &&
        !final.world.handed.isEmpty do
      throw (IO.userError "the normal reply lost the reentrant and suffix interactions")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨some (.bool true), false⟩ &&
        final.cellAt observed == some ⟨some (.bool true), false⟩ &&
        final.cellAt reached.site.result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "normal reentry lost its live export, second interaction, or abrupt suffix")
    let mutant := changedFalseBranch output
    match runProgram (replyWorld throwReply) [] 100 mutant with
    | .throw (.str "normal reply") next =>
      unless (next.world.state : List String) == (final.world.state : List String) &&
          !next.world.handed.isEmpty &&
          next.cellAt live == final.cellAt live && next.cellAt seen == final.cellAt seen &&
          next.cellAt observed == final.cellAt observed do
        throw (IO.userError "the unobserved false-branch edit changed the actual dialogue")
    | _ => throw (IO.userError "the unobserved false-branch edit changed the ending")
    match checkMoveSchedule [] graph.installed mutant true with
    | .error _ => pure ()
    | .ok _ => throw (IO.userError "the checked move accepted the changed false branch")
  | true, .throw (.str "registration failed") final =>
    unless (final.world.state : List String) == ["register", "callback-threw"] &&
        !final.world.handed.isEmpty &&
        final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt seen == some ⟨none, false⟩ &&
        final.cellAt observed == some ⟨none, false⟩ &&
        final.cellAt reached.site.result == some ⟨none, false⟩ do
      throw (IO.userError "the host throw lost reentrant state or ran the suffix")
  | _, _ => throw (IO.userError "the moved graph reached the wrong retained-reply outcome")

private def checkStrictWorld (graph moved : GraphState) {ops : List Operation}
    (accepted : applyAll (·.apply · []) graph ops = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let reached ← reachRegistration graph throwReply
  let _universal := GraphState.applyAll_retainedReplies accepted ordered [] reached.hit
    reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved throwReply reached

private def checkKeepGoingWorld (graph moved : GraphState) {ops : List Operation}
    {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops =
      ((moved, levels), refused))
    (ordered : (moved.layout.proof matches .ordered _) = true) (throwReply : Bool) : IO Unit := do
  let reached ← reachRegistration graph throwReply
  let _universal := GraphState.applyKeepGoing_retainedReplies run ordered [] reached.hit
    reached.callee reached.argument reached.route reached.allocated
  checkActualWorld graph moved throwReply reached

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

private def emitFiniteReplyEvidence (outputDir : String) : IO Unit := do
  checkFiniteReplyPrefix
  let graph ← parseGraph finiteReplySource
  let moved ← IO.ofExcept
    ((applyAll (·.apply · []) graph (finiteReplyOperations graph.entry)).mapError (·.refusal.reason))
  unless moved.layout.proof matches .ordered _ do
    throw (IO.userError "the finite-reply graph did not retain its ordered check")
  let checkedGraph := moved.checked
  let [part] := checkedGraph.parts | throw (IO.userError "expected one checked source part")
  let planned ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms checkedGraph.program checkedGraph.nodes
    finiteReplySource (some graph.entry) part.renames.display)
  let original ← IO.ofExcept (ESTree.OutputCheck.original finiteReplySource part.renames)
  let root := System.FilePath.mk outputDir
  let originalEntry := root / "original" / graph.entry
  IO.FS.createDirAll (originalEntry.parent.getD root)
  IO.FS.writeFile originalEntry finiteReplySource
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let text ← IO.ofExcept (ESTree.Print.program original ast)
    let output := root / "emitted" / name
    IO.FS.createDirAll (output.parent.getD (root / "emitted"))
    IO.FS.writeFile output text
    let read ← IO.ofExcept (NativeJs.resolveSource text)
    let verified ← IO.ofExcept (ESTree.OutputCheck.compare original ast read.program)
    files := files.insert name (restoreProgram part.renames.restore (fun _ => true) name verified)
  discard <| IO.ofExcept
    (CoreJS.ConstructedOutput.checkConstructedOutput files checkedGraph.program .openWorldReferences)
  IO.FS.writeFile (root / "observations.json") finiteReplyObservationJson.compress

def test : IO Unit := do
  let graph ← parseGraph
    ("export let live = false; " ++
      "function read(next) { live = next; return localLater; let localLater = false; } " ++
      "const savedRegister = register; const spare = 1; const result = savedRegister(read); " ++
      "export const seen = live; export const observed = observe(live); " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let callbackMove : Operation := .move ⟨graph.entry, "callback.mjs", [0, 1], .exact []⟩
  let savedMove : Operation := .move ⟨graph.entry, "saved.mjs", [2], .exact []⟩
  let strictOps := [callbackMove, savedMove]
  match accepted : applyAll (·.apply · []) graph strictOps with
  | .error refusal => throw (IO.userError (toString refusal))
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkStrictWorld graph moved accepted ordered false
      checkStrictWorld graph moved accepted ordered true
    else throw (IO.userError "the strict operation sequence lost ordered links")

  let refusedMove : Operation := .move ⟨graph.entry, "refused.json", [3], .exact []⟩
  let keepGoingOps := [callbackMove, refusedMove, savedMove]
  let step := leveled (fun state : GraphState => state.layout.strength) (·.apply · [])
  match run : applyKeepGoing step (graph, #[]) keepGoingOps with
  | ((moved, levels), refused) =>
    match refused with
    | [refusal] =>
      unless refusal.operation == 2 && levels.size == 2 do
        throw (IO.userError "keep-going did not retain the two accepted requests around its refusal")
    | _ => throw (IO.userError "keep-going did not record its single refused request")
    let acceptedOps := acceptedOperations keepGoingOps refused
    unless acceptedOps.length == 2 &&
        acceptedOps[0]?.map Operation.targets == some ["callback.mjs"] &&
        acceptedOps[1]?.map Operation.targets == some ["saved.mjs"] &&
        acceptedOps[0]?.map Operation.modules == some [graph.entry] &&
        acceptedOps[1]?.map Operation.modules == some [graph.entry] do
      throw (IO.userError "keep-going did not compose the expected accepted subset")
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkKeepGoingWorld graph moved run ordered false
      checkKeepGoingWorld graph moved run ordered true
    else throw (IO.userError "the keep-going accepted subset lost ordered links")

  checkFiniteReplyPrefix

end EsmSplit.Approaches.Operations

public def main (args : List String) : IO Unit := do
  match args with
  | [] => EsmSplit.Approaches.Operations.test
  | [outputDir] => EsmSplit.Approaches.Operations.emitFiniteReplyEvidence outputDir
  | _ => throw (IO.userError "expected no arguments or one evidence output directory")
