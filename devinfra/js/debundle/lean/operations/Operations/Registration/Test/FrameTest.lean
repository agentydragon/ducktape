module

import Operations.Startup.Transfer
import Operations.Graph
import Operations.Graph.Realization
import Operations.Graph.Trace
import Operations.Registration.Controls
import Operations.Registration.Readback
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import Operations.Registration.Fixture
import Operations.Machine.PrivateReset
import Operations.Machine.LocalThrow
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.RegistrationFrame

open EsmSplit.Approaches.Operations.RegistrationFixture

-- No host calls. Moving the flag past a throwing call strands it in the
-- TDZ, but both aliases must still see the write and the exception.
private def localThrow : IO Unit := do
  let p ← splitWriter (
    "export let live = false; export function write(next) { live = next; throw 'failed'; } " ++
    "const flag = true; write(true); export {live as alias};")
  let some m := p.modules.find? (·.name == p.entry) | throw (IO.userError "no entry")
  let [flag, call] := m.body | throw (IO.userError "unexpected entry schedule")
  let q := { p with modules := p.modules.map fun part =>
    if part.name == p.entry then {part with body := [call, flag]} else part }
  let pair ← IO.ofExcept (checkProbePair p q)
  let some unit := (unitsOf pair.before.linked).find? (·.id == flag.1) | throw (IO.userError "missing flag")
  let some hidden := unit.env.vars.lookup "flag" | throw (IO.userError "missing private binding")
  let .isTrue names := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw (IO.userError "entry bindings differ")
  match resolved : EntryExports.resolve p.entry pair.before.linked with
  | .error why => throw (IO.userError why)
  | .ok cells =>
    let some live := cells.lookup "live" | throw (IO.userError "missing live")
    let .isTrue privateCell := (inferInstance : Decidable (hidden ∉ cells.map Prod.snd))
      | throw (IO.userError "flag is exported")
    let machine ← IO.ofExcept (@MachineLocalThrow.check p q pair World.probe (inferInstanceAs (DecidableEq Unit))
      [] 86 call.1 hidden)
    unless machine.err == .str "failed" do throw (IO.userError "caught the wrong writer exception")
    if write : machine.early.cellAt live = some ⟨some (.bool true), true⟩ then
      have relation : ∀ xs, exports World.probe p = some xs → Corresponds xs
          (Machine.runProgram World.probe [] 100 p) (Machine.runProgram World.probe [] 100 q) := by
        intro xs hx
        have rows : exports World.probe p = some cells := by
          unfold exports
          rw [pair.before.equation]
          exact congrArg Except.toOption resolved
        cases hx.symm.trans rows
        rw [machine.programs.1, machine.programs.2]
        refine ⟨[(hidden, .bool true)], ?_, ?_⟩
        · intro row mem
          obtain rfl := List.mem_singleton.mp mem
          exact fun name hit => privateCell (List.mem_map.mpr ⟨(name, hidden), hit, rfl⟩)
        · exact congrArg (Res.throw machine.err) machine.replay
      for name in ["live", "alias"] do
        let .isTrue found := (inferInstance : Decidable ((name, live) ∈ cells))
          | throw (IO.userError "missing source writer alias")
        have source : RegistrationWrite p [] 100 p.entry name live (.bool true) (.error machine.err) machine.early :=
          ⟨⟨pair.before, cells, resolved, found⟩, machine.programs.1, write⟩
        have _transferred := Corresponds.entryWrite (pair.sameExports names) pair.after relation source
        pure ()
      if (@MachineLocalThrow.check p q pair World.probe (inferInstanceAs (DecidableEq Unit)) [] 86 call.1 live).isOk then
        throw (IO.userError "treated a public write as the private flag difference")
    else throw (IO.userError "throwing writer did not update live")
  let failed := atThrow (w := World.probe) hidden (.str "failed")
  unless failed (Machine.runProgram World.probe [] 100 p) == some (some (.bool true)) &&
      failed (Machine.runProgram World.probe [] 100 q) == some none do
    throw (IO.userError "expected different private states")

-- The writer itself can queue work before throwing. A job that retains an
-- ordinary cell remains observable; a captured private flag refuses the cut.
private def queuedLocalThrow (captureFlag : Bool) : IO Unit := do
  let queue := "(async () => { const held = live; await 0; return held; })(); "
  let earlier := if captureFlag then "(async () => { await 0; return flag; })(); " else ""
  let p ← splitWriter ("export let live = false; export function write(next) { live = next; " ++ queue ++
    "throw 'failed'; } " ++ earlier ++ "const flag = true; write(true); export {live as alias};")
  let some m := p.modules.find? (·.name == p.entry) | throw (IO.userError "no entry")
  let call :: flag :: rev := m.body.reverse | throw (IO.userError "missing writer and flag")
  let q := {p with modules := p.modules.map fun part => if part.name == p.entry then
    {part with body := rev.reverse ++ [call, flag]} else part}
  let links ← IO.ofExcept (checkProbePair p q)
  let some unit := (unitsOf links.before.linked).find? (·.id == flag.1) | throw (IO.userError "missing flag")
  let some hidden := unit.env.vars.lookup "flag" | throw (IO.userError "missing private binding")
  let checked := @MachineLocalThrow.check p q links World.probe (inferInstanceAs (DecidableEq Unit)) [] 86 call.1 hidden
  if captureFlag then
    unless checked matches .error "writer exposes private storage on the original throw" do
      throw (IO.userError "accepted a queued closure that captures the private flag")
  else
    let yes ← IO.ofExcept checked
    unless yes.err == .str "failed" && yes.early.jobs.size == 1 && yes.late.jobs.size == 1 do
      throw (IO.userError "lost the job enqueued by the throwing writer")
    -- Copy the actual handler to a private row. With no incoming edge or
    -- handed reference to this copy, only the queued callback makes it live.
    let [.reaction _ _ (some (.obj cb)) _] := yes.late.jobs.toList | throw (IO.userError "missing handler")
    let some handler := yes.late.objAt cb | throw (IO.userError "missing handler object")
    let .ok copy isolated := alloc handler {yes.late with jobs := #[], region := hidden.region}
      | throw (IO.userError "could not allocate private callback")
    unless copy.region == hidden.region && (MachineLocalThrow.envelope? isolated hidden.region yes.err [] []).isSome do
      throw (IO.userError "unqueued private callback should be isolated")
    let queued := {isolated with jobs := #[.microtask (.obj copy)]}
    unless (MachineLocalThrow.envelope? queued hidden.region yes.err [] []).isNone do
      throw (IO.userError "ignored a callback reachable only from the FIFO")
    unless (MachineLocalThrow.envelope? isolated hidden.region (.obj copy) [] []).isNone do
      throw (IO.userError "ignored a private object exposed only by the throw")

-- The Lean host supplies the register binding directly; the Node fixture
-- imports a concrete implementation with a switch for the second reply.
private inductive LayoutCase where
  | ordered
  | literal
  | reset
  deriving BEq

private def stage (layout : LayoutCase) : IO (GraphInput × GraphState) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource (
    (if layout == .literal then "const flag = true; " else "") ++
    "export let live = false; export function write(next) { live = next; return live; } " ++
    "function reader(next) { return write(next); } const saved = register; " ++
    (if layout == .reset then "var flag = undefined; " else "") ++
    "export const result = saved(reader); export const seen = live;"))
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let (writer, callback) := match layout with
    | .ordered => ([0, 1], [2, 3, 4])
    | .literal => ([1, 2], [0, 3, 4, 5])
    | .reset => ([0, 1], [2, 3, 5])
  let moves : List MoveOperation := [
    ⟨entry, "writer.mjs", writer, .declared []⟩,
    ⟨entry, "callback.mjs", callback, .declared ["writer.mjs"]⟩]
  let batch := Operation.batch moves [(entry, ["writer.mjs", "callback.mjs"])]
  let moved ← IO.ofExcept ((initial.apply batch []).mapError (·.reason))
  return (input, moved)

private def checkWrite (state : GraphState) {actual : Except String Program}
    (checked : state.Readback false actual)
    (empty : state.promises = [])
    (pair : CheckedProbePair state.installed state.layout.installed)
    (family? : Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds state.promises)
      state.installed state.layout.installed)))
    (layout : LayoutCase) (fail : Bool) : IO Unit := do
  let world := host fail
  have allowed : HostPromise.Worlds state.promises world := empty.symm ▸ admitted world
  match foundModule : state.before.modules.find? (·.name == state.entry) with
  | none => throw (IO.userError "missing original module")
  | some original =>
    have member := List.mem_of_find?_eq_some foundModule
    match resolved : EntryExports.resolve original.name pair.before.linked with
    | .error why => throw (IO.userError why)
    | .ok cells =>
      let some live := cells.lookup "live" | throw (IO.userError "no live export")
      let .isTrue found := (inferInstance : Decidable (("live", live) ∈ cells))
        | throw (IO.userError "missing public cell")
      let display := state.startupDisplay
      let verify (transfer : ∀ {outcome final},
          RegistrationWrite state.installed display 100 original.name "live" live (.bool true) outcome final →
          RegistrationWrite state.layout.installed display 100 original.name "live" live (.bool true) outcome final) :
          IO Unit := do
        let check (outcome : Except Val Unit) (final : State world)
            (run : Machine.runProgram world display 100 state.installed = (match outcome with
              | .ok () => .ok () final
              | .error err => .throw err final)) : IO Unit := do
          if value : final.cellAt live = some ⟨some (.bool true), true⟩ then
            have _write := transfer (outcome := outcome) (final := final)
              ⟨⟨pair.before, cells, resolved, found⟩, run, value⟩
            pure ()
          else throw (IO.userError "missing live write")
        match run : Machine.runProgram world display 100 state.installed with
        | .ok () final =>
          if fail then throw (IO.userError "expected registration failure")
          check (.ok ()) final run
        | .throw (.str "failed") final =>
          unless fail do throw (IO.userError "unexpected registration failure")
          check (.error (.str "failed")) final run
        | _ => throw (IO.userError "unexpected registration outcome")
      match layout, state.layout.proof with
      | .ordered, .ordered _ | .literal, .behavioral .allOutcomes _ (.machine _)
      | .reset, .behavioral .allOutcomes (.machine _) (.machine _) =>
        let some ⟨family⟩ := family? | throw (IO.userError "missing all-budget write transfer")
        verify (checked.certified.registrationWrite family pair.after member allowed)
      | _, _ => throw (IO.userError "registration did not retain its expected placement proof")

private def corrupt (input : GraphInput) (state : GraphState)
    (printed : EsmSplit.ModuleFiles.Readback) (file : String) (edit : String → String) : IO Unit := do
  let text ← IO.FS.readFile (printed.directory / file)
  let changed := edit text
  if changed == text then throw (IO.userError s!"mutation missed {file}: {text}")
  let parsed ← IO.ofExcept (NativeJs.resolveSource changed)
  let tree := { printed with files := printed.files.insert file parsed.program }
  let wrong := GraphRealization.decode input state tree
  if (ConstructedOutput.checkDecodedOutput wrong state.checked.program).isOk ||
      (state.checkInstallation wrong).isOk then
    throw (IO.userError s!"accepted changed {file}")

-- A real write before the throw cannot move past the call. Keep the
-- same prefix and change only the current value of the reset cell.
private def nontrivialReset {p : Program} (source : CheckedLink p World.probe []) (display : Display) :
    IO Unit := do
  let link := source.forWorld (host true) display
  let rows := unitsOf link.linked
  let [reset, call, _] := rows.drop 4 | throw (IO.userError "unexpected reset suffix")
  let .decl .var x .undef := reset.stmt | throw (IO.userError "missing var reset")
  let some flag := reset.env.vars.lookup x | throw (IO.userError "missing reset binding")
  let .ok () reached := Machine.runUnits 100 (rows.take 4) link.ready
    | throw (IO.userError "registration prefix did not complete")
  let early := [reset, call]
  let late := [call, reset]
  let written := reached.assign flag (.bool true)
  let failed := atThrow (w := host true) flag (.str "failed")
  unless failed (Machine.runUnits 100 early written) == some (some .undef) &&
      failed (Machine.runUnits 100 late written) == some (some (.bool true)) do
    throw (IO.userError "expected the delayed reset to strand the flag on throw")
  if (MachineExchange.checkSchedule? early late 92 written).isSome then
    throw (IO.userError "accepted a nontrivial reset across a throw")

-- The callback writes the reset cell itself. A delayed reset would
-- erase that write on return. A throw skips it and leaves the same job.
private def callbackReset : IO Unit := do
  let p ← exampleSplit ("async function later() { await 0; write(flag); } " ++
    "const pending = later(); var flag = undefined;") "flag = next"
  let probe ← IO.ofExcept (checkLink p)
  for fail in [false, true] do
    let link := probe.forWorld (host fail) []
    let _ :: call :: reset :: earlier := (unitsOf link.linked).reverse
      | throw (IO.userError "missing reset pair")
    let .decl .var x .undef := reset.stmt | throw (IO.userError "missing reset")
    let some flag := reset.env.vars.lookup x | throw (IO.userError "missing flag")
    let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
    let some live := cells.lookup "live" | throw (IO.userError "missing live")
    let .ok () s := Machine.runUnits 100 earlier.reverse link.ready
      | throw (IO.userError "failed to reach reset")
    unless s.jobs.size == 1 && s.cellAt flag == some ⟨some .undef, true⟩ do
      throw (IO.userError "expected one suspended reader and an untouched flag")
    let early := [reset, call]
    let late := [call, reset]
    for fuel in [0, 1, 2, 3] do
      let some ⟨_⟩ := MachineExchange.checkResetCall? fuel s reset call
        | throw (IO.userError "missed matching short budgets")
      for order in [early, late] do
        let .fuel := Machine.runUnits fuel order s | throw (IO.userError "expected exhaustion")
    let .ok () first := Machine.runUnits 4 [reset] s
      | throw (IO.userError "reset failed at its minimum budget")
    unless first.jobs == s.jobs do throw (IO.userError "reset changed pending work")
    let accepts := (MachineExchange.checkSchedule? early late 92 s).isSome
    unless accepts == fail do throw (IO.userError "wrong reset decision after a callback write")
    for (order, expected) in [(early, Val.bool true), (late, Val.undef)] do
      match Machine.runUnits 100 order s with
      | .ok () t =>
        unless !fail && t.jobs == s.jobs && NormalExport.value t flag == some expected do
          throw (IO.userError "unexpected flag after return")
        let .ok () final := Machine.drainJobs 100 100 t
          | throw (IO.userError "pending reader failed")
        unless final.jobs.isEmpty && NormalExport.value final live == some expected do
          throw (IO.userError "reader missed the reset difference")
      | .throw (.str "failed") t =>
        unless fail && t.jobs == s.jobs && NormalExport.value t flag == some (.bool true) do
          throw (IO.userError "lost the pending reader or callback write on throw")
      | _ => throw (IO.userError "unexpected reset outcome")

-- On the same crossed declaration and callback shape, changing the
-- callback to assign the flag distinguishes the two complete programs.
private def capturedReset : IO Unit := do
  let (p, q) ← exchange "var flag = undefined;" "flag = next"
  let pair ← IO.ofExcept (checkProbePair p q)
  let rows := OrderedMachine.active pair.before
  let _ :: call :: reset :: pre := rows.reverse | throw (IO.userError "missing reset and registration")
  let some cell := reset.env.vars.lookup "flag" | throw (IO.userError "missing reset cell")
  if (MachinePrivateReset.pair? pair.before.ready pre.reverse reset call).isSome then
    throw (IO.userError "certified a callback that writes the reset flag")
  let read : Res (host false) Unit → Option Binding := fun
    | .ok () t => t.cellAt cell
    | _ => none
  let .isTrue l := (inferInstance : Decidable (read (Machine.runProgram (host false) [] 100 p) =
      some ⟨some (.bool true), true⟩)) | throw (IO.userError "expected a normal callback write")
  let .isTrue r := (inferInstance : Decidable (read (Machine.runProgram (host false) [] 100 q) =
      some ⟨some .undef, true⟩)) | throw (IO.userError "delayed reset did not erase the callback write")
  have _refuted : ¬ MachineFamily.CheckedFor (HostPromise.Worlds []) p q := by
    intro family
    rw [MachineCheckpoint.transfer (family.before _ (admitted _) [] 100), r] at l
    cases l
  pure ()

private def stagedCrossing (layout : LayoutCase) : IO Unit := do
  let (input, state) ← stage layout
  let .isTrue strength := (inferInstance : Decidable (state.layout.strength = .allOutcomes))
    | throw (IO.userError "the registration layout lost exact placement")
  let .isTrue empty := (inferInstance : Decidable (state.promises = []))
    | throw (IO.userError "unexpected promises")
  let original ← IO.ofExcept state.originalLink
  let pair : CheckedProbePair state.installed state.layout.installed :=
    ⟨original.link, ← IO.ofExcept state.layout.link⟩
  if layout == .reset then nontrivialReset pair.before state.startupDisplay
  let expected ← match layout, unitsOf pair.before.linked with
    | .ordered, rows => pure rows
    | .literal, [flag, live, writer, reader, saved, call, seen] =>
      pure [live, writer, flag, reader, saved, call, seen]
    | .reset, [live, writer, reader, saved, store, call, seen] =>
      pure [live, writer, reader, saved, call, store, seen]
    | _, _ => throw (IO.userError "unexpected source schedule")
  unless (unitsOf pair.after.linked).map LinkedUnit.id == expected.map LinkedUnit.id do
    throw (IO.userError "unexpected registration crossing")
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
      unless printed.files.size == 3 &&
          ["entry.mjs", "writer.mjs", "callback.mjs"].all (fun name => (printed.files.get? name).isSome) do
        throw (IO.userError "missing physical split")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      corrupt input state printed "writer.mjs" fun text =>
        (text.replace "live = next" "live = false").replace "return live" "return next"
      corrupt input state printed "entry.mjs" fun text =>
        text.replace "export {live," "export {seen as live,"
      have allowed : HostPromise.Worlds state.promises (host false) := empty.symm ▸ admitted _
      let completed : PLift (StartupCompletes state.promises state.installed state.startupDisplay
          (host false) referenceFuel) ←
        match run : Machine.runProgram (host false) state.startupDisplay referenceFuel state.installed with
        | .ok () final => pure ⟨⟨allowed, final, run⟩⟩
        | _ => throw (IO.userError "the registration source did not complete normally")
      let ⟨startup⟩ ← IO.ofExcept (checkStartup completed.down ⟨pair, state.layout.proof⟩ strength)
      have checkedFiles := state.readback (placementOnly := false) decoded installed (fun _ => startup)
      let schedule : CheckedSchedule _ _ _ := ⟨pair, state.layout.proof⟩
      let family? := schedule.checkedFor?
      for fail in [false, true] do
        checkWrite state checkedFiles empty pair family? layout fail
        observe state.installed fail
        observe state.layout.installed fail
      pure (.ok ())
    IO.ofExcept result

public def main : IO Unit := do
  registrationControls
  localThrow
  queuedLocalThrow false
  queuedLocalThrow true
  callbackReset
  capturedReset
  stagedCrossing .ordered
  stagedCrossing .reset
  stagedCrossing .literal
