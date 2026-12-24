module

import Checker.DenseDecision
import Checker.Graph
import Checker.Machine.Family
import NativeJs.Input
import Checker.Machine.Compose

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def copies (source : String) (second := "same") : IO GraphState := do
  let text := "const xs = ['same']; const ys = ['" ++ second ++ "']; const a = [...xs]; " ++
    "const b = [..." ++ source ++ "]; export {a, b};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  IO.ofExcept (GraphState.init [.nativeArrayIteration] entry.name input)

private def compareCopies (a b : Program) (expected : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair a b)
  let rows := OrderedMachine.scheduleRows pair
  let plan := ExchangeScript.scriptFor rows.before.units rows.after.units
  unless plan == some [2] do throw (IO.userError "unexpected copy exchange")
  for (effective, offered) in [([HostPromise.nativeArrayIteration], true), ([], false)] do
    let published := checkLinkedMove effective pair true
    unless (published.toOption.any fun result => result.proof.strength == .allOutcomes) == (expected && offered) do
      throw (IO.userError "wrong installed copy strength")

private def plainAggregates : IO Unit := do
  let record : Nat × Stmt := (0, .decl .const "r" (.obj [.init (.str "x") (.num 3)]))
  let array (v : String) : Nat × Stmt := (1, .decl .const "a" (.arr [.str v]))
  let exports := [("r","r"),("a","a")]
  let source : Program := ⟨"entry", [⟨"entry", [], [record, array "left"], exports⟩]⟩
  for (value, expect) in [("left", true), ("different", false)] do
    let candidate : Program := ⟨"entry", [⟨"array", [], [array value], [("a","a")]⟩,
      ⟨"entry", [⟨"array", [("a","a")]⟩], [record], exports⟩]⟩
    let pair ← IO.ofExcept (checkProbePair source candidate)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let found := Compose.check? work (Thunk.mk fun _ => some ⟨⟨exported, empty⟩⟩)
    unless found.isSome == expect do throw (IO.userError "wrong plain record/array exchange")

/-- Extract three copies across both a local marker and an allocation
whose result is discarded. The graph move alone could use the fallback. -/
public def main : IO Unit := do
  plainAggregates
  let text := "const xs = ['a', 'b']; const ys = ['c', 'd']; const empty = []; " ++
    "const marker = 7; ['retained']; const both = [...xs, ...ys]; " ++
    "const label = ['date:', ...xs]; const copy = [...empty]; export {both, label, copy, marker};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.nativeArrayIteration] entry.name input)
  let request : MoveOperation :=
    { source := entry.name, target := "early.mjs", units := [0,1,2,5,6,7], importOrder := .exact [] }
  let moved ← IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))
  let .behavioral (.machine _) := moved.layout.proof
    | throw (IO.userError "missing machine placement")
  let pair ← IO.ofExcept (checkProbePair graph.installed moved.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let plan := ExchangeScript.scriptFor rows.before.units rows.after.units
  unless plan == some [4,3,5,4,6,5] do throw (IO.userError "unexpected installed exchange")
  let .exchanged _ none (.machine checkpoint) ← IO.ofExcept (checkLinkedMove moved.promises pair true)
    | throw (IO.userError "missed the installed dense block")
  discard <| IO.ofExcept (checkpoint.branch World.probe [] 128 none)
  if (checkLinkedMove [] pair true).toOption.any (·.proof.strength == .allOutcomes) then
    throw (IO.userError "accepted all outcomes without native iteration")

  let graph ← copies "ys"
  let liftB : MoveOperation :=
    { source := graph.entry, target := "early.mjs", units := [0,1,3], importOrder := .exact [] }
  let early ← IO.ofExcept ((graph.apply (.move liftB) []).mapError (·.reason))
  compareCopies graph.installed early.layout.installed true
  compareCopies early.layout.installed graph.installed true
  let redirected ← copies "xs"
  -- The same move reads a different source. Compare the installed
  -- schedules in both directions, including equal-length unequal text.
  compareCopies redirected.installed early.layout.installed true
  compareCopies early.layout.installed redirected.installed true
  let unequal ← copies "ys" "diff"
  let movedUnequal ← IO.ofExcept ((unequal.apply (.move liftB) []).mapError (·.reason))
  let changed ← copies "xs" "diff"
  compareCopies changed.installed movedUnequal.layout.installed false
  compareCopies movedUnequal.layout.installed changed.installed false
  let dependent ← copies "a"
  if (dependent.apply (.move liftB) []).isOk then throw (IO.userError "moved a copy before its supplier")
  let [m] := dependent.installed.modules | throw (IO.userError "unexpected modules")
  let [xs, ys, a, b] := m.body | throw (IO.userError "unexpected declarations")
  let unsafeOrder := { dependent.installed with modules := [{m with body := [xs,ys,b,a]}] }
  compareCopies dependent.installed unsafeOrder false
