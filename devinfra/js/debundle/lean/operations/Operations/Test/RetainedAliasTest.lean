module

import Operations.Startup.Transfer
import Operations.Machine.Exchange
import Operations.Graph.Realization
import Operations.RetainedDelivery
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

-- Observe the two independent calls from the exact exit certified for both layouts.
private def checkDelivery {p q : Program} {propagate : Bool} {left right : Res (host propagate) Unit}
    {owner : String} {slot : Nat} {live : Addr} {exit : Except Val Unit} {final : State (host propagate)}
    (source : RetainedAlias.Continues p left slot owner "current" live exit final)
    (target : RetainedAlias.Continues q right slot owner "current" live exit final)
    (callback seen result : Addr) : IO Unit := do
  let expected : Option Val := if propagate then none else some (.bool true)
  let events := if propagate then ["propagated"] else ["handled", "confirm"]
  unless final.world.state == events && final.world.handed[slot]? == some callback do
    throw (IO.userError "wrong final host state or retained callback")
  unless final.cellAt result == some ⟨expected, false⟩ && final.cellAt seen == some ⟨expected, false⟩ do
    throw (IO.userError "incorrect registration suffix")
  let later (args : List Val) := RetainedAlias.deliver (Machine.call 100) slot live args final
  let observed (args : List Val) : { r : Res (host propagate) (Val × Except Val Val × Val) //
      RetainedAlias.afterStartup left (Machine.call 100) slot live args = some r ∧
      RetainedAlias.afterStartup right (Machine.call 100) slot live args = some r } :=
    ⟨later args, source.2.2 100 args, target.2.2 100 args⟩
  match (observed [.bool true]).val with
  | .ok (.bool true, .error (.str "delivery"), .bool true) t =>
    unless t.cellAt seen == final.cellAt seen do throw (IO.userError "throw changed snapshot")
  | _ => throw (IO.userError "lost throwing delivery")
  match (observed [.bool false]).val with
  | .ok (.bool true, .ok (.bool false), .bool false) t =>
    unless t.cellAt seen == final.cellAt seen do throw (IO.userError "snapshot changed")
  | _ => throw (IO.userError "lost write or retained delivery")

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

-- The exchanged layout must swap exactly the first two initializers.
-- In both layouts check the rest through the registration, including begin().
private def registration {p q : Program} (pair : CheckedProbePair p q) (exchange : Bool) :
    IO { count : Nat // MachineExchange.EqualRuns ((OrderedMachine.active pair.before).take count)
      ((OrderedMachine.active pair.after).take count) } := do
  let before := OrderedMachine.active pair.before
  let after := OrderedMachine.active pair.after
  let some count := before.findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call (.var _) [.var _]))
    | throw (IO.userError "no retained registration")
  let some site := before[count]? | throw (IO.userError "missing call site")
  let swaps := if exchange then [0] else []
  unless ExchangeScript.scriptFor before after == some swaps do
    throw (IO.userError "unexpected initializer order")
  let width := if exchange then 2 else 0
  if count < width || (before.take width).any (·.id == site.id) then
    throw (IO.userError "registration inside exchanged prefix")
  let _ ← IO.ofExcept (MachineExchange.checkOrdered (before.drop width) (after.drop width))
  let some ⟨same⟩ := MachineExchange.checkStatic? (before.take count) (after.take count) (some swaps)
    | throw (IO.userError "unproved registration prefix")
  return ⟨count, same⟩

private def checkCut (state : GraphState) (exchange : Bool)
    {actual : Except String Program} (checked : state.Readback false actual) (propagate : Bool) : IO Unit := do
  let display := state.startupDisplay
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let ⟨count, same⟩ ← registration pair exchange
  let .error "incomplete machine prefix" := MachineDirectCall.sharedAfter pair World.probe display 85 count same
    | throw (IO.userError "matching stops supplied a registration")
  match found : state.before.modules.find? (·.name == state.entry) with
  | none => throw (IO.userError "missing entry")
  | some original =>
    match resolved : EntryExports.resolve original.name pair.before.linked with
    | .error why => throw (IO.userError why)
    | .ok cells =>
      let some live := cells.lookup "current" | throw (IO.userError "missing alias")
      let some seen := cells.lookup "seen" | throw (IO.userError "missing snapshot")
      let some result := cells.lookup "result" | throw (IO.userError "missing result")
      let published ← IO.ofExcept (EntryExports.resolve original.name pair.after.linked)
      unless published.lookup "seen" == some seen && published.lookup "result" == some result do
        throw (IO.userError "changed registration suffix bindings")
      let .isTrue binding := (inferInstance : Decidable (("current", live) ∈ cells))
        | throw (IO.userError "incorrect alias")
      let ⟨cut, left, right⟩ ← IO.ofExcept
        (MachineDirectCall.sharedAfter pair (host propagate) display 85 count same)
      let ⟨a, o, transfer⟩ ← IO.ofExcept (MachineDirectCall.checkRetained left right "register")
      unless cut.atCall.world.state == ["begin"] && transfer.slot == 0 do
        throw (IO.userError "wrong machine registration prefix or slot")
      have both := RetainedAlias.ofMachineReplies checked.certified pair
        (List.mem_of_find?_eq_some found) resolved binding transfer
      let initial := Told.host "register" (.prim .undef) [.handle transfer.slot] false
      let key : CallbackDelivery.BindingSpec := ⟨a, transfer.slot, "live", live, "current", "current"⟩
      let delivery ← IO.ofExcept
        (CallbackDelivery.deliverFor machineRequest key o 88 initial transfer.handed transfer.held)
      unless (delivery.event matches .threw (.prim (.str "delivery"))) && delivery.value == .bool true do
        throw (IO.userError "the reentrant throw lost its live write")
      match answer : talk delivery.event delivery.after with
      | .ok (.done (.prim (.bool true))) next =>
        if propagate then throw (IO.userError "unexpected handled reply")
        have reply : MachineReply transfer.slot 89 initial transfer.handed (.ok (.bool true)) next :=
          delivery.prepend (.done answer rfl)
        let .isTrue distinct := (inferInstance : Decidable (live ≠ cut.result))
          | throw (IO.userError "the live export aliases the registration result")
        have _preserved := (both.1 _ _ reply).1 distinct
        match ran : MachineSites.checkpoint 100 (Machine.runUnits 100 cut.rest (cut.after (.bool true) next)) with
        | .ok () final =>
          have done := (both.1 _ _ reply).2 (.ok ()) final ran
          checkDelivery done.1 done.2 a seen result
        | _ => throw (IO.userError "the handled reply did not finish confirmation")
      | .ok (.throw (.prim (.str "delivery"))) next =>
        unless propagate do throw (IO.userError "unexpected propagated reply")
        have reply : MachineReply transfer.slot 89 initial transfer.handed (.error (.str "delivery")) next :=
          delivery.prepend (.threw answer rfl)
        have done := both.2 _ _ reply
        checkDelivery done.1 done.2 a seen result
      | _ => throw (IO.userError "unexpected reply to the reentrant throw")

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
  let link ← IO.ofExcept (checkLink p)
  let some count := (OrderedMachine.active link).findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call (.var _) [.var _]))
    | throw (IO.userError "missing registration after begin")
  let .error "missing result cell or incomplete prefix" :=
      MachineDirectCall.locate (link.forWorld World.probe display) 85 count
    | throw (IO.userError "expected a pre-registration stop")

private def emit (input : GraphInput) (state : GraphState)
    (exchange : Bool) : IO Unit := do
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
      checkCut state exchange files false
      checkCut state exchange files true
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
    ⟨entry, "cell.mjs", cell, .declared []⟩,
    ⟨entry, "writer.mjs", [3], .declared ["cell.mjs"]⟩,
    ⟨entry, "callback.mjs", [4], .declared ["writer.mjs"]⟩] [(entry, ["cell.mjs", "callback.mjs"])]
  let detach : Operation := .move ⟨"cell.mjs", "detached.mjs", [2], .exact ["cell.mjs"]⟩
  let rename : Operation := .rename ⟨"callback.mjs", "receive", "deliver"⟩
  let ops := [batch, detach, rename]
  match run : applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (graph, #[]) ops with
  | ((state, levels), refused) =>
    unless acceptedNumbers ops.length refused == [1, 3] && levels.size == 2 &&
        state.startupDisplay.any (fun (_, name) => name == "deliver") do
      throw (IO.userError s!"expected only setter detachment refused: {refused}")
    if exchange then
      if state.layout.proof matches .ordered _ then throw (IO.userError "lost exchanged schedule")
    else if ordered : (state.layout.proof matches .ordered _) = true then
      have _links := GraphState.applyKeepGoing_orderedLinks run ordered
      pure ()
    else throw (IO.userError "lost ordered schedule")
    emit input state exchange


public def main : IO Unit := do
  exercise false
  exercise true
