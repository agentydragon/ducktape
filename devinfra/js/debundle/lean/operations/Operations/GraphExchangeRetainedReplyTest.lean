module

import Operations.StartupTransfer
import Operations.MachineRetainedReply
import Operations.GraphRealization
import Operations.GraphTrace
import Operations.NormalExport
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.StateMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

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
  installed : reinstall actual state.templates = .ok state.layout.installed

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

/-- The concrete machine cut checks the reached states. Separately certify
the actual prefix transposition on the captured probe schedules. -/
private def registrationIndex (pair : CheckedProbePair source candidate) : IO Nat := do
  let before := OrderedMachine.active pair.before
  let after := OrderedMachine.active pair.after
  let some count := before.findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call (.var _) [.var _]))
    | throw (IO.userError "the linked schedule has no register(callback) request")
  let some ⟨_⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw (IO.userError "the checked links did not have a shared pre-prefix state")
  let .ok ⟨_⟩ := ExactProjectedSwap.checkSchedule pair.before.ready
      (captureUnits (before.take count)) (captureUnits (after.take count))
    | throw (IO.userError "the actual prefixes were not an exact supported transposition")
  return count

private def checkReplies (throwReply : Bool) (display : Display) (live : Addr)
    {c : MachineSites.Cut (exchangeWorld throwReply) 93 .lexical} {a : Addr} {o : Obj}
    (transfer : MachineDirectCall.Retained source candidate display c "register" a o) : IO Unit := do
  let k := transfer.slot
  let handed := transfer.handed
  let initial : Told := .host "register" (.prim .undef) [.handle k] false
  let entered := { handed with world := { handed.world with state := handed.world.state ++ ["register"] } }
  have ask : talk initial handed =
      .ok (.call (.handle k) (.prim .undef) [.prim (.bool true)]) entered := by rfl
  let call := attempt (machineRequest 96 (.call (.handle k) (.prim .undef) [.prim (.bool true)])) entered
  match called : call with
  | .ok result next =>
    match reported : toldOf result next with
    | .ok (.value (.prim (.str "renamedReader"))) sent =>
      match answer : talk (.value (.prim (.str "renamedReader"))) sent with
      | .ok (.done raw) middle =>
        if throwReply then throw (IO.userError "the real throwing host reply was not thrown")
        match decoded : fromW raw middle with
        | .ok (.bool true) final =>
          have reply : MachineReply k 97 initial handed (.ok (.bool true)) final :=
            .call ask called reported (.done answer decoded)
          let ⟨written, preserved, both⟩ := transfer.normal (.bool true) final reply
          let .isTrue fresh := (inferInstance : Decidable (final.cellAt c.result = some ⟨none, false⟩))
            | throw (IO.userError "the callback initialized the registration result")
          let .isTrue distinct := (inferInstance : Decidable (live ≠ c.result))
            | throw (IO.userError "the registration result aliases the live cell")
          have _result := written fresh
          have _live := preserved live distinct
          have _same := both.1.trans both.2.symm
          match MachineSites.checkpoint 108 (Machine.runUnits 108 c.rest (c.after (.bool true) final)) with
          | .ok () _ => pure ()
          | _ => throw (IO.userError "the callback suffix did not complete at the theorem's reply fuel")
        | _ => throw (IO.userError "the real host completion did not decode to true")
      | .ok (.throw raw) middle =>
        unless throwReply do throw (IO.userError "the real normal host reply was not done")
        match decoded : fromW raw middle with
        | .ok (.str "registration failed") final =>
          have reply : MachineReply k 97 initial handed (.error (.str "registration failed")) final :=
            .call ask called reported (.threw answer decoded)
          have both := transfer.thrown (.str "registration failed") final reply
          have _same := both.1.trans both.2.symm
          pure ()
        | _ => throw (IO.userError "the real host throw did not decode to registration failed")
      | _ => throw (IO.userError "the host did not finish its reply")
    | _ => throw (IO.userError "the callback did not report the final renamed function name")
  | _ => throw (IO.userError "the retained callback invocation did not complete")

private def checkRetainedSecondUse {throwReply : Bool} (final : State (exchangeWorld throwReply))
    (live snapshot branch : Addr) : IO Unit := do
  match fromW (.handle 0) final with
  | .ok (.obj callback) resolved =>
    match Machine.call 100 (.obj callback) .undef [.bool false] resolved with
    | .ok (.str "renamedReader") after =>
      unless after.cellAt live == some ⟨some (.bool false), true⟩ &&
          after.cellAt snapshot == some ⟨some (.bool true), false⟩ &&
          after.cellAt branch == some ⟨some (.bool true), false⟩ &&
          after.world.state == final.world.state do
        throw (IO.userError "the second retained-handle call changed the snapshot or host history")
    | _ => throw (IO.userError "the retained callback handle did not accept its second false call")
  | _ => throw (IO.userError "the retained callback handle did not resolve to the handed object")

private def callbackAddress (v : Val) : Except String {a : Addr // v = .obj a} :=
  match v with
  | .obj a => .ok ⟨a, rfl⟩
  | _ => .error "register did not receive the callback object"

private def callbackObject {w : World} (s : State w) (a : Addr) :
    Except String {o : Obj // s.objAt a = some o} :=
  match s.objAt a with
  | some o => .ok ⟨o, rfl⟩
  | none => .error "the callback object was not live at registration"

private def checkWorld {source candidate : Program} (pair : CheckedProbePair source candidate)
    (count : Nat) (display : Display) (throwReply : Bool) : IO Unit := do
  let ⟨cut, left, right⟩ ← IO.ofExcept (MachineDirectCall.shared pair (exchangeWorld throwReply) display 93 count)
  let .isTrue callee := (inferInstance : Decidable (cut.callee = .host "register"))
    | throw (IO.userError "the saved alias did not resolve to register")
  let ⟨address, arg⟩ ← IO.ofExcept (callbackAddress cut.argument)
  let .isTrue route := (inferInstance : Decidable (hostFallback cut.atCall "register" address = true))
    | throw (IO.userError "register did not use the retained host route")
  let ⟨_object, allocated⟩ ← IO.ofExcept (callbackObject cut.atCall address)
  let transfer := MachineDirectCall.retained left right callee arg route allocated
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
  checkReplies throwReply display candidateLive transfer
  match (Machine.runProgram (exchangeWorld throwReply) display 108 source,
      Machine.runProgram (exchangeWorld throwReply) display 108 candidate) with
  | (.ok () sourceFinal, .ok () candidateFinal) =>
    unless sourceFinal.world.state == candidateFinal.world.state &&
        sourceFinal.world.state == ["register", "callback-return"] do
      throw (IO.userError "the normal retained callback dialogue changed")
    unless sourceFinal.world.handed[0]? == some address &&
        candidateFinal.world.handed[0]? == some address do
      throw (IO.userError "the host did not retain the callback reached by each actual request")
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
    unless sourceFinal.world.handed[0]? == some address &&
        candidateFinal.world.handed[0]? == some address do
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
  let admitted : ∀ w, HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
  let some exercised := NormalExport.observe? (exchangeWorld false) display graph.installed mutant 128
    | throw (IO.userError "the missed-branch control changed the exercised outcome")
  unless exercised.left.world.state == exercised.right.world.state && exercised.left.out == exercised.right.out do
    throw (IO.userError "the false-branch mutation was not missed by the exercised true branch")
  if (NormalExport.refute? (admitted (exchangeWorld false)) exercised "branch").isSome then
    throw (IO.userError "the matching normal reply incorrectly distinguished branch")
  let alternateWorld := exchangeWorldWithReply false false
  let some alternate := NormalExport.observe? alternateWorld display graph.installed mutant 128
    | throw (IO.userError "the other reply did not complete normally")
  let check := NormalExport.refute? (admitted alternateWorld) alternate
  for name in ["result", "missing"] do
    if (check name).isSome then
      throw (IO.userError s!"the unchanged or absent export {name} distinguished the mutation")
  let some mismatch := check "branch"
    | throw (IO.userError "the other normal reply did not distinguish the public branch cell")
  unless (mismatch.left.world.state : List String) == ["register", "callback-return"] &&
      mismatch.right.world.state == mismatch.left.world.state &&
      mismatch.before == .num 11 && mismatch.after == .undef do
    throw (IO.userError "expected branch to change from 11 to undefined after the same retained reply")
  let _normal : ¬ Machine.Suspending.SameNormal (HostPromise.Worlds []) graph.installed mutant :=
    mismatch.notSameNormal
  let _exact : ¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds []) graph.installed mutant :=
    mismatch.notEquivalent .allOutcomes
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
    let sourceUnits := captureUnits (OrderedMachine.active sourceLink)
    let candidateUnits := captureUnits (OrderedMachine.active candidateLink)
    unless sourceUnits.map LinkedUnit.id != candidateUnits.map LinkedUnit.id do
      throw (IO.userError "the module move did not transpose linked initializer order")
    match ExactProjectedSwap.checkScheduleSteps sourceLink.ready sourceUnits candidateUnits with
    | .error why => throw (IO.userError s!"the full actual exchange was not checked: {why.reason}")
    | .ok (steps, _) =>
      unless steps > 0 do throw (IO.userError "the exact schedule check recorded no transposition")
    let display := moved.startupDisplay
    let pair ← IO.ofExcept (checkProbePair graph.installed moved.layout.installed)
    let count ← registrationIndex pair
    checkWorld pair count display false
    checkWorld pair count display true
    checkMissedBranch graph display
    let world := exchangeWorld false
    have context := GraphState.applyKeepGoing_context accepted
    have initialPromises := GraphState.init_promises initialized
    let admitted : HostPromise.Worlds moved.promises world := by
      rw [context.2, initialPromises]
      simp [HostPromise.Worlds]
    let .isTrue strength := (inferInstance : Decidable (moved.layout.strength = .allOutcomes))
      | throw (IO.userError "the accepted exchange lost exact all-outcomes proof")
    let ⟨startup⟩ ← IO.ofExcept (checkWorldStartup moved.installed moved.layout.installed moved.startupDisplay admitted)
    let _readback := moved.readback (placementOnly := false)
      staged.decoded staged.installed (fun _ => startup)
    pure ()

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
