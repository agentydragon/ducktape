module

import Operations.InstalledExactLegacy
import Operations.LiteralView
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def addFile (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource text
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

private def graph (hide : Bool) : Except String GraphState := do
  let input ← addFile {} "entry.mjs" "import {result} from './library.mjs'; export {result};"
  let visibility := if hide then "" else "export "
  let input ← addFile input "library.mjs" ("const a = 2; const b = 3; " ++ visibility ++
    "const hidden = 1; export function read() { return hidden; } export const result = a + b;")
  GraphState.init [] "entry.mjs" input

private def activeIds (l : CheckedLink p World.probe []) :=
  ((unitsOf l.linked).filter fun u => !u.stmt.inert).map (·.1)

/-- Different active occurrence sequences rule out the ordered constructor
even if another successful link witness is offered for the same programs. -/
private theorem notOrdered (pair : CheckedProbePair p q) (ne : activeIds pair.before ≠ activeIds pair.after) :
    ¬ HoistedFunctionLink.OrderedLinks p q := by
  rintro ⟨other, _, _, _, same, _⟩
  have left := pair.before.equation.symm.trans other.before.equation
  have right := pair.after.equation.symm.trans other.after.equation
  apply ne
  unfold activeIds
  rw [(Res.ok.inj left).1, (Res.ok.inj right).1]
  exact sameUnit_ids same

private def exercise (hidden retain : Bool) : IO Unit := do
  let s ← IO.ofExcept (graph hidden)
  let ms : List MoveOperation := [⟨"library.mjs", "left.mjs", [0,3], .declared ["library.mjs"]⟩,
    ⟨"library.mjs", "right.mjs", [1], .declared []⟩]
  let req := [("library.mjs", ["right.mjs","left.mjs"])]
  match s.inspectBatch [] ms req .checked retain with
  | .error why =>
    unless hidden && why.reason.contains "hidden" do throw (IO.userError why.reason)
  | .ok a =>
    if hidden then throw (IO.userError "accepted newly exposed library export")
    let r ← IO.ofExcept (CommonValidator.checkView a.pair fun prep =>
      LiteralView.choose prep fun _ => throw "expected literal schedule")
    let .isFalse ne := decEq (activeIds a.pair.before) (activeIds a.pair.after) |
      throw (IO.userError "expected a real change to the active order")
    have _ := notOrdered a.pair ne
    have receipt : InstalledExact [] s.before.modules s.installed a.candidate :=
      InstalledExact.ofResult r a.publicExports
    let src := a.pair.before.forWorld World.probe []
    let dst := a.pair.after.forWorld World.probe []
    have hw : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
    let ⟨source⟩ ← IO.ofExcept (checkLinkedStartup hw src)
    let some ⟨ready⟩ := StateMatch.probe a.pair.before.ready a.pair.after.ready |
      throw (IO.userError "ready states differ")
    let saved := InstalledExact.savedSchedule a.pair ready r []
    let ⟨oldConsumer⟩ ← IO.ofExcept (checkStartupAt source saved
      (InstalledExact.savedSchedule_strength a.pair ready r []))
    have _ := oldConsumer.checkpoint
    have _ : StartupAt [] s.installed a.candidate [] World.probe referenceFuel := receipt.startup source
    let .ok () t := beforeJobs World.probe [] referenceFuel a.candidate | throw (IO.userError "target paused")
    let api ← IO.ofExcept (EntryExports.resolve "library.mjs" dst.linked)
    let some cell := api.lookup "result" | throw (IO.userError "missing result export")
    unless ((t.cellAt cell).bind (·.value)) == some (.num 5) do throw (IO.userError "wrong result")
    IO.println s!"active IDs {activeIds a.pair.before} -> {activeIds a.pair.after}; library.result=5"

public def main : IO Unit := do
  for retain in [false,true] do
    exercise false retain
    exercise true retain
