module

import Operations.Decision.Sequence
import Operations.Machine.Family
import Operations.Schedule
import Operations.Selector.Bindings
import Operations.Selector.Spec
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

private def exercise {initial existing input sources}
    {run : Selection initial existing} {scan enabled} {plan : Plan run scan enabled}
    {tree actual output}
    (files : Installed (input := input) sources run plan tree actual output)
    (family : MachineFamily.Checked initial.installed plan.names.state.layout.installed)
    (answer : Request) (refused : Bool) (expected : Float) :
    Except String Unit := do
  let d := plan.names.state.startupDisplay
  let w := host answer
  let [⟨original, member⟩] := initial.before.modules.attach | throw "expected one original"
  let l := (← checkLink initial.installed).forWorld w d
  let out := (← checkLink output).forWorld w d
  let ⟨ids, names⟩ ← SelectorBindings.resolve l original.name "current" "send"
  let ⟨published, resolved⟩ ← SelectorBindings.resolve out original.name "current" "send"
  if (SelectorBindings.resolve out original.name "current" "deliver").isOk then
    throw "the printed local name leaked into the public namespace"
  let error := if refused then some (Val.str "refused") else none
  let sourceExit ← MachineCheckpoint.select (beforeJobs w d 256 initial.installed) error
  let s := sourceExit.paused
  let [.value _, _, .host "register" _ [.handle slot] _] := s.world.state | throw "bad registration"
  let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := s.jobs.toList | throw "missing await"
  let some (.awaitContinuation _ _ false) := (s.objAt handler).bind Obj.code | throw "wrong job"
  let v ← SelectorBindings.inspect s d ids "live" slot
  have _identity : ids = published := (linked files l out member names).unique resolved
  let [source] := sources.attach | throw "expected one selector source"
  let some pin := (SelectorResolution.pins source.val.modules).attach.find? (·.val.binding == "receive")
    | throw "missing callback pin"
  let [values, cell] := run.moves.attach | throw "expected both owners"
  let ⟨_name⟩ ← checkPin files.staged files.full v source pin cell
  if (checkPin files.staged files.full v source pin values).isOk then throw "accepted wrong callback owner"
  have same := family.before w d 256
  have _proof := SelectorBindings.checkpoint files l out member names same sourceExit v
  unless published == ids && v.value == .num expected do throw "changed export"
  let .ok (.str "deliver") _ := getProp (Machine.call 20) (.obj v.callback) (.str "name") s
    | throw "missing accepted name"
  if (SelectorBindings.inspect s d ⟨ids.current, ids.send⟩ "live" slot).isOk then throw "accepted swapped cells"
  if (SelectorBindings.inspect s [] ids "live" slot).isOk then throw "accepted stale display"
  if (SelectorBindings.inspect s d ids "live" (slot + 1)).isOk then throw "accepted missing handle"
  -- Both handles read the same callback, but handing it back selects the first.
  let duplicate := {s with world := {s.world with handed := s.world.handed.push v.callback}}
  if (SelectorBindings.inspect duplicate d ids "live" s.world.handed.size).isOk then
    throw "accepted a handle with the wrong reverse lookup"
  -- A private mutable slot can have the same value without being the writer's capture.
  let .ok copy copied := newCell ⟨some v.value, true⟩ s | throw "failed to allocate a decoy"
  if (SelectorBindings.inspect copied d {ids with current := copy} "live" slot).isOk then
    throw "accepted a different cell with the same value"
  -- Refusal returns the undrained state. Only a separate host checkpoint
  -- may report then. The normal path drains as part of runProgram.
  let ending := (← MachineCheckpoint.select (Machine.runProgram w d 256 output) error).paused
  let final ← if refused then do
      unless ending.jobs.size == 1 do throw "premature drain"
      let .ok () t := Machine.drainJobs 256 256 ending | throw "host checkpoint failed"
      pure t
    else pure ending
  let [.host "report" _ [.prim (.num n)] _, _, _, _] := final.world.state | throw "missing report"
  let after ← SelectorBindings.inspect final d published "live" slot
  unless final.jobs.isEmpty && n == expected && after.value == .num n && after.callback == v.callback do
    throw "changed callback, live cell or report"
  if (MachineCheckpoint.select (beforeJobs w d 0 initial.installed) none).isOk then
    throw "accepted fuel stop"
  let diagnostic := Val.error .reference "unbound"
  if (MachineCheckpoint.select (.throw diagnostic s) (some diagnostic)).isOk then
    throw "accepted engine diagnostic"
  if refused && (MachineCheckpoint.select (beforeJobs w d 256 initial.installed) (some (.str "other"))).isOk then
    throw "accepted wrong exception"
  if (MachineCheckpoint.select (beforeJobs (host (.unknown "no answer")) d 256 initial.installed) none).isOk then
    throw "accepted unknown answer"

private def suite (root out : System.FilePath) (source : String) (direct : Bool) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let .isTrue full := (inferInstance : Decidable (input.standIns = [])) | throw (IO.userError "partial input")
  let path := root / "modules" / "input"
  let values ← AuthoredSpec.readModule (path / "values.yaml")
  let cell ← AuthoredSpec.readModule (path / "cell.yaml")
  let modules : Array SelectorCandidates.ModuleSpec :=
    #[{ path := "values", spec := values }, { path := "cell", spec := cell }]
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)
  let (placement, receipt) ← IO.ofExcept ((SelectorOutput.resolveChunkWithDiagnostics
    { chunk := "main", program := parsed.program, modules, importOrder := modules.map (·.path),
      chunkImports := some #[.module "values", .module "cell"],
      sourceSha256 := some digest }).mapError (·.reason))
  let chunk : ChunkPlacement := { chunk := "main", file := entry, placement }
  let chosen ← IO.ofExcept (SelectorResolution.certify input modules chunk receipt)
  let steps ← IO.ofExcept (Resolved.steps input [chunk] [])
  let ⟨initial, initialized⟩ ← IO.ofExcept (DisplayMove.result (GraphState.init [] entry input))
  let (run, _) ← IO.ofExcept ((execute initial [] steps).mapError (·.refusal.reason))
  unless run.moves.map (·.operation.units) == [[0, 2], [1, 3]] do throw (IO.userError "wrong owner groups")
  let plan ← IO.ofExcept ((planEdits run facts true).mapError (·.2.reason))
  let [edit] := plan.names.kept.toList | throw (IO.userError "wrong rename batch")
  -- A valid callback rename precedes two competing claims. The first
  -- collision must reject the entire batch, including the valid prefix.
  let claim (binding : String) : Resolved.Rename :=
    { edit with owner := "values", operation := { edit.operation with module := "main/values.mjs", binding, to := "number" } }
  let batch := [edit, claim "grant", claim "deny"]
  let .error (2, why) := applyEdits (unchanged run.state facts (renameClaims batch)) batch
    | throw (IO.userError "expected collision at the second rename")
  let .duplicateName := why.category | throw (IO.userError why.reason)
  unless edit.operation.binding == "receive" && edit.operation.to == "deliver" do
    throw (IO.userError "wrong callback rename")
  let final := plan.names.state
  let parts ← final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  IO.ofExcept (← certifyOutput parts (out / "emitted") (out / "work") fun tree => pure do
    let ⟨covered⟩ ← SelectorCoverage.check [chosen] run
    let ⟨agree⟩ ← SelectorReadback.check [chosen.chunk] run.moves (operations run.steps.toList) final
    let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained [chosen] run.moves = true))
      | throw "stale selector"
    let ⟨physical⟩ ← GraphRealization.check input initial final tree
    let ⟨staged⟩ ← SelectorRealization.stage initialized plan covered agree kept tree _ physical.decoded (fun _ => pure ⟨physical⟩)
    let family ← MachineFamily.check initial.installed final.layout.installed
    let ⟨output, read⟩ ← DisplayMove.result (reinstall (GraphRealization.decode input final tree) final.templates)
    have files : Installed [chosen] run
        plan tree _ output := ⟨staged, full, read⟩
    if direct then
      let ⟨_all⟩ ← DecisionSequence.check files family
      pure ()
    exercise files family (.done (.prim (.bool true))) false 7
    exercise files family (.done (.prim (.bool false))) false 2
    exercise files family (.throw (.prim (.str "refused"))) true 7)

public def main (args : List String) : IO Unit := do
  let [root, out] := args | throw (IO.userError "expected fixture and output roots")
  let source ← IO.FS.readFile (System.FilePath.mk root / entry)
  -- Check both schedules. Only the original has direct host call sites.
  suite root out source true
  let forwarded := (source.replace "register(receive)" "save(receive)").replace "decide(grant)" "ask(grant)"
  suite root (System.FilePath.mk out / "forward") (forwarded ++
    "\nfunction save(fn) { return register(fn); }\nfunction ask(n) { return decide(n); }\n") false
