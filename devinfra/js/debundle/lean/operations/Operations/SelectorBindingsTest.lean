module

import Operations.SelectorBindings
import Operations.SelectorSpec
import Operations.StartupTransfer
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations
open ModuleFiles Resolved SelectorReadback SelectorRealization SelectorBindings

private def entry := "entry.mjs"

/-- A log in reverse order. The host must invoke the handle it was given
before it can answer decide, and report can only follow the callback. -/
private abbrev host (answer : Request) : World where
  σ := List Told
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding n, s => if ["register", "decide", "report"].contains n then some (.identity n, s) else none
    | _, _ => none
  talk := fun msg log =>
    let request : Request := match msg, log with
      | .host "register" (.prim .undef) [.handle _] false, [] => .done (.prim .undef)
      | .host "decide" (.prim .undef) [.prim (.num 7)] false, [.host "register" _ [.handle k] _] =>
        .call (.handle k) (.prim .undef) [.prim (.num 7)]
      | .value (.prim (.num 7)), [.host "decide" .., _] => answer
      | .host "report" (.prim .undef) [.prim (.num _)] false, [.value _, _, _] => .done (.prim .undef)
      | _, _ => .unknown "unexpected interaction"
    (request, msg :: log)

private def reached {w} (result : Res w Unit) (refused : Bool) :
    Except String { s : State w // result = SelectorBindings.exit s
      (if refused then some ⟨.str "refused", rfl⟩ else none) } := do
  match hit : result with
  | .ok () s =>
    if h : refused = false then return ⟨s, by simp [hit, h, SelectorBindings.exit]⟩
    throw "expected refusal"
  | .throw e s =>
    if h : refused = true ∧ e = .str "refused" then return ⟨s, by simp [hit, h.1, h.2, SelectorBindings.exit]⟩
    throw "wrong exception"
  | _ => throw "no checkpoint"

private def exercise {initial existing mode input sources excluded attempts}
    {run : Selection initial existing mode} {failed scan enabled} {plan : Plan run scan enabled}
    {tree actual} (staged : Staged (input := input) sources excluded attempts run failed plan tree actual)
    (full : input.standIns = []) (proveSchedule : Bool) (answer : Request) (refused : Bool) (expected : Float) :
    Except String Unit := do
  let d := plan.names.state.startupDisplay
  let w := host answer
  let [⟨original, member⟩] := initial.before.modules.attach | throw "expected one original"
  let l := (← checkLink initial.installed).forWorld w d
  let r := (← checkLink plan.names.state.layout.installed).forWorld w d
  let ⟨output, read⟩ ← DisplayMove.result (actual >>= (LinkedInput.installTemplates · plan.names.state.templates))
  let out := (← checkLink output).forWorld w d
  let ⟨ids, names⟩ ← SelectorBindings.resolve l original.name "current" "send"
  let ⟨published, resolved⟩ ← SelectorBindings.resolve out original.name "current" "send"
  if (SelectorBindings.resolve out original.name "current" "deliver").isOk then
    throw "the printed local name leaked into the public namespace"
  let ⟨s, hit⟩ ← reached (beforeJobs w d 256 initial.installed) refused
  let [.value _, _, .host "register" _ [.handle slot] _] := s.world.state | throw "bad registration"
  let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := s.jobs.toList | throw "missing await"
  let some (.awaitContinuation _ _ false) := (s.objAt handler).bind Obj.code | throw "wrong job"
  let v ← SelectorBindings.inspect s d ids "live" slot
  have _identity : ids = published := (linked staged full read l out member names).unique resolved
  let [source] := sources.attach | throw "expected one selector source"
  let some pin := (SelectorResolution.pins source.val.modules).attach.find? (·.val.binding == "receive")
    | throw "missing callback pin"
  let [values, cell] := run.moves.attach | throw "expected both owners"
  let ⟨_name⟩ ← checkPin staged full v source pin cell
  if (checkPin staged full v source pin values).isOk then throw "accepted wrong callback owner"
  if proveSchedule then
    let some ⟨units⟩ := transferUnits [] l r 248 | throw "unproved schedule"
    have same : beforeJobs w d 256 initial.installed =
        beforeJobs w d 256 plan.names.state.layout.installed := by
      simp only [beforeJobs, M.bind_apply, l.equation, r.equation]
      exact units
    have _proof := SelectorBindings.checkpoint staged full read l out member names same hit v
    pure ()
  unless published == ids && v.value == .num expected do throw "changed export"
  let .ok (.str "deliver") _ := getProp (callFn 20) (.obj v.callback) (.str "name") s
    | throw "missing accepted name"
  if (SelectorBindings.inspect s d ⟨ids.alias, ids.live⟩ "live" slot).isOk then throw "accepted swapped cells"
  if (SelectorBindings.inspect s [] ids "live" slot).isOk then throw "accepted stale display"
  if (SelectorBindings.inspect s d ids "live" (slot + 1)).isOk then throw "accepted missing handle"
  -- Refusal returns the undrained state. Only a separate host checkpoint
  -- may report then. The normal path drains as part of runProgram.
  let ⟨ending, _⟩ ← reached (Machine.runProgram true w d 256 output) refused
  let final ← if refused then do
      unless ending.jobs.size == 1 do throw "premature drain"
      let .ok () t := Machine.drainJobs 256 256 ending | throw "host checkpoint failed"
      pure t
    else pure ending
  let [.host "report" _ [.prim (.num n)] _, _, _, _] := final.world.state | throw "missing report"
  let after ← SelectorBindings.inspect final d published "live" slot
  unless final.jobs.isEmpty && n == expected && after.value == .num n && after.callback == v.callback do
    throw "changed callback, live cell or report"
  if (reached (beforeJobs w d 0 initial.installed) false).isOk then throw "accepted fuel stop"
  if (reached (beforeJobs (host (.unknown "no answer")) d 256 initial.installed) false).isOk then
    throw "accepted unknown answer"

private def suite (root out : System.FilePath) (source : String) (proveSchedule : Bool) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let .isTrue full := (inferInstance : Decidable (input.standIns = [])) | throw (IO.userError "partial input")
  let path := root / "modules" / "input"
  let values ← AuthoredSpec.readModule (path / "values.yaml")
  let cell ← AuthoredSpec.readModule (path / "cell.yaml")
  -- Both number claims must fail. Keep the callback rename in its own owner.
  let collision := { values with members := values.members.map fun m => { m with name := some "number" } }
  let modules : Array SelectorCandidates.ModuleSpec :=
    #[{ path := "values", spec := collision }, { path := "cell", spec := cell }]
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let (placement, receipt) ← IO.ofExcept ((SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program := parsed.program, modules, importOrder := modules.map (·.path),
      sourceSha256 := some digest }).mapError (·.reason))
  let chunk : ChunkPlacement := ⟨"main", entry, placement⟩
  let chosen ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [] [])
  let ⟨initial, initialized⟩ ← IO.ofExcept (DisplayMove.result (GraphState.init [] entry input))
  let (run, _) ← IO.ofExcept ((executePreferred initial [] false [chunk] steps).mapError (·.refusal.reason))
  unless run.moves.map (·.operation.units) == [[0, 2], [1, 3]] do throw (IO.userError "wrong owner groups")
  if (planEdits run facts true false).isOk then throw (IO.userError "strict collision accepted")
  let plan ← IO.ofExcept ((planEdits run facts true true).mapError (·.2.reason))
  let [(_, some _), (_, some _), (edit, none)] := plan.rows | throw (IO.userError "wrong decisions")
  unless edit.operation.binding == "receive" && edit.operation.to == "deliver" do
    throw (IO.userError "wrong survivor")
  let final := plan.names.state
  let parts ← final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  IO.ofExcept (← certifyOutput parts (out / "emitted") (out / "work") fun tree => pure do
    let ⟨covered⟩ ← SelectorCoverage.check [chosen] [] (steps.flatMap (·.moves)) run
      (SelectorCoverage.noneRefused run)
    let ⟨agree⟩ ← SelectorReadback.check [chosen.chunk] run.moves (operations false run.steps.toList) final
    let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained [chosen] run.moves = true))
      | throw "stale selector"
    let ⟨physical⟩ ← GraphRealization.check input initial final tree
    let ⟨staged⟩ ← SelectorRealization.stage initialized plan covered agree kept tree _ physical.decoded
    exercise staged full proveSchedule (.done (.prim (.bool true))) false 7
    exercise staged full proveSchedule (.done (.prim (.bool false))) false 2
    exercise staged full proveSchedule (.throw (.prim (.str "refused"))) true 7)

public def main (args : List String) : IO Unit := do
  let [root, out] := args | throw (IO.userError "expected fixture and output roots")
  let source ← IO.FS.readFile (System.FilePath.mk root / entry)
  -- The open fixture exercises public resolution and both machine runs.
  -- Local forwarders let the existing direct-call rule prove the transfer
  -- too, while preserving the host requests and the noncontiguous moves.
  suite root out source false
  let forwarded := (source.replace "register(receive)" "save(receive)").replace "decide(grant)" "ask(grant)"
  suite root (System.FilePath.mk out / "forward") (forwarded ++
    "\nfunction save(fn) { return register(fn); }\nfunction ask(n) { return decide(n); }\n") true
