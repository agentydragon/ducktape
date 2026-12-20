module

import EsmSplit.CoreJS.Machine.MachineCallIsolation
import Operations.Callback.Queue
import Operations.Graph.Realization
import Operations.Startup.Transfer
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

/-- The frame itself now rules out a hook that queues a private handle. -/
private def forbiddenHook (k : BindingSpec) (s : State w) : Except String Unit := do
  let allow := CallIsolation.outside 999
  let .isTrue ok := (inferInstance : Decidable (accessOk s [] allow = true)) | throw "unsafe input"
  let .isTrue outside := (inferInstance : Decidable (s.region ≠ 999)) | throw "inside region"
  let ⟨roots⟩ ← CheckpointRoots.check allow s
  let access := accessOk_sound ok
  have active : Runs (fun _ => True) 999 s.region := ⟨outside, trivial⟩
  let bad : Call w := fun _ _ _ => do enqueueJobs [.microtask (.obj ⟨999,0⟩)]; return .undef
  have _unframed : ¬ CallFramed (fun _ => True) 999 (fun _ => False) [] (fun node => allow node) bad := by
    intro framed
    have undef : SafeVal (fun node => allow node) .undef := by simp [SafeVal, Val.nodes]
    have kept := (framed .undef .undef [] undef undef (by simp)).checkpoint s access active roots
    have queued : CheckpointRoots (fun node => allow node)
        {s with jobs := s.jobs ++ [Job.microtask (.obj ⟨999,0⟩)].toArray} := kept
    have leak := queued.queued (.microtask (.obj ⟨999,0⟩)) (by simp) (.obj ⟨999,0⟩)
      (by simp [Job.nodes, Val.nodes])
    exact Bool.noConfusion leak
  let issue := reportedCall bad (fun f => Machine.construct 85 f f) hostCode [] (.handle k.slot) (.prim .undef) []
  match ran : issue s with
  | .ok msg t =>
    let check := CheckpointRoots.check allow (CheckpointRoots.additions s t)
    unless check matches .error "queued job exposes private state" do throw "accepted hidden callback"
  | _ => throw "bad hook did not report"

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
          let ⟨alias⟩ ← IO.ofExcept (CallbackDelivery.aliases k cells)
          let expected : Expect := ⟨CallIsolation.outside 999, "decide", .num 1, [.num 12, .num 123]⟩
          let inspect := fun binding e protocol =>
            @CallbackQueue.check _ _ pair w (inferInstanceAs (DecidableEq Unit)) d 85 count 5
              "register" binding e protocol [(0, "decide")]
          let ⟨(exit, final), all, _⟩ ← IO.ofExcept (inspect k expected replies)
          have _installed := all.installed files.certified pair (List.mem_of_find?_eq_some found) resolved alias
          match decision, exit, final with
          | .accept, .ok () _, .ok () s =>
            let ⟨_⟩ ← IO.ofExcept (CallbackQueue.read cell (.num 123) s)
            unless s.jobs.isEmpty do throw (IO.userError "did not drain")
          | .deny, .throw (.str "denied") _, .throw (.str "denied") s
          | .propagate, .throw (.str "delivery") _, .throw (.str "delivery") s =>
            let ⟨_⟩ ← IO.ofExcept (pending k expected s)
          | _, _, _ => throw (IO.userError "wrong machine result")
          if decision == .deny then
            let acceptOnly : Choices := fun e =>
              if e.operation == "decide" then [.done .null] else replies e
            unless inspect k expected acceptOnly matches .error "host response not admitted" do
              throw (IO.userError "omitted a reachable denial")
          if decision == .accept then
            let .ok () paused := exit
              | throw (IO.userError "missing machine checkpoint")
            IO.ofExcept (forbiddenHook k paused)
            unless inspect k { expected with allow := fun _ => false } replies matches .error "queued job exposes private state" do
              throw (IO.userError "accepted a forbidden queued callback")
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
            let ⟨initial⟩ ← IO.ofExcept (CheckpointRoots.checkSince expected.allow none reported)
            let prior : CheckpointRoots.Prior expected.allow w := some ⟨reported, initial.roots⟩
            unless CheckpointRoots.checkSince expected.allow prior paused matches .error "lost error prefix" do
              throw (IO.userError "lost an earlier report")
            unless CheckpointRoots.checkSince expected.allow prior {reported with jobs := #[]} matches .error "lost queued prefix" do
              throw (IO.userError "lost an earlier job")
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
