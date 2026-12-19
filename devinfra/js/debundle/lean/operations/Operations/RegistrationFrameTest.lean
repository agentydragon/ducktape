module

import Operations.StartupTransfer
import Operations.Graph
import Operations.GraphRealization
import Operations.GraphTrace
import Operations.RegistrationReadback
import EsmSplit.CoreJS.AppendExchangeReplay
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import Operations.NormalExport
import Operations.RegistrationFrame
import Operations.MachineLocalThrow
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.RegistrationFrame

private abbrev host (fail : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, s =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], s ++ ["register"])
    | .value (.prim (.bool true)), s =>
      if fail then (.throw (.prim (.str "failed")), s ++ ["throw"])
      else (.done (.prim (.bool true)), s ++ ["return"])
    | .threw _, s => (.done (.prim (.bool false)), s ++ ["callback threw"])
    | _, s => (.unknown "unexpected reply", s)

-- Preserve decoder-assigned unit identities when exchanging the two declarations.
private def splitWriter (source : String) : IO Program := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "main.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move : MoveOperation := ⟨file.name, "writer.mjs", [0, 1], .declared []⟩
  let split ← IO.ofExcept ((graph.apply (.batch [move] [(file.name, ["writer.mjs"])]) []).mapError (·.reason))
  return split.layout.installed

private def exampleSplit (decl rhs : String) : IO Program :=
  splitWriter (
    "export let live = false; export function write(next) { live = next; return live; } " ++
    "function reader(next) { return write(" ++ rhs ++ "); } " ++
    "const saved = register; " ++ decl ++ " export const result = saved(reader); " ++
    "export const seen = live; export {live as alias};")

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

private def exchange (decl rhs : String) : IO (Program × Program) := do
  let p ← exampleSplit decl rhs
  let some m := p.modules.find? (·.name == p.entry) | throw (IO.userError "missing callback module")
  let [reader, saved, pivot, call, seen] := m.body | throw (IO.userError "unexpected decoder units")
  let exchanged := { m with body := [reader, saved, call, pivot, seen] }
  return (p, { p with modules := p.modules.map fun part => if part.name == m.name then exchanged else part })

private def observe (p : Program) (fail : Bool) : IO Unit := do
  let some names := exports (host fail) p | throw (IO.userError "link failed")
  let some live := names.lookup "live" | throw (IO.userError "missing live")
  let some result := names.lookup "result" | throw (IO.userError "missing result")
  let some seen := names.lookup "seen" | throw (IO.userError "missing seen")
  let final ← match Machine.runProgram (host fail) [] 100 p with
    | .ok () t => do
      unless !fail && t.world.state == ["register", "return"] &&
          NormalExport.value t result == some (.bool true) && NormalExport.value t seen == some (.bool true) do
        throw (IO.userError "normal registration did not resume its suffix")
      pure t
    | .throw (.str "failed") t => do
      unless fail && t.world.state == ["register", "throw"] &&
          t.cellAt result == some ⟨none, false⟩ && t.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "abrupt registration ran its suffix")
      pure t
    | _ => throw (IO.userError "registration did not reach a supported reply")
  unless NormalExport.value final live == some (.bool true) do
    throw (IO.userError "lost the callback write")
  match fromW (.handle 0) final with
  | .ok (.obj address) resolved =>
    match Machine.call 100 (.obj address) .undef [.bool false] resolved with
    | .ok (.bool false) t =>
      unless NormalExport.value t live == some (.bool false) do
        throw (IO.userError "the retained callback did not write live again")
      unless t.cellAt seen == final.cellAt seen && t.cellAt result == final.cellAt result &&
          t.world.state == final.world.state && t.world.handed[0]? == some address do
        throw (IO.userError "retained write changed the snapshot, result, history or handle")
    | _ => throw (IO.userError "retained call failed")
  | _ => throw (IO.userError "callback not retained")

private theorem admitted (w : World) : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]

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
      | .ordered, .ordered _ | .literal, .behavioral .allOutcomes _ (.machine _) =>
        let some ⟨family⟩ := family? | throw (IO.userError "missing all-budget write transfer")
        verify (checked.certified.registrationWrite family pair.after member allowed)
      | .reset, .behavioral .allOutcomes _ _ =>
        -- A reset script proves only this reached checkpoint. It cannot publish a family.
        if family?.isSome then throw (IO.userError "unexpected all-budget reset certificate")
        let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs allowed (pair.before.forWorld world display)
          (pair.after.forWorld world display) (100 - 8) (some ⟨pair, state.layout.proof⟩))
        verify (checked.certified.checkpointRegistrationWrite pair.after member same)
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

private def crossings (first : String) : IO (Program × Program × Program) := do
  let p ← exampleSplit (first ++ " const second = false;") "next"
  let some m := p.modules.find? (·.name == p.entry) | throw (IO.userError "missing entry")
  let [reader, saved, a, b, call, seen] := m.body | throw (IO.userError "unexpected body")
  let schedule := fun body => {p with modules := p.modules.map fun part =>
    if part.name == p.entry then {part with body} else part}
  return (p, schedule [reader, saved, a, call, b, seen], schedule [reader, saved, call, a, b, seen])

private def composed : IO Unit := do
  let (p, mid, q) ← crossings "const first = true;"
  let some ⟨ok⟩ := checkChain? p q 4 [(5, mid)] | throw (IO.userError "refused two private crossings")
  have _preserved := ok.preserves
  if (checkChain? p q 4 [(5, q)]).isSome then throw (IO.userError "accepted skipped intermediate")
  for program in [p, mid, q] do
    observe program false
    observe program true
    let some names := exports (host true) program | throw (IO.userError "link failed")
    let some live := names.lookup "live" | throw (IO.userError "missing live")
    let some seen := names.lookup "seen" | throw (IO.userError "missing seen")
    unless names.lookup "alias" == some live && seen != live do
      throw (IO.userError "lost alias or merged distinct export")
  let (exposed, middle, late) ← crossings "export const first = true;"
  if (checkChain? exposed late 4 [(5, middle)]).isSome then
    throw (IO.userError "accepted a stranded public initializer")

-- A machine declaration takes four ticks. At two the other schedule
-- can already report a refusal from opaque code in the linked world.
private def lowBudgetHost : IO Unit := do
  let lit : Nat × Stmt := (0, .decl .const "flag" (.bool true))
  let ask : Nat × Stmt := (1, .opaque 7 [] [] [] .world)
  let program (body : List (Nat × Stmt)) : Program := ⟨"main", [⟨"main", [], body, []⟩]⟩
  let p := program [lit, ask]
  let q := program [ask, lit]
  let links ← IO.ofExcept (checkProbePair p q)
  let some _ := checkAt? links 0 | throw (IO.userError "legacy frame did not accept the exchange")
  let .fuel := Machine.runProgram World.probe [] 2 p | throw (IO.userError "expected fuel before dispatch")
  let .unknown _ _ := Machine.runProgram World.probe [] 2 q | throw (IO.userError "expected the host refusal")

public def main : IO Unit := do
  lowBudgetHost
  localThrow
  queuedLocalThrow false
  queuedLocalThrow true
  callbackReset
  composed
  stagedCrossing .ordered
  stagedCrossing .reset
  stagedCrossing .literal
  let decl := "const flag = true;"
  let (p, q) ← exchange decl "next"
  let pair ← IO.ofExcept (checkProbePair p q)
  let some proof := checkAt? pair 4 | throw (IO.userError "private frame rejected the decoded crossing")
  let _normal := proof.normal
  for program in [p, q] do
    observe program false
    observe program true
  let failed := atThrow (w := host true) proof.cell (.str "failed")
  unless failed (Machine.runProgram (host true) [] 100 p) == some (some (.bool proof.flag)) do
    throw (IO.userError "the early cell did not hold the literal at throw")
  unless failed (Machine.runProgram (host true) [] 100 q) == some none do
    throw (IO.userError "the delayed cell was not in TDZ at throw")

  -- The callback now reads the private flag before writing live. The
  -- alternate schedule hits TDZ; the host catches it and returns false.
  let (unsafeEarly, unsafeLate) ← exchange decl "flag"
  let unsafePair ← IO.ofExcept (checkProbePair unsafeEarly unsafeLate)
  let [_, _, reader, _, pivot, _, _] := unitsOf unsafePair.before.linked
    | throw (IO.userError "unexpected capture schedule")
  if PrivateFrame.permits (pivot.id + 1) reader then
    throw (IO.userError "callback no longer captures the flag region")
  if (checkAt? unsafePair 4).isSome then throw (IO.userError "callback capture passed the frame check")
  let some runs := NormalExport.observe? (host false) [] unsafeEarly unsafeLate 100
    | throw (IO.userError "the captured flag schedules did not complete normally")
  let some mismatch := NormalExport.refute? (admitted (host false)) runs "live"
    | throw (IO.userError "the captured flag did not distinguish live")
  unless mismatch.before == .bool true && mismatch.after == .bool false &&
      mismatch.right.world.state == ["register", "callback threw"] do
    throw (IO.userError "expected the early live write and late callback throw")

  -- A var initialized with its link-time value really does commute,
  -- including at low fuel and on the registration throw.
  let (a, b) ← exchange "var flag = undefined;" "next"
  let exactPair ← IO.ofExcept (checkProbePair a b)
  let some ⟨same⟩ := StateMatch.probe exactPair.before.ready exactPair.after.ready
    | throw (IO.userError "different hoists")
  let .ok ⟨runs⟩ := ExactProjectedSwap.checkSchedule exactPair.before.ready
      (unitsOf exactPair.before.linked) (unitsOf exactPair.after.linked)
    | throw (IO.userError "the idempotent crossing did not prove exact")
  let _all : ScheduleEquivalent .allOutcomes (HostPromise.Worlds []) a b := by
    intro w _ d n
    rw [run_after_link _ (exactPair.before.forWorld w d), run_after_link _ (exactPair.after.forWorld w d)]
    change runUnits _ _ (linkState w d exactPair.before.ready) =
      runUnits _ _ (linkState w d exactPair.after.ready)
    rw [← same]
    exact runs w d n
  for program in [a, b] do
    observe program false
    observe program true
