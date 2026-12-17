module

import Operations.StartupTransfer
import Operations.ExchangeCut
import Operations.GraphRealization
import Operations.RegistrationCut
import Operations.RetainedAlias
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations

-- The host supplies the three bindings imported from host.mjs in Node.
private def source :=
  "export const marker = true; let live = false; function setLive(next) { live = next; } " ++
  "function write(next) { setLive(next); if (next) throw 'delivery'; return next; } " ++
  "function receive(next) { return write(next); } " ++
  "begin(); const saved = register; export const result = saved(receive); " ++
  "export const seen = live; confirm(receive); export { live as current };"

private abbrev host (propagate : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun
    | .host "begin" (.prim .undef) [] false, [] => (.done (.prim .undef), ["begin"])
    | .host "register" (.prim .undef) [.handle 0] false, ["begin"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["begin", "register"])
    | .threw (.prim (.str "delivery")), ["begin", "register"] =>
      if propagate then (.throw (.prim (.str "delivery")), ["propagated"])
      else (.done (.prim (.bool true)), ["handled"])
    | .host "confirm" (.prim .undef) [.handle 0] false, ["handled"] =>
      (.done (.prim .undef), ["handled", "confirm"])
    | _, s => (.unknown "unexpected interaction", s)

private def checkDelivery (p : Program) (display : Display) (propagate : Bool) : IO Unit := do
  let w := host propagate
  let some cells := exports w p | throw (IO.userError "missing exports")
  let some live := cells.lookup "current" | throw (IO.userError "missing live alias")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing snapshot")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let expected : Option Val := if propagate then none else some (.bool true)
  let startup := Machine.runProgram w display 100 p
  let endState ← match startup with
    | .ok () t => do
      unless !propagate && t.world.state == ["handled", "confirm"] do
        throw (IO.userError "expected confirmation on the original handle")
      pure t
    | .throw (.str "delivery") t => do
      unless propagate && t.world.state == ["propagated"] do
        throw (IO.userError "propagation did not skip confirmation")
      pure t
    | _ => throw (IO.userError "unexpected startup end")
  unless endState.cellAt result == some ⟨expected, false⟩ &&
      endState.cellAt seen == some ⟨expected, false⟩ do
    throw (IO.userError "incorrect registration suffix")
  let later := RetainedAlias.afterStartup startup (Machine.call 100) 0 live
  match later [.bool true] with
  | some (.ok (.bool true, .error (.str "delivery"), .bool true) t) =>
    unless t.cellAt seen == endState.cellAt seen do throw (IO.userError "throw changed snapshot")
  | _ => throw (IO.userError "lost throwing delivery")
  match later [.bool false] with
  | some (.ok (.bool true, .ok (.bool false), .bool false) t) =>
    unless t.cellAt seen == endState.cellAt seen do throw (IO.userError "snapshot changed")
  | _ => throw (IO.userError "lost write or retained delivery")

private inductive Layout (state : GraphState) where
  | ordered (proof : OrderedLinks state.installed state.layout.installed)
  | exchanged (proof : ExchangeCut.Checked state.installed state.layout.installed)

private def checkCut (state : GraphState) (layout : Layout state)
    {actual : Except String Program} (checked : state.Readback false actual) (propagate : Bool) : IO Unit := do
  let display := state.startupDisplay
  let reached ← reachRegistration state.installed (w := host propagate) (display := display)
  unless reached.atCall.world.state == ["begin"] do throw (IO.userError "lost prefix")
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  match found : state.before.modules.find? (·.name == state.entry) with
  | none => throw (IO.userError "missing entry")
  | some original =>
    match resolved : EntryExports.resolve original.name pair.before.linked with
    | .error why => throw (IO.userError why)
    | .ok cells =>
      let some live := cells.lookup "current" | throw (IO.userError "missing alias")
      let .isTrue binding := (inferInstance : Decidable (("current", live) ∈ cells))
        | throw (IO.userError "incorrect alias")
      let some count := (OrderedMachine.active pair.before).findIdx? (fun u =>
          u.stmt matches .decl .const _ (.call (.var _) [.var _]))
        | throw (IO.userError "no retained registration")
      let ⟨cut, left, right⟩ ← IO.ofExcept (MachineDirectCall.shared pair (host propagate) display 85 count)
      let ⟨_, _, transfer⟩ ← IO.ofExcept (MachineDirectCall.checkRetained left right "register")
      unless cut.atCall.world.state == ["begin"] && transfer.slot == 0 do
        throw (IO.userError "wrong machine registration prefix or slot")
      let _machine := RetainedAlias.ofMachineReplies checked.certified pair
        (List.mem_of_find?_eq_some found) resolved binding transfer
      let .error "missing result cell or incomplete prefix" :=
          MachineDirectCall.locate (pair.before.forWorld World.probe display) 85 count
        | throw (IO.userError "expected the machine to stop before registration")
      match layout with
      | .ordered ordered =>
        let _all := RetainedAlias.transfer checked.certified ordered pair
          (List.mem_of_find?_eq_some found) resolved binding reached.hit reached.callee
          reached.argument reached.route reached.allocated
        pure ()
      | .exchanged proof =>
        if outside : reached.site.id ∉ proof.left.map LinkedUnit.id then
          let replies := proof.replies checked.certified outside reached.hit reached.callee
            reached.argument reached.route reached.allocated
          let _all := RetainedAlias.ofReplies checked.certified pair
            (List.mem_of_find?_eq_some found) resolved binding replies
          pure ()
        else throw (IO.userError "registration inside exchanged prefix")
      checkDelivery state.installed display propagate
      checkDelivery state.layout.installed display propagate

-- All edits preserve the thrown delivery. The last two preserve the
-- startup observations but lose the later false write.
private def rejectEdits (input : GraphInput) (state : GraphState)
    (printed : EsmSplit.ModuleFiles.Readback) : IO Unit := do
  let file := "writer.mjs"
  let text ← IO.FS.readFile (printed.directory / file)
  for replacement in ["", "setLive(true);", "if (next) setLive(next);"] do
    let changed := text.replace "setLive(next);" replacement
    if changed == text then throw (IO.userError s!"missing writer call: {text}")
    let parsed ← IO.ofExcept (NativeJs.resolveSource changed)
    let tree := { printed with files := printed.files.insert file parsed.program }
    let wrong := GraphRealization.decode input state tree
    if (ConstructedOutput.checkDecodedOutput wrong state.checked.program).isOk ||
        (state.checkInstallation wrong).isOk then
      throw (IO.userError s!"accepted writer edit: {replacement}")

-- The probe declines the first effect. A matching stop on both sides
-- must not be mistaken for reaching the later registration.
private def checkStopped (p : Program) (display : Display) : IO Unit := do
  let .unknown reason _ := Machine.runProgram World.probe display 100 p
    | throw (IO.userError "expected an unanswered earlier effect")
  unless (toString reason).contains "begin" do throw (IO.userError s!"wrong stop: {reason}")
  let refused ← try
    let _ ← reachRegistration p (w := World.probe) (display := display)
    pure false
  catch err =>
    pure (err.toString.contains "a unit before register(callback) did not complete")
  unless refused do throw (IO.userError "expected a pre-registration stop")

private def emit (input : GraphInput) (state : GraphState)
    (layout : Layout state) : IO Unit := do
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

      unless printed.files.size == 4 && (printed.files.get? "detached.mjs").isNone do
        throw (IO.userError "incorrect retained output")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      rejectEdits input state printed
      have allowed : HostPromise.Worlds state.promises (host false) := by
        rw [empty]
        simp [HostPromise.Worlds]
      let ⟨startup⟩ ← IO.ofExcept (checkWorldStartup state.installed state.layout.installed state.startupDisplay allowed)
      have files := state.readback (placementOnly := false) decoded installed (fun _ => startup)
      checkCut state layout files false
      checkCut state layout files true
      checkStopped state.installed state.startupDisplay
      checkStopped state.layout.installed state.startupDisplay
      pure (.ok ())
    IO.ofExcept result

private def exercise (exchange : Bool) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  -- Leaving marker at the entry exchanges the first two initializers.
  let cell := if exchange then [1, 2] else [0, 1, 2]
  let batch : Operation := .batch [
    ⟨entry, "cell.mjs", cell, .exact []⟩,
    ⟨entry, "writer.mjs", [3], .exact ["cell.mjs"]⟩,
    ⟨entry, "callback.mjs", [4], .exact ["writer.mjs"]⟩] []
  let detach : Operation := .move ⟨"cell.mjs", "detached.mjs", [2], .exact ["cell.mjs"]⟩
  let rename : Operation := .rename ⟨"callback.mjs", "receive", "deliver"⟩
  let ops := [batch, detach, rename]
  match run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops with
  | ((state, levels), refused) =>
    unless acceptedNumbers ops.length refused == [1, 3] && levels.size == 2 &&
        state.startupDisplay.any (fun (_, name) => name == "deliver") do
      throw (IO.userError s!"expected only setter detachment refused: {refused}")
    if exchange then
      let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
      let proof ← IO.ofExcept (ExchangeCut.check pair 2)
      emit input state (.exchanged proof)
    else if ordered : (state.layout.proof matches .ordered _) = true then
      have baseline := GraphState.applyKeepGoing_baseline run
      have links := GraphState.applyKeepGoing_orderedLinks run ordered
      emit input state (.ordered (Eq.mp (congrArg (fun p => OrderedLinks p state.layout.installed) baseline.symm) links))
    else throw (IO.userError "lost ordered schedule")


public def main : IO Unit := do
  exercise false
  exercise true
