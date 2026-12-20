module

import Operations.Startup.Transfer
import Operations.Graph.Readback.Trace
import Operations.Graph.Realization
import Operations.Graph.Readback.ThenStep
import Operations.Graph.Readback.Rejection
import Operations.Graph.Readback.Continuation
import Operations.Graph.Readback.Delivery
import Operations.Graph.Readback.JobPrefix
import Operations.Graph.Readback.Completion
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private structure StagedGraphReadback (state : GraphState) where
  actual : Except String Program
  decoded : actual = .ok state.checked.program
  installed : reinstall actual state.templates = .ok state.layout.installed

private structure GraphPublication (state : GraphState) where
  staged : StagedGraphReadback state
  result : Except String Unit
  outputExists : Bool
  entryExists : Bool
  secondaryExists : Bool

private def replaceJobHead {w : World} (state : State w) (job : Job) : Option (State w) :=
  match state.jobs.toList with
  | _ :: later => some { state with jobs := job :: later |>.toArray }
  | [] => none

private def replaceObject {w : World} (state : State w) (address : Addr) (object : Obj) : State w :=
  { state with heap := state.heap.modify address.region (·.set! address.index object) }

/-- Refuse only at invocation, after the real capture and resolver checks. -/
private def refuseBody {w : World} (state : State w) (handler : Addr) : IO (State w) := do
  let some obj := state.objAt handler | throw (IO.userError "missing test handler")
  let some (.closure _ env fields) := obj.code | throw (IO.userError "expected a test closure")
  let blocked := Func.opaque (.fixed "blocked") .normal false 1 0 0 [] (.refused "unsupported body")
  return replaceObject state handler { obj with code := some (.closure blocked env fields) }

private def expectUnsupportedControl {w : World} {α : Type} (expected : String) (jobs : Array Job)
    (result : Res w α) : IO Unit := do
  match result with
  | .unknown (.model why) state =>
    unless why == expected && state.jobs == jobs do
      throw (IO.userError s!"negative control refused incorrectly: {why}")
  | .unknown why _ => throw (IO.userError s!"negative control stopped for a non-model reason: {why}")
  | .ok _ _ => throw (IO.userError "negative control unexpectedly succeeded")
  | .throw _ _ => throw (IO.userError "negative control unexpectedly threw")
  | .fuel => throw (IO.userError "negative control exhausted fuel")
  | .violated promise => throw (IO.userError s!"negative control violated {promise}")

private def checkStagedThenStep
    {world : World} {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {progressAddr decoyAddr : Addr} {final : State world}
    (validCapabilityFor : State world → Addr → PromiseCapability → Bool)
    (sourceRun : beforeJobs world display fuel source = .ok () final)
    (installation : reinstall actual templates = .ok installed)
    (progressReadback : StartupTraceReadback installed display fuel module "progress"
      progressAddr final (.ok ()) (readCell progressAddr final)) : IO Unit := do
  let [job] := final.jobs.toList
    | throw (IO.userError "expected the traced startup's one FIFO job")
  let .reaction .fulfill (some capability) (some (.obj handler)) argument := job
    | throw (IO.userError "the traced FIFO head was not an ordinary fulfilled then reaction")
  unless argument == .undef do
    throw (IO.userError "the queued then reaction lost its actual undefined argument")
  let .obj capabilityPromise := capability.promise
    | throw (IO.userError "the queued then reaction lost its derived Promise")
  let some handlerObject := final.objAt handler
    | throw (IO.userError "the queued then reaction's stored handler is missing")
  let some (.closure handlerFunction captured handlerFields) := handlerObject.code
    | throw (IO.userError "the queued then reaction's stored handler is not the expected closure")
  unless captured.vars.lookup "progress" == some progressAddr do
    throw (IO.userError "the stored then handler did not capture the live progress export cell")
  let validHandlerFor : State world → Addr → Bool := validThenHandler handler progressAddr
  let stagedStepEq := runDecodedStartupThenHead_eq_of_traceReadback
    validCapabilityFor validHandlerFor sourceRun installation progressReadback
  have sourceHeadEq :
      runCheckedStartupThenHead world validCapabilityFor validHandlerFor display fuel source =
        runThenFulfillmentHead fuel validCapabilityFor validHandlerFor final := by
    rw [runCheckedStartupThenHead, sourceRun, Res.bindM]
  let decodedHeadEq := (congrArg some sourceHeadEq).symm.trans stagedStepEq
  match directStep : runThenFulfillmentHead fuel validCapabilityFor validHandlerFor final with
  | .ok (settledPromise, .undef) afterStep =>
    have stagedResult :
        runDecodedStartupThenHead (actual := actual) world validCapabilityFor validHandlerFor display fuel templates =
          some (.ok (settledPromise, .undef) afterStep) := by
      rw [← decodedHeadEq, directStep]
    match stagedStep : runDecodedStartupThenHead (actual := actual) world validCapabilityFor validHandlerFor display fuel templates with
    | some (.ok (stagedPromise, .undef) stagedAfter) =>
      have samePostState : Res.ok (settledPromise, Val.undef) afterStep =
          Res.ok (stagedPromise, Val.undef) stagedAfter :=
        Option.some.inj (stagedResult.symm.trans stagedStep)
      let _samePostState := samePostState
      unless settledPromise == capabilityPromise do
        throw (IO.userError "the queued capability settled a different Promise")
      unless stagedPromise == capabilityPromise do
        throw (IO.userError "the staged capability settled a different Promise")
      unless afterStep.jobs.toList == [] do
        throw (IO.userError "the FIFO job step did not leave the traced queue tail")
      let some settledObject := afterStep.objAt capabilityPromise
        | throw (IO.userError "the capability Promise disappeared after settlement")
      unless settledObject.promise == some (.fulfilled .undef) do
        throw (IO.userError "the handler's undefined completion did not fulfill its capability Promise")
      let .ok (.num 2) _ := readCell progressAddr afterStep
        | throw (IO.userError "the real progress export did not advance to 2 after its queued handler")
      let .ok (.num 2) _ := readCell progressAddr stagedAfter
        | throw (IO.userError "the staged output did not read 2 from the same progress export")
      unless progressAddr != decoyAddr do
        throw (IO.userError "the progress export unexpectedly aliases the same-valued decoy")
      let .ok (.num 42) _ := readCell decoyAddr afterStep
        | throw (IO.userError "the post-step wrong-cell control no longer reads the decoy value")

      -- An absent capability may be valid for await, but cannot settle this then.
      let missing := Job.reaction .fulfill none (some (.obj handler)) argument
      expectUnsupportedControl "the FIFO head is not an ordinary then reaction" #[missing]
        (runThenFulfillmentHead fuel validCapabilityFor validHandlerFor { final with jobs := #[missing] })

      let malformedCapability := { capability with resolve := capability.reject }
      let malformedJob := .reaction .fulfill (some malformedCapability) (some (.obj handler)) argument
      let some malformedState := replaceJobHead final malformedJob
        | throw (IO.userError "could not mutate the traced FIFO head for the capability control")
      expectUnsupportedControl "the then reaction capability has malformed resolving functions"
        malformedState.jobs (runThenFulfillmentHead fuel validCapabilityFor validHandlerFor malformedState)

      let changedHandlerJob := .reaction .fulfill (some capability) (some (.obj capabilityPromise)) argument
      let some changedHandlerState := replaceJobHead final changedHandlerJob
        | throw (IO.userError "could not mutate the traced FIFO head for the handler control")
      expectUnsupportedControl "the then reaction handler does not retain the traced public-cell capture"
        changedHandlerState.jobs (runThenFulfillmentHead fuel validCapabilityFor validHandlerFor changedHandlerState)

      let changedCaptured := { captured with
        vars := ("progress", decoyAddr) :: captured.vars.filter (fun binding => binding.1 != "progress") }
      let changedHandlerObject := { handlerObject with
        code := some (.closure handlerFunction changedCaptured handlerFields) }
      let changedCaptureState := replaceObject final handler changedHandlerObject
      expectUnsupportedControl "the then reaction handler does not retain the traced public-cell capture"
        changedCaptureState.jobs
        (runThenFulfillmentHead fuel validCapabilityFor validHandlerFor changedCaptureState)

      let unsupportedJob := .reaction .reject (some capability) (some (.obj handler)) argument
      let some unsupportedState := replaceJobHead final unsupportedJob
        | throw (IO.userError "could not mutate the traced FIFO head for the unsupported-head control")
      expectUnsupportedControl "unexpected reaction type at the FIFO head"
        unsupportedState.jobs (runThenFulfillmentHead fuel validCapabilityFor validHandlerFor unsupportedState)
    | some (.ok (_, _) _) => throw (IO.userError "the staged then step returned an unsupported handler result")
    | some (.throw _ _) => throw (IO.userError "the staged then handler threw")
    | some (.unknown why _) => throw (IO.userError s!"the staged then step was unsupported: {why}")
    | some .fuel => throw (IO.userError "the staged then step exhausted fuel")
    | some (.violated promise) => throw (IO.userError s!"the staged then step violated {promise}")
    | none => throw (IO.userError "the staged decoded program could not install its templates")
  | .ok (_, _) _ => throw (IO.userError "the traced then handler returned an unsupported primitive result")
  | .throw _ _ => throw (IO.userError "the traced then handler threw")
  | .unknown why _ => throw (IO.userError s!"the traced then step was unsupported: {why}")
  | .fuel => throw (IO.userError "the traced then step exhausted fuel")
  | .violated promise => throw (IO.userError s!"the traced then step violated {promise}")

private def checkRejectionResult {w : World} (side : String)
    (cells : ThenRejection.Cells) (listener : PromiseReaction) (added : Addr)
    (atThrow : Array Job) (expected : ThenRejection.Observation)
    (result : Res w (ThenRejection.Observation × State w)) : IO Unit := do
  match result with
  | .ok (observation, thrown) state =>
    unless thrown.jobs == atThrow &&
        (thrown.objAt expected.promise).bind Obj.promise == some (.pending [listener]) do
      throw (IO.userError s!"{side}: the new job must precede rejection")
    let .ok (.num 3) _ := readCell cells.progress thrown
      | throw (IO.userError s!"{side}: missing progress at throw")
    let .ok (.num 43) _ := readCell cells.written thrown
      | throw (IO.userError s!"{side}: missing write at throw")
    for snapshot in [thrown, state] do
      let .ok (.obj promise) _ := readCell cells.added snapshot
        | throw (IO.userError s!"{side}: the handler did not publish the new promise")
      unless promise == added && (snapshot.objAt promise).bind Obj.promise == some (.pending []) do
        throw (IO.userError s!"{side}: added promise changed or settled early")
    unless observation == expected && state.jobs == expected.pending do
      throw (IO.userError s!"{side}: wrong live writes, reason, derived promise or pending FIFO")
    unless (state.objAt expected.promise).bind Obj.promise == some (.rejected expected.reason) do
      throw (IO.userError s!"{side}: missing rejection on the exported promise")
  | .throw _ _ => throw (IO.userError s!"{side}: a throw escaped the reaction")
  | .unknown why _ => throw (IO.userError s!"{side}: unsupported reaction: {why}")
  | .fuel => throw (IO.userError s!"{side}: reaction exhausted fuel")
  | .violated premise => throw (IO.userError s!"{side}: violated {premise}")

private structure ReactionPromises where
  derived : Addr
  waiting : Addr
  added : Addr
  observed : Addr

private def checkContinuation {w : World} (side : String) (cells : ThenRejection.Cells)
    (promises : ReactionPromises) (added listener : Job)
    (result : Res w (List (Val × State w))) : IO Unit := do
  let checkState (state : State w) (progress : Float) (jobs : Array Job) (newSlot last : PromiseSlot) := do
    let .ok (.num current) _ := readCell cells.progress state
      | throw (IO.userError s!"{side}: missing public progress")
    let .ok (.num 43) _ := readCell cells.written state
      | throw (IO.userError s!"{side}: lost the write before the throw")
    unless current == progress && state.jobs == jobs do
      throw (IO.userError s!"{side}: incorrect progress or queue after {progress}")
    let slot (a : Addr) := (state.objAt a).bind Obj.promise
    unless slot promises.derived == some (.rejected (.num 43)) &&
        slot promises.waiting == some (.fulfilled .undef) &&
        slot promises.added == some newSlot &&
        slot promises.observed == some last do
      throw (IO.userError s!"{side}: wrong promise settlement after {progress}")
  match result with
  | .ok [(.undef, first), (.num 345, second), (.num 43, third)] final =>
    checkState first 34 #[added, listener] (.pending []) (.pending [])
    checkState second 345 #[listener] (.fulfilled (.num 345)) (.pending [])
    checkState third 3456 #[] (.fulfilled (.num 345)) (.fulfilled (.num 43))
    checkState final 3456 #[] (.fulfilled (.num 345)) (.fulfilled (.num 43))
  | .ok _ _ => throw (IO.userError s!"{side}: expected undefined, 345, then 43")
  | .throw _ _ => throw (IO.userError s!"{side}: escaped throw in continuation")
  | .unknown why _ => throw (IO.userError s!"{side}: unsupported continuation: {why}")
  | .fuel => throw (IO.userError s!"{side}: exhausted continuation fuel")
  | .violated premise => throw (IO.userError s!"{side}: violated {premise}")

private structure DeliveryCells where
  callbackThrows : Bool
  callback : Addr
  deliver : Addr
  delivery : Addr
  other : Addr
  trailing : Addr

private def checkDelivery {w : World} (side : String) (cells : ThenRejection.Cells)
    (promises : ReactionPromises) (delivery : Addr) (callbackThrows : Bool)
    (waitingListener trailing : PromiseReaction) (added listener delivered : Job)
    (result : Res w (DeliveryCompletion.Result w)) : IO Unit := do
  let value := Val.num (if callbackThrows then 34 else 35)
  let settled := if callbackThrows then PromiseSlot.rejected value else .fulfilled value
  let checkState (state : State w) (progress : Float) (jobs : Array Job)
      (waitingSlot addedSlot observedSlot deliverySlot : PromiseSlot) := do
    let .ok (.num current) _ := readCell cells.progress state
      | throw (IO.userError s!"{side}: missing live progress")
    let .ok (.num 43) _ := readCell cells.written state
      | throw (IO.userError s!"{side}: lost write before rejection")
    unless current == progress && state.jobs == jobs do
      throw (IO.userError s!"{side}: wrong progress or residual FIFO at {progress}")
    let slot (a : Addr) := (state.objAt a).bind Obj.promise
    unless slot promises.derived == some (.rejected (.num 43)) &&
        slot promises.waiting == some waitingSlot && slot promises.added == some addedSlot &&
        slot promises.observed == some observedSlot && slot delivery == some deliverySlot do
      throw (IO.userError s!"{side}: wrong promise settlement at {progress}")
  match result with
  | .ok ⟨trace, out, live⟩ final =>
    let [(.num 345, first), (.num 43, second)] := trace.later
      | throw (IO.userError s!"{side}: incomplete delivery trace")
    match trace.completion with
    | .ok (.num 35) => if callbackThrows then throw (IO.userError s!"{side}: lost throw")
    | .error (.num 34) => unless callbackThrows do throw (IO.userError s!"{side}: lost return")
    | _ => throw (IO.userError s!"{side}: wrong result from waiting handler")
    unless out == value do throw (IO.userError s!"{side}: lost waiting result")
    let pending := PromiseSlot.pending []
    let appended := PromiseSlot.fulfilled (.num 345)
    let observed := PromiseSlot.fulfilled (.num 43)
    let observing := PromiseSlot.pending [trailing]
    let residual := trailing.job .fulfill (.num 43)
    let progress : Float := if callbackThrows then 34568 else 34567
    checkState trace.returned 34 #[added, listener] (.pending [waitingListener]) pending observing pending
    checkState trace.settled 34 #[added, listener, delivered] settled pending observing pending
    checkState first 345 #[listener, delivered] settled appended observing pending
    checkState second 3456 #[delivered, residual] settled appended observed pending
    checkState final progress #[residual] settled appended observed (.fulfilled value)
    unless live == .num progress do throw (IO.userError s!"{side}: stale delivery read")
  | .throw _ _ => throw (IO.userError s!"{side}: escaped delivery throw")
  | .unknown why _ => throw (IO.userError s!"{side}: unsupported delivery: {why}")
  | .fuel => throw (IO.userError s!"{side}: exhausted delivery fuel")
  | .violated premise => throw (IO.userError s!"{side}: violated {premise}")

private def checkStagedRejection
    {world : World} {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State world}
    (valid : State world → Addr → PromiseCapability → Bool)
    (cells : ThenRejection.Cells) (waitingCell observed : Addr)
    (bound : State world → BoundFunctions.State) (retained : Option DeliveryCells)
    (sourceRun : beforeJobs world display fuel source = .ok () final)
    (installation : reinstall actual templates = .ok installed)
    (progressReadback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final)) : IO Unit := do
  let [.reaction .fulfill (some cap) (some (.obj thrower)) (.num 2), waiting] := final.jobs.toList
    | throw (IO.userError "expected a fulfilled head with argument 2 and one waiting job")
  let .reaction .fulfill (some waitingCap) (some (.obj waiter)) .undef := waiting
    | throw (IO.userError "the independent waiting reaction was lost")
  let .ok (.num 0) _ := readCell cells.written final
    | throw (IO.userError "the handler ran during synchronous startup")
  let .ok (.obj derived) _ := readCell cells.derived final
    | throw (IO.userError "missing exported derived promise")
  let .ok (.obj waitingPromise) _ := readCell waitingCell final
    | throw (IO.userError "missing exported waiting promise")
  let .ok (.obj next) _ := readCell observed final
    | throw (IO.userError "missing exported listener promise")
  let some (.pending [listener]) := (final.objAt derived).bind Obj.promise
    | throw (IO.userError "the derived promise should have one pending listener")
  unless waitingPromise != next && waitingPromise != derived && waitingCap.promise == .obj waitingPromise &&
      derived != next && cap.promise == .obj derived && listener.onRejected.isSome &&
      (listener.capability.map (·.promise)) == some (.obj next) do
    throw (IO.userError "the reaction chain does not match the exported promises")
  let .ok .undef _ := readCell cells.added final
    | throw (IO.userError "the new promise already existed at startup")
  let .ok (.obj append) _ := readCell cells.append final
    | throw (IO.userError "missing exported append handler")
  have equal := ThenRejection.staged_eq valid cells sourceRun installation progressReadback
  let original := ThenRejection.run world valid cells display fuel source
  let .ok (_, thrown) afterThrow := original
    | throw (IO.userError "the enqueuing handler did not reject")
  let .ok (.obj added) _ := readCell cells.added thrown
    | throw (IO.userError "missing the new promise at throw")
  let [_, .reaction .fulfill (some addedCap) _ _] := thrown.jobs.toList
    | throw (IO.userError "the handler did not enqueue a fulfilled reaction")
  unless added != derived && added != waitingPromise && added != next &&
      addedCap.promise == .obj added && valid thrown added addedCap do
    throw (IO.userError "the new capability does not resolve its own exported promise")
  let addedJob := Job.reaction .fulfill (some addedCap) (some (.obj append)) (.num 5)
  let listenerJob := listener.job .reject (.num 43)
  let expected : ThenRejection.Observation := {
    promise := derived, reason := .num 43, progress := .num 3, written := .num 43
    pending := #[waiting, addedJob, listenerJob] }
  let check := fun side => checkRejectionResult side cells listener added #[waiting, addedJob] expected
  check "source" original
  match decoded : ThenRejection.staged world valid cells display fuel actual templates with
  | .error why => throw (IO.userError s!"could not install staged program: {why}")
  | .ok (.ok (o, mid) state) =>
    have _samePostState : Res.ok (o, mid) state = original := Except.ok.inj (decoded.symm.trans equal)
    check "installed" (.ok (o, mid) state)
    match drained : Machine.drainJobs fuel (fuel - 1) state with
    | .ok () done =>
      have _production : Machine.runProgram world display fuel installed = .ok () done :=
        (ThenRejection.staged_production installation decoded).trans drained
      let .ok (.num progress) _ := readCell cells.progress done
        | throw (IO.userError "missing progress after rejection and drain")
      let expectedProgress : Float := match retained with
        | none => 3456
        | some extra => if extra.callbackThrows then 345689 else 345679
      unless done.jobs.isEmpty && progress == expectedProgress do
        throw (IO.userError "the installed drain lost a reaction")
    | _ => throw (IO.userError "installed reaction suffix did not complete")
  | .ok result => check "installed" result

  let some (.obj listenerHandler) := listener.onRejected
    | throw (IO.userError "the rejection listener lost its closure")
  let promises : ReactionPromises := ⟨derived, waitingPromise, added, next⟩
  if let some extra := retained then
    let .ok (.obj callback) _ := readCell extra.callback final
      | throw (IO.userError "missing exported callback")
    let some slot := final.world.handed.toList.findIdx? (· == callback)
      | throw (IO.userError "the callback was not handed to the world")
    let target : RetainedDelivery.Target := ⟨extra.deliver, slot, callback, cells.progress, waitingPromise⟩
    unless RetainedDelivery.retained (bound final) target final do
      throw (IO.userError "bind did not retain the exported callback")
    let .ok (.obj delivery) _ := readCell extra.delivery final
      | throw (IO.userError "missing delivery promise")
    let some (.pending [reaction]) := (final.objAt waitingPromise).bind Obj.promise
      | throw (IO.userError "expected a listener on the waiting promise")
    let some deliveryCap := reaction.capability | throw (IO.userError "missing delivery capability")
    let observation : DeliveryCompletion.Observation := ⟨extra.delivery, delivery, reaction, deliveryCap⟩
    let .ok (.obj trailing) _ := readCell extra.trailing final | throw (IO.userError "missing trailing promise")
    let some (.pending [trailer]) := (final.objAt next).bind Obj.promise
      | throw (IO.userError "missing independent trailing listener")
    unless ![derived, waitingPromise, added, next, trailing].contains delivery &&
        trailer.capability.map (·.promise) == some (.obj trailing) &&
        DeliveryCompletion.allocated valid waitingPromise observation final do
      throw (IO.userError "unexpected promise identity or early delivery")
    let delivered := if extra.callbackThrows then reaction.job .reject (.num 34) else reaction.job .fulfill (.num 35)
    let .reaction _ _ (some (.obj finish)) _ := delivered
      | throw (IO.userError "missing delivery listener")
    let capture := fun (s : State world) (h : Addr) =>
      (h == append || h == listenerHandler || h == finish) && validThenHandler h cells.progress s h
    let run := fun budget => DeliveryCompletion.complete budget valid bound target waiting capture
      [addedJob, listenerJob] observation
    let checkTrace := fun side =>
      checkDelivery side cells promises delivery extra.callbackThrows reaction trailer addedJob listenerJob delivered
    have transported := DeliveryCompletion.staged_eq valid cells sourceRun installation progressReadback (run fuel)
    let originalTrace := DeliveryCompletion.resume (run fuel) original
    checkTrace "source" originalTrace
    match decoded : DeliveryCompletion.resume (run fuel) <$>
        ThenRejection.staged world valid cells display fuel actual templates with
    | .error why => throw (IO.userError s!"delivery installation failed: {why}")
    | .ok (.ok r reached) =>
      have _sameStates : Res.ok r reached = originalTrace := Except.ok.inj (decoded.symm.trans transported)
      checkTrace "installed" (.ok r reached)
      if empty : reached.jobs = #[] then
        throw (IO.userError "expected a residual job at the named delivery")
      else
        have _exhausted : ∃ first before,
            ThenRejection.staged world valid cells display fuel actual templates = .ok (.ok first before) ∧
            Machine.drainJobs fuel 4 before = .fuel := by
          obtain ⟨first, before, _, prior, ran, _⟩ := DeliveryCompletion.staged_success decoded
          exact ⟨first, before, prior, (Machine.runJobPrefix_pending ran empty).1⟩
        pure ()
      unless (reached.objAt trailing).bind Obj.promise == some (.pending []) do
        throw (IO.userError "delivery consumed the independent job")
    | .ok result => checkTrace "installed" result

    -- The fifth dispatch reads the value at delivery and appends its own digit.
    let .fuel := Machine.drainJobs fuel 4 afterThrow
      | throw (IO.userError "the named delivery was mistaken for a checkpoint")
    let .ok () drained := Machine.drainJobs fuel 5 afterThrow
      | throw (IO.userError "the independent listener did not finish")
    let .ok (.num progress) _ := readCell cells.progress drained
      | throw (IO.userError "missing live progress after the checkpoint")
    let prior : Float := if extra.callbackThrows then 34568 else 34567
    unless drained.jobs.isEmpty && progress == prior * 10 + 9 &&
        (drained.objAt trailing).bind Obj.promise == some (.fulfilled (.num prior)) do
      throw (IO.userError "the trailing listener saw the wrong delivery state")

    -- Substitute another real closure with the same live capture and digit update.
    let swapped := { afterThrow with world := { afterThrow.world with
      handed := afterThrow.world.handed.set! slot append } }
    expectUnsupportedControl "unexpected retained callback" afterThrow.jobs (run fuel swapped)
    expectUnsupportedControl "unexpected FIFO head" #[addedJob, listenerJob]
      (run fuel { afterThrow with jobs := #[addedJob, listenerJob] })
    expectUnsupportedControl "unexpected FIFO head" #[listenerJob, delivered]
      (run fuel { afterThrow with jobs := #[waiting, listenerJob] })
    let blocked ← refuseBody afterThrow callback
    expectUnsupportedControl "deferred function blocked: unsupported body" #[addedJob, listenerJob]
      (run fuel blocked)
    let .ok completed reached := originalTrace | throw (IO.userError "missing completed trace")
    let [_, (_, last)] := completed.trace.later | throw (IO.userError "missing listener state")
    let finishStep := fun budget obs => DeliveryCompletion.finish budget valid capture obs
      completed.trace.completion cells.progress
    let residual := trailer.job .fulfill (.num 43)
    let .ok (.obj other) _ := readCell extra.other reached | throw (IO.userError "missing decoy")
    unless other != delivery &&
        (reached.objAt other).bind Obj.promise == some (.fulfilled completed.value) do
      throw (IO.userError "expected distinct promises with equal fulfillment")
    -- Accept both endpoints but reject the intermediate handler state: progress
    -- has advanced there while the delivery promise is still pending.
    let endpointsOnly := fun (s : State world) p c =>
      valid s p c && ((s.cellAt cells.progress).bind Binding.value == some (.num 3456) ||
        (s.objAt delivery).bind Obj.promise == some (.fulfilled completed.value))
    expectUnsupportedControl "delivery already resolved or wrong resolver" #[residual]
      (DeliveryCompletion.finish fuel endpointsOnly capture observation completed.trace.completion cells.progress last)
    -- Keep the job, resolver and value unchanged. Only the public name differs.
    expectUnsupportedControl "wrong delivery settlement or identity" #[residual]
      (finishStep fuel { observation with named := extra.other } last)
    expectUnsupportedControl "unexpected delivery head" #[residual]
      (finishStep fuel observation { last with jobs := #[residual] })
    let some fulfilled := reached.objAt delivery | throw (IO.userError "missing delivery slot")
    expectUnsupportedControl "the then reaction capability Promise is not pending" last.jobs
      (finishStep fuel observation (replaceObject last delivery fulfilled))
    -- Match the changed head too: the capability check must reject the resolver.
    let badCap := { deliveryCap with resolve := waitingCap.resolve }
    let bad := { observation with cap := badCap, listener := { reaction with capability := some badCap } }
    let some changed := replaceJobHead last (bad.job completed.trace.completion)
      | throw (IO.userError "missing delivery job")
    expectUnsupportedControl "the then reaction capability has malformed resolving functions" changed.jobs
      (finishStep fuel bad changed)
    let .fuel := finishStep 0 observation last
      | throw (IO.userError "listener fuel counted as delivery")
    -- With no trailing job even an empty FIFO can leave delivery pending.
    let blockedLast ← refuseBody last finish
    let stopped := finishStep fuel observation { blockedLast with jobs := #[delivered] }
    expectUnsupportedControl "deferred function blocked: unsupported body" #[] stopped
    let .unknown _ state := stopped | throw (IO.userError "lost stopped delivery")
    let .ok (.num 3456) _ := readCell cells.progress state
      | throw (IO.userError "lost the successful prefix before the stop")
    unless (state.objAt delivery).bind Obj.promise == some (.pending []) do
      throw (IO.userError "a stopped listener settled delivery")
    let .fuel := run 0 afterThrow
      | throw (IO.userError "exhausted delivery became a completed trace")
    return
  let capture := fun (s : State world) (h : Addr) =>
    (h == waiter || h == append || h == listenerHandler) && validThenHandler h cells.progress s h
  let jobs := [waiting, addedJob, listenerJob]
  let continueTrace := ReactionTrace.resume fuel valid capture jobs
  have transported := ReactionTrace.resume_staged_eq valid cells sourceRun installation progressReadback capture jobs
  let originalTrace := continueTrace original
  checkContinuation "source" cells promises addedJob listenerJob originalTrace
  match decoded : continueTrace <$> ThenRejection.staged world valid cells display fuel actual templates with
  | .error why => throw (IO.userError s!"staged continuation installation failed: {why}")
  | .ok result =>
    have _sameStates : result = originalTrace := Except.ok.inj (decoded.symm.trans transported)
    checkContinuation "installed" cells promises addedJob listenerJob result

  -- Challenge the post-rejection FIFO without using any control to construct the positive trace.
  for a in [waitingPromise, next] do
    unless (afterThrow.objAt a).bind Obj.promise == some (.pending []) do
      throw (IO.userError "a continuation promise settled before its job")
  for (queue, remaining) in [(#[addedJob, waiting, listenerJob], #[addedJob, waiting, listenerJob]),
      (#[waiting, listenerJob, addedJob], #[listenerJob, addedJob])] do
    expectUnsupportedControl "unexpected FIFO head" remaining
      (ReactionTrace.steps fuel valid capture jobs { afterThrow with jobs := queue })
  let badCap := { waitingCap with resolve := cap.resolve }
  let badJob := Job.reaction .fulfill (some badCap) (some (.obj waiter)) .undef
  let some badQueue := replaceJobHead afterThrow badJob
    | throw (IO.userError "missing waiting job")
  let .unknown (.model "the then reaction capability has malformed resolving functions") _ :=
      ReactionTrace.step fuel valid capture badJob badQueue
    | throw (IO.userError "accepted another promise's resolving function")
  let .ok [(_, afterWait), (_, afterAdded), _] _ := originalTrace
    | throw (IO.userError "missing intermediate state")

  -- Match the altered record so the capability check itself must refuse it.
  for malformed in [{ addedCap with resolve := waitingCap.resolve },
      { addedCap with reject := cap.reject }] do
    let job := Job.reaction .fulfill (some malformed) (some (.obj append)) (.num 5)
    let some changed := replaceJobHead afterWait job | throw (IO.userError "missing added job")
    expectUnsupportedControl "the then reaction capability has malformed resolving functions"
      changed.jobs (ReactionTrace.step fuel valid capture job changed)

  let some obj := afterWait.objAt append | throw (IO.userError "missing append")
  let some (.closure fn env fields) := obj.code | throw (IO.userError "expected append closure")
  let wrongEnv := { env with vars := ("progress", cells.written) :: env.vars }
  let wrongCapture := replaceObject afterWait append { obj with code := some (.closure fn wrongEnv fields) }
  expectUnsupportedControl "the then reaction handler does not retain the traced public-cell capture"
    afterWait.jobs (ReactionTrace.step fuel valid capture addedJob wrongCapture)
  let refused := "deferred function blocked: unsupported body"
  let blockedThrow ← refuseBody final thrower
  expectUnsupportedControl refused #[waiting] (continueTrace (ThenRejection.step fuel valid cells blockedThrow))
  -- Install the blocked handler before the throw enqueues it. The rejection
  -- still succeeds, but the full drain stops between the two listeners.
  let blocked ← refuseBody final append
  match step : ThenRejection.step fuel valid cells blocked with
  | .ok (_, _) after =>
    expectUnsupportedControl refused #[listenerJob] (ReactionTrace.steps fuel valid capture jobs after)
    -- The waiting handler succeeds. Its checked state is the starting point
    -- for the blocked append only when the budget covers both dispatches.
    match checked : ReactionTrace.steps fuel valid capture [waiting] after with
    | .ok _ paused =>
      unless paused.jobs == #[addedJob, listenerJob] do
        throw (IO.userError "the waiting handler lost or reordered a listener")
      have _budgets : Machine.drainJobs fuel 0 after = .fuel ∧
          Machine.drainJobs fuel 2 after = Machine.drainJobs fuel 1 paused := by
        have matched := ReactionTrace.steps_match [.obj waitingPromise, .obj next] checked
        obtain ⟨_, ran, _, drains, _⟩ := ReactionTrace.steps_transfer checked matched
        cases (ReactionTrace.steps_prefix checked).symm.trans ran
        exact ⟨drains 0, drains 2⟩
      let .fuel := Machine.drainJobs fuel 1 after
        | throw (IO.userError "the blocked append ran on the waiting handler's budget")
      expectUnsupportedControl (α := Unit) refused #[listenerJob] (Machine.drainJobs fuel 2 after)
    | _ => throw (IO.userError "the blocked append prevented the waiting handler's write")
    match residual : Machine.drainJobs fuel (fuel - 1) after with
    | .unknown why stopped =>
      have _production : Machine.drainJobs fuel fuel blocked = .unknown why stopped :=
        (ThenRejection.step_drain step).trans residual
      expectUnsupportedControl (α := Unit) refused #[listenerJob] (.unknown why stopped)
      let .ok (.num 34) _ := readCell cells.progress stopped
        | throw (IO.userError "the stopped drain lost the waiting handler's write")
      pure ()
    | _ => throw (IO.userError "blocked append was mistaken for a completed drain")
  | _ => throw (IO.userError "the deferred append prevented the first rejection")
  let .fuel := ReactionTrace.steps 0 valid capture [addedJob, listenerJob] afterWait
    | throw (IO.userError "exhausted added job became a successful continuation")
  let .unknown (.model "the then reaction handler does not retain the traced public-cell capture") _ :=
      ReactionTrace.step fuel valid (validThenHandler listenerHandler cells.written) listenerJob afterAdded
    | throw (IO.userError "accepted a different public cell for the listener capture")
  let .fuel := ReactionTrace.step 0 valid capture listenerJob afterAdded
    | throw (IO.userError "listener fuel exhaustion became a successful settlement")

  -- Point the checker at a different real promise. Do not change the job,
  -- the resolving functions, the handler or the startup heap.
  let wrong := { cells with derived := observed }
  let .unknown (.model "the queued capability does not target the exported Promise") _ :=
      ThenRejection.step fuel valid wrong final
    | throw (IO.userError "wrong exported capability was not refused")
  let .fuel := ThenRejection.step 0 valid cells final
    | throw (IO.userError "handler fuel exhaustion became an observable rejection")

private def printGraphFor (input : GraphInput) (state : GraphState)
    (expectedFiles : List String) (requiredRename : Option (String × String))
    (check : StagedGraphReadback state → IO (Except String Unit)) : IO (GraphPublication state) := do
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
  if let some rename := requiredRename then
    unless checked.parts.any (fun part => part.renames.contains rename) do
      throw (IO.userError "the staged output did not use the required accepted rename")
  let [entryName, secondaryName] := expectedFiles
    | throw (IO.userError "readback fixture must expect an entry and one moved module")
  IO.FS.withTempDir fun root => do
    let outputDir := root / "out"
    let workDir := root / "work"
    let saved ← IO.mkRef (none : Option (StagedGraphReadback state))
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit)
        outputParts outputDir workDir fun printed => do
      IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
      unless printed.files.size == expectedFiles.length &&
          expectedFiles.all (fun name => (printed.files.get? name).isSome) do
        throw (IO.userError "the checker did not parse the expected staged modules")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      let staged : StagedGraphReadback state := ⟨actual, decoded, installed⟩
      saved.set (some staged)
      check staged
    let some staged ← saved.get | throw (IO.userError "the staged output callback did not run")
    let outputExists ← outputDir.pathExists
    let entryExists ← (outputDir / entryName).pathExists
    let secondaryExists ← (outputDir / secondaryName).pathExists
    return ⟨staged, result, outputExists, entryExists, secondaryExists⟩

private def printGraph (input : GraphInput) (state : GraphState)
    (check : StagedGraphReadback state → IO (Except String Unit)) : IO (GraphPublication state) :=
  printGraphFor input state ["entry.mjs", "right.mjs"] (some ("tag", "renamedTag")) check

private abbrev reentrantReadbackWorld (raises : Bool) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun msg s =>
    match msg with
    | .host "queueMicrotask" (.prim .undef) [callback] false =>
      (.enqueueMicrotask callback, s)
    | .value (.prim .undef) => (.done (.prim .undef), s)
    | .host "ask" (.prim .undef) [.prim (.num 1)] false =>
      if raises then (.throw (.prim (.num 9)), s) else (.done (.prim (.num 7)), s)
    | _ => (.unknown "unexpected reentrant request", s)

/-- Run the same reentrant callback after `printGraphFor` has serialized,
decoded and reinstalled its entry and worker modules. The readback must retain
the live exported cell in both the callback and its queued microtask. -/
private def reentrantReadbackTest : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("export let live = 0; " ++
      "function callback() { live = 1; queueMicrotask(() => { live = 12; }); return ask(1); } " ++
      "function invoke(fn) { return fn(); } " ++
      "export const result = invoke(callback);"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move : MoveOperation := ⟨file.name, "worker.mjs", [0, 1, 2], .exact []⟩
  let moved ← match graph.apply (.move move) [] with
    | .error why => throw (IO.userError why.reason)
    | .ok moved => pure moved
  let .ordered _ := moved.layout.proof
    | throw (IO.userError "the reentrant graph move lost its ordered links")
  let output ← IO.ofExcept (LinkedInput.installTemplates moved.checked.program moved.templates)
  unless (SyntaxMatch.programEq output moved.layout.installed).isSome do
    throw (IO.userError "the reentrant graph did not install its worker module")
  let publication ← printGraphFor input moved ["entry.mjs", "worker.mjs"] none fun staged => do
    let readback ← IO.ofExcept (reinstall staged.actual moved.templates)
    for raises in [false, true] do
      let world := reentrantReadbackWorld raises
      let some cells := exports world readback
        | throw (IO.userError "the decoded readback lost its exported cells")
      let some liveCell := cells.lookup "live"
        | throw (IO.userError "the decoded readback lost the live export")
      let some resultCell := cells.lookup "result"
        | throw (IO.userError "the decoded readback lost the result export")
      let paused ← match raises, beforeJobs world moved.startupDisplay 112 readback with
        | false, .ok () state => pure state
        | true, .throw (.num 9) state => pure state
        | false, .throw _ _ => throw (IO.userError "the decoded callback unexpectedly threw")
        | true, .throw _ _ => throw (IO.userError "the decoded callback changed its thrown reply")
        | _, .ok _ _ => throw (IO.userError "the decoded callback returned for the throwing reply")
        | _, .unknown why _ => throw (IO.userError s!"the decoded callback was unsupported: {why}")
        | _, .fuel => throw (IO.userError "the decoded callback exhausted fuel")
        | _, .violated promise => throw (IO.userError s!"the decoded callback violated {promise}")
      unless paused.cellAt liveCell == some ⟨some (.num 1), true⟩ do
        throw (IO.userError "readback lost the callback's write before the queued job")
      let [.microtask (.obj jobAddr)] := paused.jobs.toList
        | throw (IO.userError "readback did not retain exactly one pending microtask")
      let some jobObject := paused.objAt jobAddr
        | throw (IO.userError "readback lost the queued microtask object")
      let some (.closure _ jobEnv []) := jobObject.code
        | throw (IO.userError "readback changed the queued microtask into an unsupported value")
      unless jobEnv.vars.lookup "live" == some liveCell do
        throw (IO.userError "the decoded microtask captured a different live export cell")
      if raises then
        unless paused.cellAt resultCell == some ⟨none, false⟩ do
          throw (IO.userError "the decoded throw initialized the result export")
        match Machine.runProgram world moved.startupDisplay 144 readback with
        | .throw (.num 9) final =>
          unless final.jobs == paused.jobs && final.cellAt liveCell == some ⟨some (.num 1), true⟩ &&
              final.cellAt resultCell == some ⟨none, false⟩ do
            throw (IO.userError "the decoded throw drained work or changed its live cells")
        | .throw _ _ => throw (IO.userError "the decoded readback changed the thrown reply")
        | .ok _ _ => throw (IO.userError "the decoded readback lost the thrown reply")
        | .unknown why _ => throw (IO.userError s!"the decoded completion was unsupported: {why}")
        | .fuel => throw (IO.userError "the decoded completion exhausted fuel")
        | .violated promise => throw (IO.userError s!"the decoded completion violated {promise}")
      else
        unless paused.cellAt resultCell == some ⟨some (.num 7), false⟩ do
          throw (IO.userError "the decoded normal callback lost its result")
        match Machine.runProgram world moved.startupDisplay 144 readback with
        | .ok () final =>
          unless final.jobs.isEmpty && final.cellAt liveCell == some ⟨some (.num 12), true⟩ &&
              final.cellAt resultCell == some ⟨some (.num 7), false⟩ do
            throw (IO.userError "the decoded completion lost its queued write or callback result")
        | .throw _ _ => throw (IO.userError "the decoded normal callback unexpectedly threw")
        | .unknown why _ => throw (IO.userError s!"the decoded completion was unsupported: {why}")
        | .fuel => throw (IO.userError "the decoded completion exhausted fuel")
        | .violated promise => throw (IO.userError s!"the decoded completion violated {promise}")
    pure (.ok ())
  match publication.result with
  | .ok () =>
    unless publication.outputExists && publication.entryExists && publication.secondaryExists do
      throw (IO.userError "readback did not publish both the entry and worker modules")
  | .error why => throw (IO.userError s!"reentrant serialized readback failed: {why}")

private def checkEnding (shouldThrow : Bool) (rejectHandler := false)
    (retained : Option Bool := none) : IO Unit := do
  let promises := [HostPromise.ecmascript]
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let .ok ⟨admitted⟩ := HostPromise.admitObservations
      (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) promises
    | throw (IO.userError "could not establish the ECMAScript host promise")
  let waitingSource := match retained with
    | none => "export const waiting = Promise.resolve().then(() => { progress = progress * 10 + 4; }); "
    | some callbackThrows =>
      "export function callback(digit) { progress = progress * 10 + digit; " ++
      (if callbackThrows then "throw" else "return") ++ " progress; } " ++
      "export const deliver = callback.bind(undefined, 4); " ++
      "export const waiting = Promise.resolve().then(() => deliver() + 1); " ++
      "export const delivery = waiting.then(value => { progress = progress * 10 + 7; return value; }, " ++
      "reason => { progress = progress * 10 + 8; return reason; }); " ++
      "export const other = Promise.resolve(" ++ (if callbackThrows then "34" else "35") ++ "); "
  let reaction := if rejectHandler then
      "export let written = 0; export let added; " ++
        "export function append(digit) { progress = progress * 10 + digit; return progress; } " ++
        "export const derived = Promise.resolve(right).then(n => { " ++
        "progress = progress + n; written = left + progress; " ++
        "added = Promise.resolve(5).then(append); throw written; }); " ++
        waitingSource ++
        "export const observed = derived.then(undefined, reason => { " ++
        "progress = progress * 10 + 6; return reason; }); " ++
        (if retained.isSome then
          "export const trailing = observed.then(() => { const before = progress; " ++
          "progress = progress * 10 + 9; return before; }); " else "")
    else "Promise.resolve().then(() => { progress = progress + 1; }); "
  let sourceText :=
    "const left = 40; const right = 2; let progress = 0; progress = progress + 1; " ++
      "function tag(strings) { return 7; } " ++
      reaction ++ "export { progress }; " ++
      "export const functionName = tag.name; export const answer = left + right; " ++
      "export const decoy = left + right; export const tagged = tag`x`;" ++
      (if shouldThrow then " throw answer;" else "")
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init promises "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    match sourceModuleFound : graph.before.modules.find? (·.name == graph.entry) with
    | none => throw (IO.userError "missing source entry module")
    | some sourceModule =>
      let sourceMember := List.mem_of_find?_eq_some sourceModuleFound
      let some (rightUnit, _) := sourceModule.body.find? (fun (_, stmt) =>
        stmt.bindings.any (fun (name, _) => name == "right"))
        | throw (IO.userError "could not locate the independent right initializer")
      unless rightUnit == 1 do
        throw (IO.userError "the strict CLI control expects the right initializer at unit 1")
      let move : MoveOperation := ⟨graph.entry, "right.mjs", [rightUnit], .exact []⟩
      let stale := { move with target := "stale.mjs" }
      let rename : RenameOperation := ⟨graph.entry, "tag", "renamedTag"⟩
      let batch := Operation.batch [{ move with importOrder := .declared [] },
        { stale with importOrder := .declared [] }] [(graph.entry, [move.target, stale.target])]
      let ops := [batch, .move move, .move stale, .rename rename]
      let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
      match run : applyKeepGoing step (graph, #[]) ops with
      | ((next, levels), refused) =>
        let [firstRefusal, lastRefusal] := refused
          | throw (IO.userError "expected the failed batch and trailing stale move")
        unless firstRefusal.operation == 1 && lastRefusal.operation == 3 do
          throw (IO.userError s!"unexpected refusal indices {firstRefusal.operation}, {lastRefusal.operation}")
        unless acceptedNumbers ops.length refused == [2, 4] do
          throw (IO.userError s!"unexpected accepted operation numbers {acceptedNumbers ops.length refused}")
        unless levels.toList == [some (.allOutcomes, [move]), none] do
          throw (IO.userError s!"unexpected accepted-operation levels {reprStr levels.toList}; requested {reprStr move}")
        unless next.startupDisplay.any (fun (_, shown) => shown == "renamedTag") do
          throw (IO.userError s!"the accepted rename did not produce a startup display: {reprStr next.startupDisplay}")
        if next.layout.proof matches .ordered _ then
          throw (IO.userError "the exchange unexpectedly retained ordered links")
        let .isTrue exactRun := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
          | throw (IO.userError "the exchanged move lost its all-outcomes proof")
        let sourceStart := initialState world graph.installed.regions next.startupDisplay
        match sourceLink : link graph.installed sourceStart with
        | .unknown why _ => throw (IO.userError s!"the source did not link: {why}")
        | .throw _ _ => throw (IO.userError "the source threw while linking")
        | .fuel => throw (IO.userError "the source ran out of fuel while linking")
        | .violated promise => throw (IO.userError s!"the source violated {promise} while linking")
        | .ok linked ready =>
          let source : CheckedLink graph.installed world next.startupDisplay :=
            ⟨linked, ready, sourceLink⟩
          match resolved : EntryExports.resolve sourceModule.name source.linked with
          | .error why => throw (IO.userError why)
          | .ok sourceCells =>
            match answerFound : sourceCells.lookup "answer" with
            | none => throw (IO.userError "missing source answer export")
            | some answerAddr =>
              match progressFound : sourceCells.lookup "progress" with
              | none => throw (IO.userError "missing source progress export")
              | some progressAddr =>
                match nameFound : sourceCells.lookup "functionName" with
                | none => throw (IO.userError "missing source function-name export")
                | some nameAddr =>
                  let some decoyAddr := sourceCells.lookup "decoy"
                    | throw (IO.userError "missing same-valued decoy export")
                  unless answerAddr != decoyAddr do
                    throw (IO.userError "equal-valued exports unexpectedly share one source cell")
                  let answerMember : ("answer", answerAddr) ∈ sourceCells := CoreJS.lookup_mem answerFound
                  let progressMember : ("progress", progressAddr) ∈ sourceCells := CoreJS.lookup_mem progressFound
                  let nameMember : ("functionName", nameAddr) ∈ sourceCells := CoreJS.lookup_mem nameFound
                  let fuel := 128
                  let wrongCellCandidate : Program := { next.checked.program with modules := next.checked.program.modules.map fun m =>
                    { m with exports := m.exports.map fun (publicName, localName) =>
                      (publicName, if publicName == "answer" then "decoy" else localName) } }
                  let target := (← IO.ofExcept next.layout.link).forWorld world next.startupDisplay
                  let promiseBaseline := (GraphState.applyKeepGoing_context run).2.trans
                    (GraphState.init_promises initialized)
                  let admittedNext : HostPromise.Worlds next.promises world := by
                    rw [promiseBaseline]
                    exact admitted
                  let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs admittedNext source target (fuel - 8))
                  let publication ← match sourceTraceEq : machineTrace fuel 0 (unitsOf source.linked) source.ready with
                    | .normal count final =>
                      if shouldThrow then throw (IO.userError "expected the source to throw after its effectful prefix")
                      have trace : (machineTrace fuel 0 (unitsOf source.linked) source.ready).thenRun (pure ()) =
                          .ok () final := by rw [sourceTraceEq]; rfl
                      let .ok () candidateFinal :=
                          beforeJobs world next.startupDisplay fuel next.layout.installed
                        | throw (IO.userError "the installed candidate did not complete")
                      let .ok (.num 42) _ := readCell answerAddr candidateFinal
                        | throw (IO.userError "the candidate lost the live answer cell")
                      let .ok (.num 42) _ := readCell decoyAddr candidateFinal
                        | throw (IO.userError "the candidate changed the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr candidateFinal
                        | throw (IO.userError "the effectful prefix was not preserved")
                      let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                        | throw (IO.userError "the candidate did not use the final startup display")
                      unless final.jobs.size == (if rejectHandler then 2 else 1) && candidateFinal.jobs == final.jobs do
                        throw (IO.userError "the synchronous readback did not preserve its pending realm jobs")
                      -- The bounded trace still has pending jobs. Publication needs full startup.
                      let (_, ⟨startup⟩) ← IO.ofExcept (next.checkSavedStartup admittedNext exactRun)
                      let stagedPublication ← printGraph input next fun staged => do
                        let ⟨installedProof, _answerReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .ok ()) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                        let ⟨_, progressReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .ok ()) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                        let ⟨_, _nameReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .ok ()) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                        let validCapabilityFor : State world → Addr → PromiseCapability → Bool :=
                          fun state promise cap => validCapability state.world.handed
                            state.world.state.toState.promises.resolvers promise cap
                        let sourceNormal := (machineTrace_beforeJobs source fuel).symm.trans trace
                        if rejectHandler then
                          let publicCell (key : String) : IO Addr := do
                            match found : sourceCells.lookup key with
                            | none => throw (IO.userError s!"missing reaction export {key}")
                            | some addr =>
                              let ⟨_, _readback⟩ := GraphState.applyKeepGoing_startupReadback
                                initialized run staged.decoded source target (fuel := fuel) same (ending := .ok ()) (final := final) trace
                                (original := sourceModule) sourceMember (cells := sourceCells) resolved
                                (CoreJS.lookup_mem found)
                              return addr
                          let written ← publicCell "written"
                          let derived ← publicCell "derived"
                          let added ← publicCell "added"
                          let append ← publicCell "append"
                          let waitingCell ← publicCell "waiting"
                          let observed ← publicCell "observed"
                          let extra ← match retained with
                            | none => pure none
                            | some callbackThrows => do
                              let callback ← publicCell "callback"
                              let deliver ← publicCell "deliver"
                              let delivery ← publicCell "delivery"
                              let other ← publicCell "other"
                              let trailing ← publicCell "trailing"
                              pure (some (DeliveryCells.mk callbackThrows callback deliver delivery other trailing))
                          checkStagedRejection
                            (source := graph.installed) (installed := next.layout.installed)
                            (actual := staged.actual) (templates := next.templates)
                            (display := next.startupDisplay) (fuel := fuel)
                            (module := sourceModule.name) (final := final)
                            validCapabilityFor ⟨progressAddr, written, derived, added, append⟩ waitingCell observed
                            (fun state => state.world.state.toState.boundFunctions) extra
                            sourceNormal installedProof progressReadback
                        else
                          checkStagedThenStep
                            (source := graph.installed) (installed := next.layout.installed)
                            (actual := staged.actual) (templates := next.templates)
                            (display := next.startupDisplay) (fuel := fuel)
                            (module := sourceModule.name) (progressAddr := progressAddr)
                            (decoyAddr := decoyAddr) (final := final)
                            validCapabilityFor sourceNormal installedProof progressReadback
                        let _strictReadback := next.readback (placementOnly := false)
                          staged.decoded installedProof (fun _ => startup)
                        pure (.ok ())
                      match stagedPublication.result with
                      | .ok () =>
                        unless stagedPublication.outputExists && stagedPublication.entryExists &&
                            stagedPublication.secondaryExists do
                          throw (IO.userError "strict normal readback did not emit the entry and right modules")
                      | .error why => throw (IO.userError s!"strict normal readback was rejected: {why}")
                      let .ok (.num 42) _ := readCell answerAddr final
                        | throw (IO.userError "the source trace did not initialize its live answer")
                      let .ok (.num 42) _ := readCell decoyAddr final
                        | throw (IO.userError "the source trace lost the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr final
                        | throw (IO.userError "the source trace lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr final
                        | throw (IO.userError "the source trace did not use the final startup display")
                      pure stagedPublication
                    | .stopped _ final _ (.threw value) =>
                      unless shouldThrow do throw (IO.userError "the control source unexpectedly threw")
                      have trace : (machineTrace fuel 0 (unitsOf source.linked) source.ready).thenRun (pure ()) =
                          .throw value final := by rw [sourceTraceEq]; rfl
                      let .num 42 := value | throw (IO.userError "the source threw the wrong exported value")
                      let .throw (.num 42) candidateFinal :=
                          beforeJobs world next.startupDisplay fuel next.layout.installed
                        | throw (IO.userError "the installed candidate did not preserve the throw")
                      let .ok (.num 42) _ := readCell answerAddr candidateFinal
                        | throw (IO.userError "the throwing candidate lost the live answer")
                      let .ok (.num 42) _ := readCell decoyAddr candidateFinal
                        | throw (IO.userError "the throwing candidate changed the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr candidateFinal
                        | throw (IO.userError "the throwing candidate lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                        | throw (IO.userError "the throwing candidate did not use the final startup display")
                      unless final.jobs.size == 1 && candidateFinal.jobs == final.jobs do
                        throw (IO.userError "the throwing readback did not preserve its one pending realm job")
                      let .ok (.num 42) _ := readCell answerAddr final
                        | throw (IO.userError "the source throw state lost its live answer")
                      let .ok (.num 42) _ := readCell decoyAddr final
                        | throw (IO.userError "the source throw lost the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr final
                        | throw (IO.userError "the source throw state lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr final
                        | throw (IO.userError "the source throw did not use the final startup display")
                      let stagedPublication ← printGraph input next fun staged => do
                        let _answerReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .error value) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                        let _progressReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .error value) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                        let _nameReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run staged.decoded source target (fuel := fuel) same (ending := .error value) (final := final) trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                        pure (.error "synchronous startup trace threw")
                      match stagedPublication.result with
                      | .error why =>
                        unless why == "synchronous startup trace threw" do
                          throw (IO.userError s!"unexpected strict refusal: {why}")
                      | .ok _ => throw (IO.userError "strict publication accepted a throwing startup trace")
                      unless !stagedPublication.outputExists do
                        throw (IO.userError "a throwing startup trace left a published output directory")
                      pure stagedPublication
                    | .stopped _ _ _ .fuel =>
                      throw (IO.userError "the ample-fuel startup unexpectedly exhausted fuel")
                    | .stopped count _ _ (.unknown why) =>
                      throw (IO.userError s!"startup hit unsupported model behavior after {count} units: {why}")
                    | .stopped count _ _ (.violated promise) =>
                      throw (IO.userError s!"startup violated {promise} after {count} units")
                  let staged := publication.staged
                  if (ConstructedOutput.checkDecodedOutput staged.actual wrongCellCandidate).isOk then
                    throw (IO.userError "the staged readback accepted an equal-valued but different export cell")
                  if (next.checkInstallation (.ok wrongCellCandidate)).isOk then
                    throw (IO.userError "template installation accepted an equal-valued but different export cell")
                  unless (next.layout.installed.find templateProviderName).isSome &&
                      (next.checked.program.find templateProviderName).isNone do
                    throw (IO.userError "readback did not add the registered template provider")
                  let stripped := { next with templates := [] }
                  if (stripped.checkInstallation staged.actual).isOk then
                    throw (IO.userError "readback accepted the staged source after its template registry was removed")

public def main : IO Unit := do
  reentrantReadbackTest
  checkEnding false
  checkEnding true
  checkEnding false true
  checkEnding false true (some false)
  checkEnding false true (some true)
  let graph ← do
    let parsed ← IO.ofExcept (NativeJs.resolveSource "let progress = 0; progress = progress + 1;")
    let file ← IO.ofExcept (GraphModule.fromAST "fuel.mjs" parsed.program)
    let input ← IO.ofExcept (({} : GraphInput).push file)
    IO.ofExcept (GraphState.init [] "fuel.mjs" input)
  let .ok linked := graph.originalLink | throw (IO.userError "fuel control did not link")
  match machineTrace 0 0 (unitsOf linked.link.linked) linked.link.ready with
  | .stopped 0 _ _ .fuel => pure ()
  | .stopped _ _ _ (.threw _) => throw (IO.userError "fuel exhaustion was reported as a throw")
  | _ => throw (IO.userError "expected fuel exhaustion to remain a distinct stop")
