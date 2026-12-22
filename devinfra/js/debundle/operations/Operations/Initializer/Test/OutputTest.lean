module

import Operations.Initializer.Output
import Operations.Initializer.Gate
import Operations.Initializer.Probe
import Operations.Initializer.Startup
import Operations.Initializer.WrapperCut
import Operations.Reference
import EsmSplit.CoreJS.AbruptRegion
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.StateMatch
import NativeJs.Input


open EsmSplit.Approaches.Operations
open InitializerOutput (ReadbackContext)

private def original : String :=
  "var factory = () => 42; export { factory }; var result = factory(); export { result };"

private def caller : String :=
  "import { factory, initialize } from './factory.mjs'; var result = initialize(); export { factory, result };"

private def provider : String :=
  "var factory = () => 42; export { factory }; export const initialize = () => factory();"

private def stock (source := original) : Except String GraphState := do
  let parsed ← NativeJs.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let state ← GraphState.init [] "entry.mjs" input
  (state.apply (.move ⟨"entry.mjs", "factory.mjs", [0], .declared []⟩) []).mapError (·.reason)

private def check (prior : ReadbackContext) (call make : String) (site : FileUnitOrdinal := 2)
    (helper := "initialize") : Except String (InitializerOutput.CheckedOutput prior) := do
  let call ← NativeJs.resolveSource call
  let make ← NativeJs.resolveSource make
  InitializerOutput.checkProbe prior "entry.mjs" "factory.mjs" site helper call make

private def refuse (prior : ReadbackContext) (call make message : String) (site : FileUnitOrdinal := 2)
    (helper := "initialize") : IO Unit := do
  let .error actual := check prior call make site helper | throw (IO.userError s!"accepted invalid initializer: {message}")
  unless actual.contains message do throw (IO.userError s!"expected '{message}', got '{actual}'")

private def oneExtraction : IO Unit := do
  let state ← IO.ofExcept stock
  let prior := ReadbackContext.ofGraph state
  let result ← IO.ofExcept (check prior caller provider)
  unless result.helperId.toNat == 1 do throw (IO.userError "did not reuse the original local export ordinal")
  let some module := result.next.installed.find "entry.mjs" | throw (IO.userError "lost the entry module")
  unless module.body.map Prod.fst == [2] do throw (IO.userError "renumbered the original declaration")
  refuse prior caller (provider.replace "42" "43") "emitted syntax differs from original var declaration 0"
  refuse prior caller (provider ++ " globalThis.extra = true;") "exactly one additional executable unit"
  refuse prior (caller.replace "factory, result }" "factory, result, initialize }") provider "changed caller exports"
  refuse prior caller (provider ++ " export { factory as extra };") "unchanged existing exports"
  refuse prior caller ("import './foreign.mjs'; " ++ provider) "changed provider imports"
  refuse prior (caller.replace "factory, initialize" "otherFactory as factory, initialize") provider
    "unchanged existing requests"
  let renamed ← IO.ofExcept ((state.apply (.rename ⟨"factory.mjs", "factory", "make"⟩) []).mapError (·.reason))
  let namedCaller := (caller.replace "factory, initialize" "make, initialize").replace "factory, result" "make as factory, result"
  let namedProvider := provider.replace "factory" "make"
  let _ ← IO.ofExcept (check (ReadbackContext.ofGraph renamed) namedCaller namedProvider)

  let templateSite := " var tagged = factory`raw`;"
  let templated ← IO.ofExcept (stock (original ++ templateSite))
  let templateResult ← IO.ofExcept (check (ReadbackContext.ofGraph templated) (caller ++ templateSite) provider)
  unless (templateResult.next.installed.find CoreJS.templateProviderName).isSome do
    throw (IO.userError "lost the stock template registry")
  unless (templateResult.next.physical.find CoreJS.templateProviderName).isNone do
    throw (IO.userError "included the synthetic registry in the emitted modules")

  let opaqueTail := " while (false) { 1; }"
  let opaqueState ← IO.ofExcept (stock (original ++ opaqueTail))
  let withOpaque := ReadbackContext.ofGraph opaqueState
  let _ ← IO.ofExcept (check withOpaque (caller ++ opaqueTail) provider)
  refuse withOpaque (caller ++ " while (false) { 2; }") provider "emitted syntax differs from original opaque unit"
  refuse prior (caller.replace "initialize();" "(initialize = factory, initialize());") provider
    "assignment to imported binding initialize"

private def twoExtractions (shouldThrow : Bool) : IO Unit := do
  let body := if shouldThrow then "{ throw 'first'; }" else "42"
  let input := original.replace "42" body ++ " var second = factory(); export { second };"
  let state ← IO.ofExcept (stock input)
  let prior := ReadbackContext.ofGraph state
  let firstCaller := caller.replace "export { factory, result };"
    "var second = factory(); export { factory, result, second };"
  let firstProvider := provider.replace "42" body
  let first ← IO.ofExcept (check prior firstCaller firstProvider)
  let secondCaller := (firstCaller.replace "factory, initialize" "factory, initialize, initializeSecond")
    |>.replace "var second = factory();" "var second = initializeSecond();"
  let secondProvider := firstProvider ++ " export const initializeSecond = () => factory();"
  let second ← IO.ofExcept (check first.next secondCaller secondProvider 4 "initializeSecond")
  unless first.helperId.toNat == 1 && second.helperId.toNat == 3 do
    throw (IO.userError "the two helpers must occupy distinct reserved ordinals")
  let some entry := second.next.physical.find "entry.mjs" | throw (IO.userError "lost the entry module")
  let some factory := second.next.physical.find "factory.mjs" | throw (IO.userError "lost the factory module")
  unless entry.body.map Prod.fst == [2, 4] && factory.body.map Prod.fst == [0, 1, 3] do
    throw (IO.userError "the second extraction changed earlier unit identities")
  if shouldThrow then
    let .throw a before := CoreJS.Machine.runProgram CoreJS.World.probe [] 256 prior.installed |
      throw (IO.userError "the original initializer did not throw")
    let .throw b after := CoreJS.Machine.runProgram CoreJS.World.probe [] 256 second.next.installed |
      throw (IO.userError "the first extracted initializer did not throw")
    let projected := (after.put (second.helperId.toNat + 1) #[] #[]).put (first.helperId.toNat + 1) #[] #[]
    unless a == .str "first" && a == b && after.region == 3 && (CoreJS.StateMatch.probe before projected).isSome do
      throw (IO.userError "the second extraction changed the first throw or its state")
  else
    refuse first.next secondCaller (secondProvider.replace "initialize = () => factory()" "initialize = () => 0")
      "emitted syntax differs from original closure unit 1" 4 "initializeSecond"
    refuse first.next (secondCaller.replace "var result = initialize();" "var result = factory();") secondProvider
      "emitted syntax differs from original var declaration 2" 4 "initializeSecond"
    refuse first.next (secondCaller.replace ", initialize, " ", other as initialize, ") secondProvider
      "unchanged existing requests" 4 "initializeSecond"

open CoreJS LinkedBehavior.JobObservation in
private def pendingCapture (s : State World.probe) : IO { a : Addr //
    ∃ binding : Binding, (snapshot s (.str "early")).retained (.cell a) = some (.inr binding) ∧
      binding.value = some (.num 42) } := do
  unless s.world.handed.isEmpty do throw (IO.userError "unexpected host root")
  let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := s.jobs.toList |
    throw (IO.userError "expected the fulfillment job from await")
  let some (.awaitContinuation frames _ false) := (s.objAt handler).bind Obj.code |
    throw (IO.userError "missing saved activation")
  let some live := frames.findSome? (fun
      | .stmtsRest env _ => env.vars.lookup "live"
      | _ => none) | throw (IO.userError "missing factory-local binding")
  if saved : savedByAwait s (.cell live) then
    have retained : Retained s (.cell live) := .ofSaved saved
    match found : s.cellAt live with
    | some binding =>
      if value : binding.value = some (.num 42) then
        return ⟨live, binding, by rw [retained.read]; simp [LinkedBehavior.content, found], value⟩
    | none => pure ()
    throw (IO.userError "wrong value in the retained binding")
  throw (IO.userError "the pending job lost its capture")

open CoreJS LinkedBehavior.JobObservation in
private def checkRetainedErasure (s : State World.probe) (q : Nat) :
    Except String (PLift (retainedView (s.put q #[] #[]) = retainedView s)) := do
  let allowed := fun (n : HeapNode) => n.addr.region != q
  if roots : s.jobs.all (fun j => j.nodes.all allowed) then
    if closed : accessOk s [] allowed then
      have outside (n : HeapNode) (hn : allowed n) : n.addr.region ≠ q := by simpa [allowed] using hn
      return ⟨retainedView_eraseRow (A := fun n => allowed n)
        (by simpa only [Array.all_eq_true_iff_forall_mem, List.all_eq_true] using roots)
        (accessOk_sound closed).closed outside⟩
    throw "saved work can reach the erased row"
  throw "a queued job roots the erased row"

open CoreJS LinkedBehavior.JobObservation in
private def extractedCapture (before after : State World.probe) (q : Nat) : IO { a : Addr //
    ∃ b : Binding, retainedView after (.cell a) = some (.inr b) ∧ b.value = some (.num 42) } := do
  let live ← pendingCapture before
  let ⟨retained⟩ ← IO.ofExcept (checkRetainedErasure after q)
  let some ⟨stateEq⟩ := StateMatch.probe before (after.put q #[] #[]) |
    throw (IO.userError "private row erasure did not recover the stopped state")
  have same : retainedView before = retainedView after := (congrArg retainedView stateEq).trans retained
  return ⟨live.val, same ▸ live.property⟩

open CoreJS LinkedBehavior.JobObservation in
private def queuedInitializer (isConst early : Bool) : IO Unit := do
  let body := "{ const live = 42; return (async () => { await 0; return live; })(); }"
  let tail := if early then " throw 'early';" else ""
  let declaration := if isConst then "const result" else "var result"
  let input := (original.replace "var result" declaration).replace "42" body ++ tail
  let prior := ReadbackContext.ofGraph (← IO.ofExcept (stock input))
  let call ← IO.ofExcept (NativeJs.resolveSource ((caller.replace "var result" declaration) ++ tail))
  let make ← IO.ofExcept (NativeJs.resolveSource (provider.replace "42" body))
  let output ← IO.ofExcept (InitializerOutput.readback prior "entry.mjs" "factory.mjs" 2 "initialize" call make)
  let exports ← IO.ofExcept (EntryExports.resolve prior.installed.entry output.linked.before.linked)
  let some result := exports.lookup "result" | throw (IO.userError "missing result export")
  let run := Machine.runProgram World.probe [] referenceFuel
  let extracted ← if isConst then do
    let rebuilt ← IO.ofExcept (InitializerWrapperCut.check output (referenceFuel - 2))
    pure rebuilt.val
  else do
    let checked ← IO.ofExcept (InitializerOutput.checkProbe prior "entry.mjs" "factory.mjs" 2 "initialize" call make)
    pure (run checked.next.installed)
  if early then
    let .throw (.str "early") before := run prior.installed | throw (IO.userError "missing original throw")
    let .throw (.str "early") after := extracted | throw (IO.userError "missing extracted throw")
    let live ← extractedCapture before after (output.helperId.toNat + 1)
    if (checkRetainedErasure after live.val.region).isOk then
      throw (IO.userError "accepted erasure of the captured binding's row")
  else
    for outcome in [run prior.installed, extracted] do
      let .ok () done := outcome | throw (IO.userError "initializer did not finish")
      let some (.obj promise) := (done.cellAt result).bind Binding.value | throw (IO.userError "missing result promise")
      unless done.jobs.isEmpty && (done.objAt promise).bind Obj.promise == some (.fulfilled (.num 42)) do
        throw (IO.userError "job did not finish with its captured value")

open CoreJS in
private def machineCertificate : IO Unit := do
  let call ← IO.ofExcept (NativeJs.resolveSource (caller.replace "var result" "const result"))
  for rhs in ["42", "factory", "{ throw 'factory'; }"] do
    let input := (original.replace "var result" "const result").replace "42" rhs
    let prior := ReadbackContext.ofGraph (← IO.ofExcept (stock input))
    let make ← IO.ofExcept (NativeJs.resolveSource (provider.replace "42" rhs))
    let checked := @InitializerStartup.checkEmitted prior "entry.mjs" "factory.mjs" 2 "initialize" call make
      World.probe (inferInstanceAs (DecidableEq Unit)) []
    if rhs.startsWith "{" then
      unless checked matches .error "expected a plain local arrow returning a number or binding" do
        throw (IO.userError "throwing factory was not rejected at dispatch")
    else
      let ⟨out, result⟩ ← IO.ofExcept checked
      let exports ← IO.ofExcept (EntryExports.resolve prior.installed.entry out.linked.before.linked)
      let some cell := exports.lookup "result" | throw (IO.userError "missing result")
      let expected ← if rhs == "42" then pure (.num 42 : Val) else do
        let some c := exports.lookup "factory" | throw (IO.userError "missing factory")
        let some (.obj a) := (result.final.cellAt c).bind Binding.value | throw (IO.userError "missing factory object")
        pure (.obj a)
      unless (result.final.cellAt cell).bind Binding.value == some expected &&
          (result.candidate.cellAt cell).bind Binding.value == some expected do
        throw (IO.userError "nested local call did not initialize the original export")

open CoreJS in
private def suffixCertificate : IO Unit := do
  -- The declaration following the async call must read 'later' before the
  -- checkpoint runs the saved assignment. Skipping the suffix or draining
  -- after every unit cannot produce both export values.
  let tail := " var later = 0; (async () => { await 0; later = result; })(); var now = later; export { later, now };"
  let make ← IO.ofExcept (NativeJs.resolveSource provider)
  for abrupt in [false, true] do
    let suffix := tail ++ (if abrupt then " throw 'after';" else "")
    let prior := ReadbackContext.ofGraph (← IO.ofExcept (stock ((original.replace "var result" "const result") ++ suffix)))
    let call ← IO.ofExcept (NativeJs.resolveSource ((caller.replace "var result" "const result") ++ suffix))
    let out ← IO.ofExcept (InitializerOutput.readback prior "entry.mjs" "factory.mjs" 2 "initialize" call make)
    if (@InitializerStartup.check prior out World.probe (inferInstanceAs (DecidableEq Unit)) []).isOk then
      throw (IO.userError "terminal-only check accepted a following unit")
    let checked := @InitializerOutput.check prior "entry.mjs" "factory.mjs" 2 "initialize"
      call make World.probe (inferInstanceAs (DecidableEq Unit)) []
    if abrupt then
      unless checked matches .error "initializer stopped in the suffix" do
        throw (IO.userError "suffix throw was not refused at the continuation")
    else
      let ⟨read, done⟩ ← IO.ofExcept checked
      let run := ReferenceRun.of read.linked.before [] World.probe []
      unless (run.coverage [read.siteId]) matches .covered do throw (IO.userError "reference missed the initializer")
      unless (run.strictSource .allOutcomes).isOk && !(run.strictSource .upToStop).isOk do
        throw (IO.userError "strict source requires admitted completion and exact strength")
      let a : Addr := ⟨read.helperId.toNat + 1, 0⟩
      if live : done.candidate.cellAt a ≠ none then
        have _refuses : ¬ StartupAt [] prior.installed read.next.installed [] World.probe referenceFuel :=
          done.noStrictOfCell (a := a) rfl live []
        unless (done.final.cellAt a).isNone do throw (IO.userError "source already has the helper cell")
      else throw (IO.userError "candidate did not retain the helper cell")
      let exports ← IO.ofExcept (EntryExports.resolve prior.installed.entry read.linked.before.linked)
      let some now := exports.lookup "now" | throw (IO.userError "missing synchronous export")
      let some later := exports.lookup "later" | throw (IO.userError "missing deferred export")
      for final in [done.final, done.candidate] do
        unless final.jobs.isEmpty && (final.cellAt now).bind Binding.value == some (.num 0) &&
            (final.cellAt later).bind Binding.value == some (.num 42) do
          throw (IO.userError "did not run the suffix before draining its queued write")

open CoreJS LinkedBehavior.JobObservation in
private def observedStops : IO Unit := do
  let saved := " (async () => { const live = result; await 0; return live; })();"
  let make ← IO.ofExcept (NativeJs.resolveSource provider)
  for inJob in [false, true] do
    let tail := if inJob then " (async () => { await 0; hook(); })();" ++ saved else saved ++ " throw 'early';"
    let prior := ReadbackContext.ofGraph (← IO.ofExcept (stock ((original.replace "var result" "const result") ++ tail)))
    let call ← IO.ofExcept (NativeJs.resolveSource ((caller.replace "var result" "const result") ++ tail))
    let ⟨out, outcome⟩ ← IO.ofExcept (@InitializerOutput.diagnose prior "entry.mjs" "factory.mjs" 2 "initialize"
      call make World.probe (inferInstanceAs (DecidableEq Unit)) [])
    let .stopped stop := outcome | throw (IO.userError "published a stopped initializer")
    let (phase, cause) : InitializerStartup.Phase × InitializerStartup.Cause := if inJob then
      (.drain, .unanswered (.binding "hook")) else (.suffix, .raised (.str "early"))
    unless decide (stop.phase = phase ∧ stop.cause = cause) do throw (IO.userError "wrong phase or raw cause")
    let published := @InitializerOutput.check prior "entry.mjs" "factory.mjs" 2 "initialize"
      call make World.probe (inferInstanceAs (DecidableEq Unit)) []
    let expected := if inJob then "initializer stopped in the drain" else "initializer stopped in the suffix"
    unless published matches .error _ do throw (IO.userError "stop passed the publication check")
    if let .error why := published then
      unless why == expected do throw (IO.userError s!"publication failed for the wrong reason: {why}")
    let run := ReferenceRun.of out.linked.before [] World.probe []
    let covered := match run.coverage [out.siteId] with | .covered => true | _ => false
    unless covered == inJob && !(run.strictSource .allOutcomes).isOk do
      throw (IO.userError "strict source confused covered units with a normal startup")
    let live ← pendingCapture stop.candidate
    unless (InitializerStartup.snapshot? stop.candidate stop.cause.root live.val.region).isNone do
      throw (IO.userError "erased the binding retained by the remaining job")
    unless stop.original.jobs == stop.candidate.jobs &&
        (InitializerStartup.snapshot? stop.candidate stop.cause.root (out.helperId.toNat+1)).isSome do
      throw (IO.userError "lost the remaining FIFO at the stop")

public def main : IO Unit := do
  observedStops
  suffixCertificate
  machineCertificate
  oneExtraction
  twoExtractions false
  twoExtractions true
  for isConst in [false, true] do
    queuedInitializer isConst true
    queuedInitializer isConst false
