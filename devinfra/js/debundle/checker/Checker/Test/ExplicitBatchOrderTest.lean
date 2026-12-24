module

import Checker.Graph
import Checker.PairedComparison
import Checker.Startup.Transfer
import Checker.Machine.Checkpoint
import NativeJs.Input
import Checker.Host.Completion

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private abbrev admitted := HostPremises.ecmascript.specialize World.probe

private instance : DecidableEq admitted.σ := inferInstanceAs (DecidableEq Unit)

/-- The explicit key-first order runs the key initializer before the unanswered WeakMap
lookup. The table-first order preserves the source checkpoint here. -/
private def probe (source keyFirst tableFirst : Program) : IO Unit := do
  let linked ← IO.ofExcept (checkLink source)
  let some row := (unitsOf linked.linked).find? (·.id == 1) | throw (IO.userError "missing key row")
  let some key := row.env.vars.lookup "key" | throw (IO.userError "missing key cell")
  -- At the first machine tick that reaches WeakMap in the source, the
  -- key-first program is still evaluating the object initializer.
  let some tick := (List.range 129).find? (fun n =>
    Machine.runProgram World.probe [] n source matches .unknown (.unansweredHostRef (.binding "WeakMap")) _) |
    throw (IO.userError "source never reached the WeakMap lookup")
  for (program, moved) in [(source,false), (keyFirst,true), (tableFirst,false)] do
    let l ← IO.ofExcept (checkLink program)
    let rows := unitsOf l.linked
    let order := if moved then [1,0,2,3] else [0,1,2,3]
    unless rows.map (·.id) == order && (rows.find? (·.id == 1)).bind (·.env.vars.lookup "key") == some key do
      throw (IO.userError "unexpected evaluation order or key binding")
    match moved, Machine.runProgram World.probe [] tick program with
    | true, .fuel | false, .unknown (.unansweredHostRef (.binding "WeakMap")) _ => pure ()
    | _, _ => throw (IO.userError "wrong machine checkpoint at source lookup")
    let .unknown (.unansweredHostRef (.binding "WeakMap")) t := Machine.runProgram World.probe [] 128 program |
      throw (IO.userError "expected an unanswered WeakMap lookup")
    match moved, t.cellAt key with
    | true, some ⟨some (.obj _),false⟩ | false, some ⟨none,false⟩ => pure ()
    | _, _ => throw (IO.userError "wrong key initialization at WeakMap lookup")
  let .ok () a := Machine.runProgram admitted [] 128 source | throw (IO.userError "promised source startup failed")
  for program in [keyFirst, tableFirst] do
    let .ok () b := Machine.runProgram admitted [] 128 program | throw (IO.userError "promised candidate startup failed")
    unless (StateMatch.state a b).isSome do throw (IO.userError "different promised final states")

/-- A key-first row proves enough for preview but not for strict output. -/
private def weakWinner (s : GraphState) (moves : List MoveOperation) : IO Unit := do
  let rows := [("entry.mjs", ["key.mjs", "alias.mjs"])]
  let motion ← IO.ofExcept ((s.observeBeforeMotion [] moves rows .checked).mapError (·.reason))
  unless s.promises == [.ecmascript] do throw (IO.userError "unexpected WeakMap premises")
  unless (unitsOf motion.pair.before.linked).map (·.id) == [0,1,2,3] &&
      (unitsOf motion.pair.after.linked).map (·.id) == [1,0,2,3] do
    throw (IO.userError "expected only table and key to exchange")
  let .exchanged _ _ verdict ← IO.ofExcept (checkLinkedMove [.ecmascript] motion.pair true)
    | throw (IO.userError "could not certify the declared WeakMap order")
  let .observation proof := verdict.evidence | throw (IO.userError "expected sufficient-bound proof")
  let .isTrue level := decEq verdict.strength .upToStop | throw (IO.userError "wrong observation level")
  have _weak : Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds [.ecmascript])
      s.installed motion.candidate := by rw [← level]; exact proof
  let .ok .upToStop := motion.resume.get | throw (IO.userError "expected weak plain offer")
  let .error why := PairedComparison.certify s motion.pair motion.checkExports |
    throw (IO.userError "accepted unequal checkpoints")
  let op := Operation.batch moves rows .checked
  let next ← IO.ofExcept ((s.apply op []).mapError (·.reason))
  let .behavioral (.observation ..) := next.layout.proof |
    throw (IO.userError "missing saved WeakMap observation and startup script")
  unless next.layout.strength == .upToStop && next.layout.moves == s.layout.moves ++ moves do
    throw (IO.userError "weak batch did not install")
  let ((preview, levels), refused) := applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (s, #[]) [op]
  unless refused.isEmpty && levels == #[some (.upToStop, moves)] &&
      preview.layout.moves == next.layout.moves do throw (IO.userError "lost weak operation in keep-going log")
  let link ← IO.ofExcept (checkLink s.installed)
  let reference := ReferenceRun.of link s.promises (display := s.startupDisplay)
  let .error msg := reference.strictSource next.layout.strength |
    throw (IO.userError "strict output accepted weak proof")
  unless msg == "startup requires all-outcomes equivalence; the final layout proves up-to-stop" do
    throw (IO.userError msg)
  IO.println s!"key-first order: ordinary={next.layout.strength.label}; paired={why.reason}; strict={msg}"

private def check (blocked : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let source := if blocked then
    "const table = new WeakMap(null); const key = new WeakMap(null); const barrier = new WeakMap([]); const alias = (new WeakMap([]), table); export const pair = [key, alias, barrier];"
    else "const table = new WeakMap([]); const key = { id: 7 }; const alias = table; export const pair = [key, alias];"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let start ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let table ← IO.ofExcept ((start.apply (.batch [⟨entry, "table.mjs", [0], .declared []⟩] [(entry, ["table.mjs"])]) []).mapError (·.reason))
  let s ← IO.ofExcept ((table.apply (.batch [⟨entry, "key.mjs", [1], .declared []⟩] [(entry, ["table.mjs", "key.mjs"])]) []).mapError (·.reason))
  let moves : List MoveOperation := [⟨entry, "alias.mjs", [if blocked then 3 else 2], .declared ["table.mjs"]⟩]
  let weak := [(entry, ["key.mjs", "alias.mjs"])]
  let exactRows := [(entry, ["table.mjs", "key.mjs", "alias.mjs"])]
  if blocked then
    for rows in [weak, exactRows] do
      let .error why := s.apply (.batch moves rows) [] | throw (IO.userError "accepted a blocked exchange")
      unless (why.scheduleFailure.map fun f => f.namedUnits.map (·.id)) == some [2, 3] do throw (IO.userError why.reason)
  else
    weakWinner s moves
    let weakState ← IO.ofExcept ((s.apply (.batch moves weak) []).mapError (·.reason))
    let strong ← IO.ofExcept ((s.apply (.batch moves exactRows) []).mapError (·.reason))
    unless strong.layout.strength == .allOutcomes do throw (IO.userError "expected full explicit table-first order")
    probe s.installed weakState.layout.installed strong.layout.installed

/-- The constructor may occur after a shared prefix and cross more than
one declaration. A consumer still has to see the initialized table. -/
private def checkSequence : IO Unit := do
  let program := fun body => Program.mk "main" [⟨"main", [], body, []⟩]
  let seed := (0, Stmt.decl .const "seed" (.num 1))
  let table := (1, Stmt.decl .const "table" (.new (.prim (.globalRef "WeakMap") []) [.null]))
  let marker := (2, Stmt.decl .const "marker" (.bool true))
  let value := (3, Stmt.decl .const "value" (.num 2))
  let useTable := (3, Stmt.decl .const "value" (.var "table"))
  let orders := fun last => checkProbePair (program [seed, table, marker, last])
    (program [seed, marker, last, table])
  let valid ← IO.ofExcept (orders value)
  let .exchanged _ _ verdict ← IO.ofExcept (checkLinkedMove [.ecmascript] valid true)
    | throw (IO.userError "refused a constructor after a shared prefix")
  unless verdict.strength == .allOutcomes do
    throw (IO.userError "wrong strength for constructor after shared prefix")
  let early ← IO.ofExcept (orders useTable)
  if (checkLinkedMove [.ecmascript] early true).isOk then
    throw (IO.userError "accepted a premature read")
  -- Framing the constructor as opaque can preserve a stop even in a
  -- world that refuses the lookup. It cannot prove normal completion.
  if (HostRotation.complete? [] valid.before.ready (unitsOf valid.before.linked)).isSome then
    throw (IO.userError "completed WeakMap without a stable host binding")
  if (HostRotation.complete? [.ecmascript] valid.before.ready (unitsOf valid.before.linked)).isNone then
    throw (IO.userError "missed normal completion in the promised realm")

public def main : IO Unit := do
  checkSequence
  check false
  check true
