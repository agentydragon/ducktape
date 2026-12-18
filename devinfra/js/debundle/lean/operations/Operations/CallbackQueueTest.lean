module

import EsmSplit.CoreJS.MachineCallIsolation
import Operations.CallbackQueue
import Operations.GraphRealization
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open CallbackDelivery CallbackSimulation CallbackQueue

private inductive Decision where
  | accept | deny | propagate
  deriving BEq

private abbrev host (decision : Decision) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun msg s =>
    match msg with
    | .host "register" (.prim .undef) [.handle 0] false =>
      (.call (.handle 0) (.prim .undef) [.prim (.num 1)], s)
    | .host "queueMicrotask" (.prim .undef) [job] false => (.enqueueMicrotask job, s)
    | .value (.prim .undef) => (.done (.prim .undef), s)
    | .threw (.prim (.str "delivery")) =>
      if decision == .propagate then (.throw (.prim (.str "delivery")), s)
      else (.done (.prim .null), s)
    | .host "decide" (.prim .undef) [.handle 0] false =>
      if decision == .deny then (.throw (.prim (.str "denied")), s)
      else (.done (.prim .null), s)
    | _ => (.unknown "unexpected request", s)

private def replies : Choices := fun e =>
  match e.message, e.value with
  | .host "register" .., .num 0 => [.call .undef [.num 1]]
  | .threw (.prim (.str "delivery")), .num 1 => [.raise (.str "delivery"), .done .null]
  | .host "decide" .., .num 1 => [.raise (.str "denied"), .done .null]
  | _, _ => []

private def stage (text : String) (world : World)
    (inspect : (state : GraphState) → {actual : Except String Program} →
      state.Readback false actual → CheckedProbePair state.installed state.layout.installed → IO Unit)
    (units : List Nat := [1, 2]) : IO Unit := do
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
      let (pair, ⟨startup⟩) ← IO.ofExcept (state.checkSavedStartup allowed strength)
      have files := state.readback (placementOnly := false) decoded installed (fun _ => startup)
      inspect state files pair
      pure (.ok ())
    IO.ofExcept result

/-- Exercise the real callback turn, then substitute a framed hook that
returns normally after enqueueing a callback outside the allowed region. -/
private def callbackRoots (k : BindingSpec) (a : Pending w n) : IO Unit := do
  let fuel+1 := a.remaining | throw (IO.userError "missing callback budget")
  let .isTrue ticks := (inferInstance : Decidable (a.remaining = fuel+1)) | throw (IO.userError "wrong budget")
  let allow := CallIsolation.outside 999
  let .isTrue ok := (inferInstance : Decidable (accessOk a.state [] allow = true)) | throw (IO.userError "unsafe input")
  let .isTrue outside := (inferInstance : Decidable (a.state.region ≠ 999)) | throw (IO.userError "inside region")
  let ⟨roots⟩ ← IO.ofExcept (CheckpointRoots.check allow a.state)
  let access := accessOk_sound ok
  have active : Runs (fun _ => True) 999 a.state.region := ⟨outside, trivial⟩
  have frame : CallFramed (fun _ => True) 999 (fun _ => False) [] (fun node => allow node)
      (Machine.call (W := w) fuel) := by
    simpa only [allow, Machine.outside_iff] using (Machine.outsideRowFrames w (r := 999) (by decide) fuel).calls [] (by simp)
  let ⟨next, _, _⟩ ← IO.ofExcept (checkCallResponse allow k a .undef [.num 1] ticks frame access active roots)
  unless (next.msg matches .threw (.prim (.str "delivery"))) && next.state.jobs.size == a.state.jobs.size + 2 do
    throw (IO.userError "lost effects of the caught callback")
  let bad : Call w := fun _ _ _ => do enqueueJobs [.microtask (.obj ⟨999,0⟩)]; return .undef
  have badFrame : CallFramed (fun _ => True) 999 (fun _ => False) [] (fun node => allow node) bad := by
    intro _ _ _ _ _ _
    exact (reachFrame_enqueueJobs _).bind fun _ _ => reachFrame_pure _ _ _ _ _ (fun _ h => by cases h)
  let issue := perform bad (fun f => Machine.construct fuel f f) hostCode [] (.call (.handle k.slot) (.prim .undef) [])
  let check := CheckpointRoots.checkCall allow badFrame access active roots (issue a.state) (show issue a.state = _ from rfl)
  unless check matches .error "queued job exposes private state" do throw (IO.userError "accepted hidden callback")

public def main : IO Unit := do
  let text := "export const marker = true; export let live = 0; export let twin = 0; " ++
    "function receive(v) { live = v; queueMicrotask(() => { live = live * 10 + 2; }); " ++
    "queueMicrotask(() => { live = live * 10 + 3; }); throw 'delivery'; } " ++
    "const saved = register; const later = decide; export const result = saved(receive); " ++
    "export const answer = later(receive); export { live as current };"
  stage text (host .accept) (units := [1, 2, 3]) fun state _ files pair => do
    let d := state.startupDisplay
    match found : state.before.modules.find? (·.name == state.entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name pair.before.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let some cell := cells.lookup "live" | throw (IO.userError "missing live export")
        for decision in [Decision.accept, .deny, .propagate] do
          let w := host decision
          -- Registration and decision are the last two active declarations.
          let count := (OrderedMachine.active pair.before).length - 2
          let ⟨site, _⟩ ← IO.ofExcept (MachineDirectCall.locate (pair.before.forWorld w d) 85 count)
          let .obj address := site.argument | throw (IO.userError "missing callback")
          let k : BindingSpec := ⟨address, 0, "live", cell, "live", "current"⟩
          let ⟨_, turn, _, _⟩ ← IO.ofExcept (CallbackSimulation.root pair w d 85 count "register" k [(0, "decide")])
          let .ask registration := turn | throw (IO.userError "registration never reached callback")
          callbackRoots k registration
          let ⟨alias⟩ ← IO.ofExcept (CallbackDelivery.aliases k cells)
          let expected : Expect := ⟨"decide", .num 1, [.num 12, .num 123]⟩
          let inspect := fun binding e protocol =>
            @CallbackQueue.check _ _ pair w (inferInstanceAs (DecidableEq Unit)) d 85 count 5
              "register" binding e protocol [(0, "decide")]
          let ⟨exit, all, _⟩ ← IO.ofExcept (inspect k expected replies)
          have _installed := all.installed files.certified pair (List.mem_of_find?_eq_some found) resolved alias
          match decision, exit with
          | .accept, .ok () paused =>
            let .ok () s := Machine.drainJobs 100 100 paused | throw (IO.userError "did not finish drain")
            let ⟨_⟩ ← IO.ofExcept (CallbackQueue.read cell (.num 123) s)
            unless s.jobs.isEmpty do throw (IO.userError "did not drain")
          | .deny, .throw (.str "denied") s | .propagate, .throw (.str "delivery") s =>
            let ⟨_⟩ ← IO.ofExcept (pending k expected s)
          | _, _ => throw (IO.userError "wrong machine result")
          if decision == .deny then
            let acceptOnly : Choices := fun e =>
              if e.operation == "decide" then [.done .null] else replies e
            unless inspect k expected acceptOnly matches .error "host response not admitted" do
              throw (IO.userError "omitted a reachable denial")
          if decision == .accept then
            let .ok () paused := exit
              | throw (IO.userError "missing machine checkpoint")
            let some originalCallback := site.atCall.objAt address
              | throw (IO.userError "missing registration closure")
            let ⟨value, _⟩ ← IO.ofExcept (k.retainedValue originalCallback paused)
            unless value == .num 1 do throw (IO.userError "lost the callback write before draining")
            let lost := { paused with world := { paused.world with handed := #[] } }
            unless k.retainedValue originalCallback lost matches .error "lost callback slot" do
              throw (IO.userError "restored a dropped callback handle")
            unless CallbackQueue.drain 1 k expected.writes paused matches .error "exhausted job budget" do
              throw (IO.userError "accepted exhausted FIFO")
            -- A previous callback error survives both successful writes.
            let reported := { paused with microtaskErrors := #[.str "earlier"] }
            unless CallbackQueue.drain 100 k expected.writes reported matches .error "callback error" do
              throw (IO.userError "accepted an empty FIFO with an earlier error")
            let .unknown _ stopped := Machine.drainJobs 100 2 reported
              | throw (IO.userError "the checkpoint lost the callback error")
            let ⟨_⟩ ← IO.ofExcept (CallbackQueue.read cell (.num 123) stopped)
            unless stopped.jobs.isEmpty && stopped.microtaskErrors == #[.str "earlier"] do
              throw (IO.userError "the error interrupted dispatch or changed at the checkpoint")
            unless inspect { k with lexical := "twin" } expected replies matches .error "different captured binding" do
              throw (IO.userError "accepted a lost capture")
            let missing : Choices := fun e => if e.operation == "decide" then [] else replies e
            unless inspect k expected missing matches .error "missing response" do
              throw (IO.userError "accepted a missing decision")
          -- Even when this host throws, the admitted recovery must drain in FIFO order.
          unless inspect k { expected with writes := [.num 13, .num 132] } replies matches .error "different live write" do
            throw (IO.userError "accepted reversed writes")
