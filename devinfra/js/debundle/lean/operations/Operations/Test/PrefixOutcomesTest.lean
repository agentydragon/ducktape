module

import Operations.Startup.Transfer
import Operations.Callback.Simulation
import Operations.Graph.Realization
import Operations.PrefixOutcomes
import Operations.ProtocolBranching
import Operations.ReentryConfirm
import Operations.ReentryPaths
import Operations.ReentryTree
import Operations.RetainedAlias
import Operations.RetainedDelivery
import Operations.Reply.Effects
import Operations.TreePrefix
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations

private def source (denial : String) :=
  "export const marker = true; let live = false; " ++
  "function receive(value) { live = value; return live; } " ++
  "const question = ask; const saved = register; const allowed = question(marker); " ++
  "if (!allowed) { " ++ denial ++ " } export const result = saved(receive); " ++
  "export const seen = live; export { live as current };"

-- The corresponding Node fixture supplies these two functions by import.
private abbrev protocol (allow : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "ask", s => some (.identity "ask", s)
    | .binding "register", s => some (.identity "register", s)
    | _, _ => none
  talk := fun
    | .host "ask" (.prim .undef) [.prim (.bool true)] false, [] =>
      (.done (.prim (.bool allow)), ["ask"])
    | .host "register" (.prim .undef) [.handle 0] false, ["ask"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["ask", "register"])
    | .value (.prim (.bool true)), ["ask", "register"] =>
      (.done (.prim (.bool true)), ["ask", "register", "reply"])
    | _, s => (.unknown "unexpected interaction", s)

private def delivery (p : Program) (d : Display) : IO Unit := do
  let w := protocol true
  let some cells := exports w p | throw (IO.userError "missing exports")
  let some live := cells.lookup "current" | throw (IO.userError "missing alias")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing snapshot")
  let startup := Machine.runProgram w d 100 p
  match RetainedAlias.afterStartup startup (Machine.call 100) 0 live [.bool false] with
  | some (.ok (.bool true, .ok (.bool false), .bool false) t) =>
    unless t.cellAt seen == some ⟨some (.bool true), false⟩ &&
        t.world.state == ["ask", "register", "reply"] do
      throw (IO.userError "wrong registered callback or snapshot")
  | _ => throw (IO.userError "second delivery failed")

private def checkFiles (state : GraphState) {actual : Except String Program}
    (files : state.Readback false actual) (mutated : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let cut ← IO.ofExcept (ExchangeCut.check pair 2)
  let d := state.startupDisplay
  let branch := MachineGuardedRegistration.checkBranch pair (cut.left.map LinkedUnit.id)
  let _ ← IO.ofExcept (branch (protocol true) d 85 4 true)
  unless branch (protocol false) d 85 4 true matches .error "unexpected earlier reply" do
    throw (IO.userError "the proof accepted a grant for the real denial reply")
  let evidence := PrefixOutcomes.check cut protocol d 85 4
  for p in [state.installed, state.layout.installed] do
    delivery p d
    match Machine.runProgram (protocol false) d 100 p with
    | .throw (.str "denied") t =>
      unless !mutated && t.world.state == ["ask"] do throw (IO.userError "unexpected denial")
    | .unknown reason t =>
      unless mutated && t.world.state == ["ask"] && (toString reason).contains "unanswered" do
        throw (IO.userError s!"unexpected stop: {reason}")
    | _ => throw (IO.userError "expected denial or unanswered branch")
  if mutated then
    unless evidence matches .error "denial did not throw before registration" do
      throw (IO.userError "accepted matching stops or refused the wrong branch")
  else
    let ⟨both⟩ ← IO.ofExcept evidence
    let _installed := PrefixOutcomes.installed (world := protocol) files.certified both
    let _reverse ← IO.ofExcept (PrefixOutcomes.check (PrefixOutcomes.reverse cut) protocol d 85 4)
    if (PrefixOutcomes.check cut protocol d 0 4).isOk then
      throw (IO.userError "accepted exhaustion")

private def stage (text : String) (world : World)
    (inspect : (state : GraphState) → {actual : Except String Program} →
      state.Readback false actual → IO Unit) (units : List Nat := [1, 2]) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let ops := [Operation.move ⟨entry, "callback.mjs", units, .exact []⟩,
    .rename ⟨"callback.mjs", "receive", "deliver"⟩]
  let state ← IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)
  unless state.startupDisplay.any (fun (_, name) => name == "deliver") do
    throw (IO.userError "missing accepted rename")
  let .isTrue strength := (inferInstance : Decidable (state.layout.strength = .allOutcomes))
    | throw (IO.userError "lost exact placement")
  let .isTrue empty := (inferInstance : Decidable (state.promises = []))
    | throw (IO.userError "unexpected promises")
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
  IO.FS.withTempDir fun root => do
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit)
        outputParts (root / "out") (root / "work") fun printed => do
      IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)

      unless printed.files.size == 2 && (printed.files.get? "callback.mjs").isSome do
        throw (IO.userError "incorrect retained output")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      have allowed : HostPromise.Worlds state.promises world := by
        rw [empty]
        simp [HostPromise.Worlds]
      let ⟨startup⟩ ← IO.ofExcept (checkWorldStartup state.installed state.layout.installed state.startupDisplay allowed)
      have files := state.readback (placementOnly := false) decoded installed (fun _ => startup)
      inspect state files
      pure (.ok ())
    IO.ofExcept result

private def exercise (mutated : Bool) : IO Unit := do
  let denial := if mutated then "unanswered();" else "throw 'denied';"
  stage (source denial) (protocol true) fun state _ files => checkFiles state files mutated

open ProtocolBranching

-- Only ordinary startup takes the approval path. The three alternatives
-- below share one suspension, with no world change at the first reply.
private abbrev approval : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "choose", s => some (.identity "choose", s)
    | .binding "keep", s => some (.identity "keep", s)
    | _, _ => none
  talk := fun
    | .host "choose" (.prim .undef) [.prim (.str "ticket")] false, [] =>
      (.done (.prim (.str "go")), [])
    | .host "keep" (.prim .undef) [.handle 0] false, [] =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["keep"])
    | .value (.prim (.bool true)), ["keep"] =>
      (.done (.prim (.bool true)), ["keep", "reply"])
    | _, s => (.unknown "unexpected interaction", s)

private def grant := Reply.returned (.str "go")
private def decline := Reply.returned (.str "no")
private def failure := Reply.raised (.str "offline")

private def spec : Protocol :=
  ⟨"choose", .undef, [.str "ticket"], [failure, decline, grant]⟩

private def alternatives (mutated : Bool) (state : GraphState)
    {actual : Except String Program} (files : state.Readback false actual) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let cut ← IO.ofExcept (ExchangeCut.check pair 2)
  let request ← IO.ofExcept (locate cut approval state.startupDisplay 85 5 spec)
  for wrong in [{ spec with operation := "keep" }, { spec with receiver := .null },
      { spec with arguments := [.str "other"] }] do
    if (locate cut approval state.startupDisplay 85 5 wrong).isOk then
      throw (IO.userError "accepted another request")
  let some exports := exports approval state.installed | throw (IO.userError "link failed")
  let some touched := exports.lookup "touched" | throw (IO.userError "missing guard cell")
  let some live := exports.lookup "current" | throw (IO.userError "missing live alias")
  let some seen := exports.lookup "seen" | throw (IO.userError "missing snapshot")
  let outcome := finish request.site request.atCall
  let .ok () normal := outcome grant | throw (IO.userError "approval stopped")
  unless normal.world.state == ["keep", "reply"] &&
      normal.cellAt touched == some ⟨some (.bool false), true⟩ do
    throw (IO.userError "approval entered denial or missed reentry")
  match RetainedAlias.deliver (Machine.call 100) 0 live [.bool false] normal with
  | .ok (.bool true, .ok (.bool false), .bool false) later =>
    unless later.cellAt seen == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "changed snapshot")
  | _ => throw (IO.userError "retained delivery failed")
  let .throw (.str "offline") early := outcome failure | throw (IO.userError "lost first throw")
  unless early.cellAt touched == some ⟨some (.bool false), true⟩ &&
      early.cellAt request.site.result == some ⟨none, false⟩ && early.world.state.isEmpty do
    throw (IO.userError "first throw resumed the guard")
  unless check request [grant, failure] matches .error "incomplete protocol" do
    throw (IO.userError "omitted normal denial passed")
  let evidence := check request [grant, decline, failure]
  if mutated then
    unless outcome decline matches .unknown _ _ do throw (IO.userError "expected unanswered branch")
    unless evidence matches .error "unanswered reply branch" do
      throw (IO.userError "accepted a stop missed by approval")
  else
    let .throw (.str "closed") late := outcome decline | throw (IO.userError "lost guard throw")
    unless late.cellAt touched == some ⟨some (.bool true), true⟩ &&
        late.cellAt request.site.result == some ⟨some (.str "no"), false⟩ && late.world.state.isEmpty do
      throw (IO.userError "guard did not preserve the public write")
    let cert ← IO.ofExcept evidence
    let _both := cert.installed files.certified
    let short ← IO.ofExcept (locate cut approval state.startupDisplay 0 5 spec)
    unless check short spec.allowed matches .error "reply exhausted fuel" do
      throw (IO.userError "exhaustion did not block the protocol")

private abbrev eventWorld (reply : Reply) (drop stop : Bool) : World where
  σ := List String
  init := []
  step := approval.step
  hostRef := approval.hostRef
  talk := fun
    | .host "choose" (.prim .undef) [.prim (.str "ticket")] false, [] =>
      let events := if drop then [] else ["choice"]
      if stop then (.unknown "no answer", events)
      else match reply with
        | .returned (.str value) => (.done (.prim (.str value)), events)
        | .raised (.str err) => (.throw (.prim (.str err)), events)
        | _ => (.unknown "unsupported answer", events)
    | .host "keep" (.prim .undef) [.handle 0] false, ["choice"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["choice", "keep"])
    | .value (.prim (.bool true)), ["choice", "keep"] =>
      (.done (.prim (.bool true)), ["choice", "keep", "reply"])
    | _, s => (.unknown "unexpected interaction", s)

private def handlers (drop : Option Reply := none) (stop := false) : Handlers where
  world := fun r => eventWorld r (drop == some r) stop
  decEq := fun _ => inferInstanceAs (DecidableEq (List String))
  events := fun _ => id
  expected := fun _ => "choice"

private def effects (state : GraphState) {actual : Except String Program}
    (files : state.Readback false actual) (mutated : Bool) : IO Unit := do
  let cut ← IO.ofExcept (ExchangeCut.check (← IO.ofExcept (checkProbePair state.installed state.layout.installed)) 2)
  let d := state.startupDisplay
  let inspect := fun h => checkEffects cut h d 85 5 spec spec.allowed
  if mutated then
    unless inspect (handlers none) matches .error "unanswered reply branch" do
      throw (IO.userError "stopped continuation passed")
    return
  let ⟨all⟩ ← IO.ofExcept (inspect (handlers none))
  let _both := installedEffects files.certified all
  for r in spec.allowed do
    unless inspect (handlers (some r)) matches .error "missing dispatch event" do
      throw (IO.userError "same reply without the effect passed")
  unless inspect (handlers none true) matches .error "dispatch stopped" do
    throw (IO.userError "stopped dispatch passed")
  unless checkEffects cut (handlers none) d 85 5 spec [grant, decline] matches .error "incomplete protocol" do
    throw (IO.userError "omitted throwing case passed")
  if (checkEffects cut (handlers none) d 0 5 spec spec.allowed).isOk then
    throw (IO.userError "fuel exhaustion passed")
  let some cells := exports approval state.installed | throw (IO.userError "missing exports")
  let some touched := cells.lookup "touched" | throw (IO.userError "missing guard cell")
  let some live := cells.lookup "current" | throw (IO.userError "missing alias")
  for p in [state.installed, state.layout.installed] do
    let .throw (.str "offline") early := Machine.runProgram (eventWorld failure false false) d 100 p
      | throw (IO.userError "expected effect then first throw")
    let .throw (.str "closed") late := Machine.runProgram (eventWorld decline false false) d 100 p
      | throw (IO.userError "expected guard throw")
    unless early.world.state == ["choice"] && late.world.state == ["choice"] &&
        early.cellAt touched == some ⟨some (.bool false), true⟩ &&
        late.cellAt touched == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "lost event or wrong guard state")
    let startup := Machine.runProgram (eventWorld grant false false) d 100 p
    match RetainedAlias.afterStartup startup (Machine.call 100) 0 live [.bool false] with
    | some (.ok (.bool true, .ok (.bool false), .bool false) t) =>
      unless t.world.state == ["choice", "keep", "reply"] do throw (IO.userError "incorrect history")
    | _ => throw (IO.userError "missing retained write after event")

private def branching (mutated : Bool) : IO Unit := do
  let denial := if mutated then "unanswered();" else "throw 'closed';"
  let text := "export const ticket = 'ticket'; let live = false; " ++
    "function receive(value) { live = value; return live; } " ++
    "export let touched = false; const question = choose; const saved = keep; " ++
    "const choice = question(ticket); if (choice === 'no') { touched = true; " ++ denial ++ " } " ++
    "export const result = saved(receive); export const seen = live; export { live as current };"
  stage text approval (alternatives mutated)
  stage text (eventWorld grant false false) fun state _ files => effects state files mutated

private def token := Reply.returned (.str "token")
private def accept := Reply.returned (.str "accepted")
private def expired := Reply.raised (.str "expired")

private def opening : TreePrefix.Choice :=
  ⟨⟨"open", .undef, [.str "ticket"], [failure, token]⟩, fun _ => "open", by simp⟩

private def confirmation (v : Val) : TreePrefix.Choice :=
  ⟨⟨"confirm", .undef, [v], [accept, expired]⟩, fun r => if r == accept then "accepted" else "expired",
    by simp⟩

private inductive Fault where
  | none | event | stop | drift
  deriving DecidableEq

private def driver (fault : Fault := .none) : TreePrefix.Host where
  resolve := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun path msg s => match msg, s with
    | .host "open" (.prim .undef) [.prim (.str "ticket")] false, [] =>
      if path == [failure] then (.throw (.prim (.str "offline")), ["open"])
      else (.done (.prim (.str "token")), ["open"])
    | .host "adjust" (.prim .undef) [.prim (.str "token")] false, ["open"] =>
      -- Negative control only: same argument, but a side effect before
      -- confirmation depends on the future reply.
      let log := if fault == .drift && path == [token, expired] then ["open", "drift"] else ["open"]
      (.done (.prim (.str "token")), log)
    | .host "confirm" (.prim .undef) [.prim (.str "token")] false, "open" :: _ =>
      if path == [token, accept] then (.done (.prim (.str "accepted")), s ++ ["accepted"])
      else if fault == .stop then (.unknown "unanswered confirmation", s)
      else (.throw (.prim (.str "expired")), s ++ [if fault == .event then "wrong" else "expired"])
    | _, _ => (.unknown "unexpected interaction", s)

private def tree (drift : Bool) : IO Unit := do
  let middle := if drift then "live = adjust(token);" else "live = token;"
  let text := "export const ticket = 'ticket'; export const idle = 'idle'; " ++
    "function receive(value) { return value; } export let live = idle; " ++
    "const start = open; const finish = confirm; const token = start(ticket); " ++
    middle ++ " const answer = finish(live); live = receive(answer);"
  let ok := driver .none
  let plan := TreePrefix.Tree.more opening fun v => .last (confirmation v)
  let approved := [token, accept]
  let paths := [[failure], approved, [token, expired]]
  stage text (ok.world approved) fun state _ files => do
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let cut ← IO.ofExcept (ExchangeCut.check pair 2)
    let d := state.startupDisplay
    let inspect := fun h => TreePrefix.check cut h d 85 5 plan paths
    if drift then
      let bad := driver .drift
      -- Each independent run passes. Only the shared check sees drift.
      for route in plan.routes do
        let _ ← IO.ofExcept (TreePrefix.runRoute cut bad d 85 5 route)
      unless inspect bad matches .error "different checkpoints" do
        throw (IO.userError "unrelated prefix states passed")
      return
    let ⟨covered⟩ ← IO.ofExcept (inspect ok)
    let _both := covered.installed files.certified
    -- Alter only the target scope at the first call. The source suffix,
    -- machine snapshot, request and actual answer all stay fixed.
    let ⟨trace, _⟩ ← IO.ofExcept (TreePrefix.runRoute cut ok d 85 5 (.last opening.spec failure "open"))
    let [first] := trace | throw (IO.userError "missing opening call")
    let (id, stmt, env) :: rest := first.here.targetSuffix | throw (IO.userError "missing target tail")
    let changed := { env with vars := ("idle", first.here.result) :: env.vars }
    let other := { first.here with targetSuffix := (id, stmt, changed) :: rest }
    unless TreePrefix.agree trace [{ first with here := other }] matches .error "different checkpoints" do
      throw (IO.userError "target-only scope drift passed")
    let some cells := exports (ok.world approved) state.installed | throw (IO.userError "no exports")
    let some live := cells.lookup "live" | throw (IO.userError "missing public cell")
    for p in [state.installed, state.layout.installed] do
      for path in paths do
        let w := ok.world path
        match Machine.runProgram w d 100 p with
        | .throw (.str "offline") s =>
          unless path == [failure] && s.world.state == ["open"] &&
              s.cellAt live == some ⟨some (.str "idle"), true⟩ do
            throw (IO.userError "first throw ran the write")
        | .throw (.str "expired") s =>
          unless path == [token, expired] && s.world.state == ["open", "expired"] &&
              s.cellAt live == some ⟨some (.str "token"), true⟩ do
            throw (IO.userError "second throw lost the first effect")
        | .ok () s =>
          unless path == approved && s.world.state == ["open", "accepted"] &&
              s.cellAt live == some ⟨some (.str "accepted"), true⟩ do
            throw (IO.userError "second return did not resume the suffix")
        | _ => throw (IO.userError "unobserved leaf")
    unless TreePrefix.check cut ok d 85 5 plan [[failure], approved] matches .error "incomplete tree" do
      throw (IO.userError "dropped second choice passed")
    unless TreePrefix.check cut ok d 85 5 plan [[failure], approved, approved] matches .error "incomplete tree" do
      throw (IO.userError "duplicate approval replaced an allowed throw")
    let wrong := TreePrefix.Tree.more opening fun _ => .last (confirmation (.str "other"))
    unless TreePrefix.check cut ok d 85 5 wrong paths matches .error "request mismatch" do
      throw (IO.userError "wrong second argument passed")
    for fault in [Fault.event, Fault.stop] do
      let bad := driver fault
      for route in plan.routes.take 2 do
        let _ ← IO.ofExcept (TreePrefix.runRoute cut bad d 85 5 route)
      let expected := if fault == .event then "wrong dispatch effect" else "dispatch stopped"
      let .error reason := inspect bad | throw (IO.userError "approval hid the other reply")
      unless reason == expected do throw (IO.userError reason)
    if (TreePrefix.check cut ok d 0 5 plan paths).isOk then throw (IO.userError "exhaustion passed")

namespace Deep

open TreePrefix

private def permit := Reply.returned (.str "permit")
private def denied := Reply.raised (.str "denied")

private def second (v : Val) : Choice :=
  ⟨⟨"verify", .undef, [v], [denied, permit]⟩, fun _ => "verify", by simp⟩

private def full : Tree := .more opening fun v => .more (second v) fun w => .last (confirmation w)
private def frontier : Tree := .more opening fun v => .more (second v) fun w => .pending (confirmation w).spec
private def approved := [token, permit, accept]
private def cases := [[failure], [token, denied], approved, [token, permit, expired]]

private def host (fault : Fault) : Host where
  resolve := (driver .none).resolve
  talk := fun path msg s => match msg, s with
    | .host "open" (.prim .undef) [.prim (.str "ticket")] false, [] =>
      if path == [failure] then (.throw (.prim (.str "offline")), ["open"])
      else (.done (.prim (.str "token")), ["open"])
    | .host "verify" (.prim .undef) [.prim (.str "token")] false, ["open"] =>
      if path == [token, denied] then (.throw (.prim (.str "denied")), ["open", "verify"])
      else (.done (.prim (.str "permit")), ["open", "verify"])
    | .host "adjust" (.prim .undef) [.prim (.str "permit")] false, ["open", "verify"] =>
      let drift := fault == .drift && path == [token, permit, expired]
      (.done (.prim (.str "permit")), if drift then s ++ ["drift"] else s)
    | .host "confirm" (.prim .undef) [.prim (.str "permit")] false, "open" :: "verify" :: _ =>
      if path == approved then (.done (.prim (.str "accepted")), s ++ ["accepted"])
      else if fault == .stop || path == [token, permit] then (.unknown "no final answer", s)
      else (.throw (.prim (.str "expired")), s ++ [if fault == .event then "wrong" else "expired"])
    | _, _ => (.unknown "unexpected interaction", s)

def exercise (drift : Bool) : IO Unit := do
  let write := if drift then "live = adjust(permit);" else "live = permit;"
  let text := "export const ticket = 'ticket'; export const idle = 'idle'; " ++
    "function receive(value) { return value; } export let live = idle; " ++
    "const start = open; const validate = verify; const finish = confirm; " ++
    "const token = start(ticket); live = token; const permit = validate(live); " ++
    write ++ " const answer = finish(live); live = receive(answer);"
  let ok := host .none
  stage text (ok.world approved) fun state _ files => do
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let cut ← IO.ofExcept (ExchangeCut.check pair 2)
    let d := state.startupDisplay
    let inspect := fun h => TreePrefix.check cut h d 85 6 full cases
    let ⟨covered⟩ ← IO.ofExcept (inspect ok)
    let _both := covered.installed files.certified
    if drift then
      let bad := host .drift
      for route in full.routes do
        let _ ← IO.ofExcept (runRoute cut bad d 85 6 route)
      unless inspect bad matches .error "different checkpoints" do
        throw (IO.userError "third request accepted inconsistent history")
      return
    let pending := [token, permit]
    let ⟨suspended⟩ ← IO.ofExcept (TreePrefix.check cut ok d 85 6 frontier
      [[failure], [token, denied], pending])
    let _bothOpen := suspended.installed files.certified
    let some cells := exports (ok.world approved) state.installed | throw (IO.userError "no exports")
    let some live := cells.lookup "live" | throw (IO.userError "missing live export")
    for p in [state.installed, state.layout.installed] do
      unless Machine.runProgram (ok.world pending) d 100 p matches .unknown _ _ do
        throw (IO.userError "expected a still-open confirmation")
      for path in cases do
        let expected := if path == [failure] then ("idle", ["open"])
          else if path == [token, denied] then ("token", ["open", "verify"])
          else if path == approved then ("accepted", ["open", "verify", "accepted"])
          else ("permit", ["open", "verify", "expired"])
        let w := ok.world path
        let final ← match Machine.runProgram w d 100 p with
          | .ok () s =>
            unless path == approved do throw (IO.userError "unexpected return")
            pure s
          | .throw e s =>
            unless path.getLast? == some (.raised e) do throw (IO.userError "wrong throw")
            pure s
          | _ => throw (IO.userError "unobserved path")
        unless final.world.state == expected.2 && final.cellAt live == some ⟨some (.str expected.1), true⟩ do
          throw (IO.userError "lost observable prefix or live cell")
    unless TreePrefix.check cut ok d 85 6 full (cases.take 3) matches .error "incomplete tree" do
      throw (IO.userError "dropped third choice passed")
    for fault in [Fault.event, Fault.stop] do
      let bad := host fault
      for route in full.routes.take 3 do
        let _ ← IO.ofExcept (runRoute cut bad d 85 6 route)
      let expected := if fault == .event then "wrong dispatch effect" else "dispatch stopped"
      let .error reason := inspect bad | throw (IO.userError "approval hid a bad late reply")
      unless reason == expected do throw (IO.userError reason)
    if (TreePrefix.check cut ok d 0 6 full cases).isOk then throw (IO.userError "exhaustion passed")

end Deep

private def registrationInputs {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) : IO (Nat × Addr) := do
  let count := (OrderedMachine.active link).findIdx fun u => match u.stmt with
    | .decl .const "result" _ => true
    | _ => false
  let ⟨site, _⟩ ← IO.ofExcept (MachineDirectCall.locate link 96 count)
  let .obj callback := site.argument | throw (IO.userError "missing callback")
  return (count, callback)

namespace CallbackPaths

open ReentryPaths

private inductive Fault where
  | none | drift | receiver | argument | slot | unanswered | wrongThrow
  deriving DecidableEq

private def host (fault : Fault := .none) : TreePrefix.Host where
  resolve := (driver .none).resolve
  talk := fun path msg s =>
    let arg := path.head? == some (.returned (.bool true))
    let closed := path == pathFor arg true none
    let fail := path == pathFor arg false (some ReentryPaths.expired)
    match msg, s with
    | .host "register" (.prim .undef) [.handle 0] false, [] =>
      let receiver := if fault == .receiver then Primitive.null else .undef
      let value := if fault == .argument then !arg else arg
      (.call (.handle (if fault == .slot then 1 else 0)) (.prim receiver) [.prim (.bool value)], ["register"])
    | .value (.prim (.bool false)), ["register"]
    | .threw (.prim (.str "delivery")), ["register"] =>
      if !closed then (.done (.prim (.bool true)), history false)
      else if fault == .unanswered then (.unknown "pending", history true)
      else if fault == .wrongThrow then (.throw (.prim (.str "other")), history true)
      else (.throw (.prim (.str "closed")), history true)
    | .host "adjust" (.prim .undef) [.prim (.bool v)] false, ["register", "handled"] =>
      (.done (.prim (.bool (if fault == .drift && fail then !v else v))), s)
    | .host "confirm" (.prim .undef) [.handle 0] false, ["register", "handled"] =>
      if fail then (.throw (.prim (.str "expired")), s ++ ["expired"])
      else if path == pathFor arg false (some ReentryPaths.accept) then
        (.done (.prim (.str "accepted")), s ++ ["accepted"])
      else (.unknown "pending confirmation", s)
    | _, _ => (.unknown "unexpected callback interaction", s)

def exercise (substitute : Bool) : IO Unit := do
  let alias := if substitute then "mirror" else "live"
  let text := "export const marker = true; export let live = null; " ++
    "function receive(next) { live = next; if (next) throw 'delivery'; return next; } " ++
    "const saved = register; const finish = confirm; export const result = saved(receive); " ++
    "export let mirror = adjust(live); export const answer = finish(receive); " ++
    "export { " ++ alias ++ " as current };"
  let ok := host .none
  let approved := ok.world (pathFor false false (some ReentryPaths.accept))
  stage text approved fun state _ files => do
    let d := state.startupDisplay
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let (count, callback) ← registrationInputs (pair.before.forWorld approved d)
    match found : state.before.modules.find? (·.name == state.entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name pair.before.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let some live := cells.lookup "live" | throw (IO.userError "no live cell")
        let some current := cells.lookup "current" | throw (IO.userError "no public alias")
        let some result := cells.lookup "result" | throw (IO.userError "no registration result")
        let some mirror := cells.lookup "mirror" | throw (IO.userError "no mirror")
        let k : Contract := ⟨callback, 0, live⟩
        let inspect := fun h => ReentryPaths.check pair h d 96 count k
        let ⟨covered⟩ ← IO.ofExcept (inspect ok)
        if substitute then
          let .ok () t := Machine.runProgram approved d 111 state.installed | throw (IO.userError "startup failed")
          unless current != live && t.cellAt live == t.cellAt current do
            throw (IO.userError "expected distinct same-valued cells")
          unless aliases k cells matches .error "substituted live alias" do
            throw (IO.userError "accepted a copied binding")
          return
        let ⟨binding⟩ ← IO.ofExcept (aliases k cells)
        let _installed := covered.installed files.certified pair (List.mem_of_find?_eq_some found)
          resolved binding
        for arg in [false, true] do
          for p in [state.installed, state.layout.installed] do
            let w := ok.world (pathFor arg true none)
            let .throw (.str "closed") t := Machine.runProgram w d 111 p | throw (IO.userError "host did not throw")
            unless t.cellAt current == some ⟨some (.bool arg), true⟩ &&
                t.cellAt result == some ⟨none, false⟩ && t.cellAt mirror == some ⟨none, true⟩ do
              throw (IO.userError "host throw lost the write or ran the suffix")
            let openWorld := ok.world (pathFor arg false none)
            unless Machine.runProgram openWorld d 111 p matches .unknown _ _ do
              throw (IO.userError "pending confirmation supplied a completed run")
          let bad := host .drift
          let ⟨key, _⟩ ← IO.ofExcept (halt pair bad d 96 count k arg)
          for answer in answers do
            let _ ← IO.ofExcept (ReentryPaths.resume pair bad d 96 count k arg key answer)
        unless inspect (host .drift) matches .error "siblings diverged before their choice" do
          throw (IO.userError "accepted a future-dependent shared write")
        -- The same delivery and final host log cannot substitute for the
        -- promised registration throw, even on a pending conversation.
        unless inspect (host .unanswered) matches .error "unanswered report" do
          throw (IO.userError "accepted an unanswered report as a registration throw")
        unless inspect (host .wrongThrow) matches .error "unexpected throw" do
          throw (IO.userError "accepted a different registration exception")
        for fault in [Fault.receiver, Fault.argument, Fault.slot] do
          if (inspect (host fault)).isOk then throw (IO.userError "accepted a changed callback request")

end CallbackPaths

namespace Repeated

open ReentryTree

private def plan : Tree :=
  .fork (.call true (.fork (.leaf .closed) (.call false (.fork (.leaf .done) (.leaf .pending)))))
    (.call false (.call true (.leaf .done)))

private def host (drift : Bool) : TreePrefix.Host where
  resolve := (driver .none).resolve
  talk := fun path msg s =>
    let ask := fun arg => (CoreJS.Request.call (.handle 0) (.prim .undef) [.prim (.bool arg)], s ++ [event arg])
    let pending := path == (Route.mk [true, false] .pending).path
    match msg, s with
    | .host "register" (.prim .undef) [.handle 0] false, [] =>
      ask (path.head? == some (.returned (.bool true)))
    | .host "adjust" (.prim .undef) [.prim (.bool v)] false, _ =>
      -- The second delivery overwrites this write. Each run still
      -- reports the correct result and ends with the right live value.
      let wrong := drift && s == ["call true"] && path == (Route.mk [true, false] .done).path
      (.done (.prim (.bool (if wrong then !v else v))), s)
    | .threw (.prim (.str "delivery")), ["call true"] =>
      if path == (Route.mk [true] .closed).path then (.throw (.prim (.str "closed")), s ++ ["closed"])
      else ask false
    | .value (.prim (.bool false)), ["call false"] => ask true
    | .value (.prim (.bool false)), ["call true", "call false"]
    | .threw (.prim (.str "delivery")), ["call false", "call true"] =>
      if pending then (.unknown "pending", s ++ ["pending"])
      else (.done (.prim (.bool true)), s ++ ["done"])
    | _, _ => (.unknown "unexpected reentry", s)

def exercise : IO Unit := do
  let text := "export const marker = true; export let stamp = null; export let live = null; " ++
    "function receive(next) { live = next; stamp = adjust(next); if (next) throw 'delivery'; return next; } " ++
    "const saved = register; export const result = saved(receive); export const seen = live; " ++
    "export { live as current };"
  let ok := host false
  let approved := ok.world (Route.mk [true, false] .done).path
  stage text approved (units := [1, 2, 3]) fun state _ files => do
    let d := state.startupDisplay
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let (count, callback) ← registrationInputs (pair.before.forWorld approved d)
    match found : state.before.modules.find? (·.name == state.entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name pair.before.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let some live := cells.lookup "live" | throw (IO.userError "no live export")
        let some stamp := cells.lookup "stamp" | throw (IO.userError "no stamp")
        let some seen := cells.lookup "seen" | throw (IO.userError "no snapshot")
        let k : ReentryPaths.Contract := ⟨callback, 0, live⟩
        let ⟨alias⟩ ← IO.ofExcept (ReentryPaths.aliases k cells)
        let inspect := fun h => ReentryTree.check pair h d 96 count k plan
        let ⟨covered⟩ ← IO.ofExcept (inspect ok)
        let _installed := covered.installed files.certified pair (List.mem_of_find?_eq_some found)
          resolved alias
        let bad := host true
        for route in plan.routes do
          let _ ← IO.ofExcept (ReentryTree.runRoute pair bad d 96 count k route)
          let some last := route.args.getLast? | throw (IO.userError "no delivery")
          for h in [ok, bad] do
            for p in [state.installed, state.layout.installed] do
              let w := h.world route.path
              let final ← match route.stop, Machine.runProgram w d 111 p with
                | .closed, .throw (.str "closed") t => pure t
                | .pending, .unknown (.world "pending") t => pure t
                | .done, .ok () t => pure t
                | _, _ => throw (IO.userError "wrong end of conversation")
              let written : Option Binding := some ⟨some (.bool last), true⟩
              let captured := if route.stop == .done then some (.bool last) else none
              unless final.cellAt stamp == written && final.cellAt live == written &&
                  final.cellAt seen == some ⟨captured, false⟩ do
                throw (IO.userError "lost delivery or ran skipped suffix")
        unless inspect bad matches .error "different callback write" do
          throw (IO.userError "accepted a future-dependent earlier write")

end Repeated

namespace Confirmation

open ReentryPaths ReentryConfirm

private inductive Fault where
  | none | drift | unknown
  deriving BEq

private def scripts := [[true, false], [false, true]]

private def host (fault : Fault := .none) : TreePrefix.Host where
  resolve := (driver .none).resolve
  talk := fun path msg s =>
    let ask := fun arg => (CoreJS.Request.call (.handle 0) (.prim .undef) [.prim (.bool arg)],
      s ++ [ReentryTree.event arg])
    let first := path.head? == some (.returned (.bool true))
    let fail := path.getLast? == some ReentryPaths.expired
    match msg, s with
    | .host "register" (.prim .undef) [.handle 0] false, [] => ask first
    | .threw (.prim (.str "delivery")), ["call true"] => ask false
    | .value (.prim (.bool false)), ["call false"] => ask true
    | .threw (.prim (.str "delivery")), ["call false", "call true"]
    | .value (.prim (.bool false)), ["call true", "call false"] =>
      if path.getLast? == some (decision true) then (.throw (.prim (.str "closed")), s ++ ["closed"])
      else (.done (.prim (.bool true)), s ++ ["done"])
    | .host "adjust" (.prim .undef) [.prim .null] false, _ => (.done (.prim .null), s)
    | .host "adjust" (.prim .undef) [.prim (.bool v)] false, _ =>
      (.done (.prim (.bool (if fault == .drift && fail then !v else v))), s)
    | .host "confirm" (.prim .undef) [.handle 0] false, _ =>
      if fault == .unknown && fail then (.unknown "no confirmation", s)
      else if fail then (.throw (.prim (.str "expired")), s ++ ["expired"])
      else (.done (.prim (.str "accepted")), s ++ ["accepted"])
    | _, _ => (.unknown "unexpected request", s)

def exercise (wrong : Bool) : IO Unit := do
  let text := "export const marker = true; export let live = null; export let twin = null; " ++
    "function receive(next) { " ++ (if wrong then "twin" else "live") ++
    " = next; if (next) throw 'delivery'; return next; } " ++
    "const saved = register; const finish = confirm; export const result = saved(receive); " ++
    "export const stamp = adjust(live); export const answer = finish(receive); export { live as current };"
  let approved := host .none
  let world := approved.world (Route.mk [true, false] (some ReentryPaths.accept)).path
  stage text world (units := [1, 2, 3]) fun state _ files => do
    let d := state.startupDisplay
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let (count, callback) ← registrationInputs (pair.before.forWorld world d)
    match found : state.before.modules.find? (·.name == state.entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name pair.before.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let some live := cells.lookup "live" | throw (IO.userError "missing live")
        let k : Contract := ⟨callback, 0, live⟩
        let ⟨alias⟩ ← IO.ofExcept (aliases k cells)
        let paths := (routes scripts).map Route.path
        let inspect := fun h => ReentryConfirm.check pair h d 96 count k scripts
        if wrong then
          unless inspect approved paths matches .error "wrong captured live cell" do
            throw (IO.userError "accepted a callback writing the wrong cell")
          return
        let ⟨all⟩ ← IO.ofExcept (inspect approved paths)
        have _installed := all.installed files.certified pair (List.mem_of_find?_eq_some found) resolved alias
        unless inspect approved paths.tail matches .error "incomplete protocol" do
          throw (IO.userError "accepted a missing registration throw")
        unless inspect (host .unknown) paths matches .error "dispatch stopped" do
          throw (IO.userError "accepted a missing confirmation answer")
        for route in routes scripts do
          let _ ← IO.ofExcept (ReentryConfirm.runRoute pair (host .drift) d 96 count k route)
        unless inspect (host .drift) paths matches .error "different confirmation point" do
          throw (IO.userError "accepted a write depending on a future confirmation reply")

end Confirmation

namespace SimulationTest

open CallbackDelivery CallbackSimulation

private def host : TreePrefix.Host where
  resolve := (driver .none).resolve
  talk := fun _ msg s =>
    match msg with
    | .host "register" (.prim .undef) [.handle 0] false =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool false)], s)
    | .value (.prim (.bool false)) =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], s)
    | .threw (.prim (.str "delivery")) => (.done (.prim (.bool true)), s)
    | .host "confirm" .. | .host "audit" .. => (.done (.prim .null), s)
    | _ => (.unknown "unexpected request", s)

-- One concrete host for strict publication. The interaction additionally
-- admits other deliveries, catching, rethrowing and later denials.
private def choices : Choices := fun e =>
  match e.message, e.value with
  | .host "register" .., .null => [.call .undef [.bool false], .call .undef [.bool true]]
  | .value (.prim (.bool false)), .bool false => [.done (.bool true), .call .undef [.bool true]]
  | .threw (.prim (.str "delivery")), .bool true => [.raise (.str "delivery"), .done (.bool true)]
  | .host "confirm" .., .bool _ => [.done .null, .raise (.str "expired"), .call .undef [.bool true]]
  | .host "audit" .., .bool _ => [.done .null, .raise (.str "closed")]
  | _, _ => []

def exercise : IO Unit := do
  let text := "export const marker = true; export let status = null; export let twin = null; " ++
    "function receive(next) { status = next; if (next) throw 'delivery'; return next; } " ++
    "const saved = register; const finish = confirm; const other = audit; " ++
    "export const result = saved(receive); export const stamp = status; " ++
    "export const answer = finish(receive); export const last = other(receive); " ++
    "export { status as exposed, status as current };"
  let world := host.world []
  stage text world (units := [1, 2, 3]) fun state _ files => do
    let d := state.startupDisplay
    let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
    let cut ← IO.ofExcept (ExchangeCut.check pair 3)
    let (count, callback) ← registrationInputs (pair.before.forWorld world d)
    match found : state.before.modules.find? (·.name == state.entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name pair.before.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let some cell := cells.lookup "status" | throw (IO.userError "missing status")
        let k : BindingSpec := ⟨callback, 0, "status", cell, "exposed", "current"⟩
        let ⟨alias⟩ ← IO.ofExcept (CallbackDelivery.aliases k cells)
        let plan : Plan := [(1, "confirm"), (0, "audit")]
        let inspect := fun depth binding replies =>
          @CallbackSimulation.check _ _ pair world (inferInstanceAs (DecidableEq (List String))) d 85 count depth "register" binding replies plan
        let ⟨all⟩ ← IO.ofExcept (inspect 8 k choices)
        have _installed := all.installed files.certified pair (List.mem_of_find?_eq_some found) resolved alias
        let contract : ReentryPaths.Contract := ⟨k.callback, k.slot, k.cell⟩
        let c ← IO.ofExcept (ReentryPaths.registration pair world d 85 count contract)
        if c.site.atCall.region - 1 ∈ cut.left.map LinkedUnit.id then
          throw (IO.userError "registration inside exchanged prefix")
        let sent ← IO.ofExcept (ReentryPaths.handoff (h := host) (path := []) c)
        unless k.captures sent.obj do throw (IO.userError "different captured binding")
        let first ← IO.ofExcept (deliverFor machineRequest k sent.obj 88 contract.message
          sent.handed sent.initial.1)
        let second ← IO.ofExcept (deliverFor machineRequest k sent.obj 87 first.event first.after first.kept)
        unless first.value == .bool false && second.value == .bool true do
          throw (IO.userError "lost a write during reentry")
        unless second.event matches .threw (.prim (.str "delivery")) do
          throw (IO.userError "lost callback throw")
        let ⟨after, ⟨caught⟩⟩ ← IO.ofExcept (ReentryPaths.terminal (h := host) (path := [])
          second.event second.after false)
        have reply : MachineReply k.slot 89 contract.message sent.handed (.ok (.bool true)) after :=
          first.prepend (second.prepend (.done caught rfl))
        have _both := c.runs (sent.handles reply.converse)
        let .ok () final := ReentryPaths.completed c.site (.ok (.bool true) after)
          | throw (IO.userError "caught delivery did not reach the end of the schedule")
        unless final.cellAt k.cell == some ⟨some (.bool true), true⟩ &&
            final.world.handed[k.slot]? == some k.callback do
          throw (IO.userError "confirmation lost the live write or retained handle")
        unless CallbackDelivery.aliases { k with alias := "twin" } cells matches .error _ do
          throw (IO.userError "accepted a different public cell")
        unless inspect 8 { k with lexical := "twin" } choices matches .error "different captured binding" do
          throw (IO.userError "accepted a different capture")
        unless inspect 8 { k with slot := 1 } choices matches .error "different handed slot" do
          throw (IO.userError "accepted a different handed slot")
        unless inspect 2 k choices matches .error "uncovered interaction" do
          throw (IO.userError "accepted a partial search")
        let missing : Choices := fun e =>
          if e.operation == "audit" && e.value == .bool true then [] else choices e
        unless inspect 8 k missing matches .error "missing response" do
          throw (IO.userError "accepted an unanswered third request")
        unless @CallbackSimulation.check _ _ pair world (inferInstanceAs (DecidableEq (List String))) d 85 count 8 "register" k choices
            [(1, "confirm"), (0, "elsewhere")] matches .error "unavailable response" do
          throw (IO.userError "accepted a fabricated third request")

end SimulationTest

public def main : IO Unit := do
  exercise false
  exercise true
  branching false
  branching true
  tree false
  tree true
  Deep.exercise false
  Deep.exercise true
  CallbackPaths.exercise false
  CallbackPaths.exercise true
  Repeated.exercise
  Confirmation.exercise false
  Confirmation.exercise true
  SimulationTest.exercise
