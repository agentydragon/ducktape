module

import Operations.ReachedCommon
import Operations.MixedBatchFixture
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations BatchSelection.Reached

private def entry := "entry.mjs"

private def initial (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [.ecmascript] entry input)

private structure Observation where
  flag : Bool
  source : List Nat
  target : List Nat
  verdict : Alternative

private def orders (s : GraphState) : Visit s Observation := fun flag q pair exports =>
  ⟨flag, (unitsOf pair.before.linked).map (·.id), (unitsOf pair.after.linked).map (·.id),
    commonVisit s flag q pair exports⟩

private def boundaries : IO Unit := do
  let early ← IO.ofExcept MixedBatchFixture.earlyState
  let order := observe early [] MixedBatchFixture.earlyMoves [] .preserve (orders early)
  let .checked (.beforeLink why) .preserve := order | throw (IO.userError "order refusal reached a pair")
  unless why.reason.contains "phases change startup order at position 0" do throw (IO.userError why.reason)
  let s ← IO.ofExcept (MixedBatchFixture.fixture false)
  let rows := [(MixedBatchFixture.library, [MixedBatchFixture.left, MixedBatchFixture.right])]
  let trace := observe s [] MixedBatchFixture.moves rows .checked (commonVisit s)
  let .checked (.linked _ (.error api) (.error legacy) _) .equalOrder := trace
    | throw (IO.userError "expected one linked export refusal")
  let some (.error refusal) := commonDecision trace | throw (IO.userError "missed a new public cell")
  unless refusal.reason == api.reason do throw (IO.userError "lost the export refusal")
  unless api.reason == legacy.reason && api.reason.contains "extra 1" && api.reason.contains "hidden" &&
      api.scheduleFailure.isNone && legacy.scheduleFailure.isNone do throw (IO.userError api.reason)

private def moveAlias (source : String) (row : Nat) : IO (Trace Observation) := do
  let start ← initial source
  let table ← IO.ofExcept ((start.apply (.move ⟨entry, "table.mjs", [0], .exact []⟩) []).mapError (·.reason))
  let s ← IO.ofExcept ((table.apply (.move ⟨entry, "key.mjs", [1], .exact []⟩) []).mapError (·.reason))
  let moves := [⟨entry, "alias.mjs", [row], .exact ["table.mjs"]⟩]
  return observe s [] moves [] .checked (orders s)

/-- The plain plan already suffices for the original selector. A different
motion verdict cannot turn the unobserved retry into a second offer. -/
private def unobserved : IO Unit := do
  let t ← moveAlias "const table = Object.defineProperty; const key = true; const alias = table; export const pair = [key, alias];" 2
  let .checked (.linked _ ⟨false, src, dst, .error conflict⟩ (.ok plain) _) .full := t
    | throw (IO.userError "expected only the plain link")
  unless src == [0,1,2,3] && dst == [1,0,2,3] && plain.layout.strength == .allOutcomes &&
      conflict.reason == "conflicting schedule" do throw (IO.userError "wrong plain observation")
  let none := decideWith Observation.verdict t | throw (IO.userError "inferred an unobserved retry")

private def retained (blocked : Bool) : IO Unit := do
  let source := if blocked then
    "const table = new WeakMap([]); const key = new WeakMap([]); const barrier = new WeakMap([]); const alias = (new WeakMap([]), table); export const pair = [key, alias, barrier];"
    else "const table = new WeakMap([]); const key = { id: 7 }; const alias = table; export const pair = [key, alias];"
  let t ← moveAlias source (if blocked then 3 else 2)
  let .checked (.linked _ ⟨false, p0, p1, .error first⟩ p _) (.checked (.linked _ ⟨true, k0, k1, kept⟩ k _)) := t
    | throw (IO.userError "expected two motion callbacks")
  unless !p0.isEmpty && p0 == k0 && p1 != k1 do throw (IO.userError "wrong linked rows")
  unless first.reason == "conflicting schedule" do throw (IO.userError first.reason)
  match blocked, kept, decideWith Observation.verdict t with
  | false, .ok (true, .allOutcomes), some (.ok (true, .allOutcomes)) => pure ()
  | true, .error retry, some (.error both) =>
    unless retry.reason == first.reason && both.reason == first.reason &&
        (both.retainedFailure.map (·.reason)) == some retry.reason do throw (IO.userError "lost a conflict")
  | _, _, _ => throw (IO.userError "wrong common decision")
  match blocked, p, k, t.result with
  | false, .ok a, .ok b, .ok (true, n) =>
    unless a.layout.strength == .upToStop && b.layout.strength == .allOutcomes &&
        n.layout.strength == .allOutcomes do throw (IO.userError "wrong retained strength")
  | true, .error a, .error b, .error both =>
    let ids := fun (e : Refusal) => e.scheduleFailure.map fun f => f.namedUnits.map (·.id)
    unless ids a == some [0,1] && ids b == some [2,3] && both.reason == a.reason &&
        (both.retainedFailure.map (·.reason)) == some b.reason do throw (IO.userError "wrong combined blockers")
  | _, _, _, _ => throw (IO.userError "wrong retained decision")

public def main : IO Unit := do
  boundaries
  unobserved
  let s ← initial "const a = missingA; const b = missingB; export const sum = a + b;"
  let moves : List MoveOperation := [⟨entry, "a.mjs", [0], .declared []⟩, ⟨entry, "b.mjs", [1], .declared []⟩]
  let invalid := observe s [] moves [(entry, [])] .preserve (orders s)
  let .prepareFailed why := invalid | throw (IO.userError "expected failure before either plan")
  unless why.reason.contains "inference" do throw (IO.userError why.reason)
  let invalidMove := observe s [] [⟨"absent.mjs", "z.mjs", [0], .exact []⟩] [] .checked (orders s)
  let .plainPlanFailed why := invalidMove | throw (IO.userError "expected plain planning failure")
  unless why.planned do throw (IO.userError why.reason)
  let full := observe s [] moves [(entry, ["a.mjs","b.mjs"])] .checked (orders s)
  let .checked (.linked _ ⟨false, src, dst, .ok (false, .allOutcomes)⟩ _ _) .full := full
    | throw (IO.userError "retry was not bypassed")
  let .ok (false, next) := full.result | throw (IO.userError "full plain lost")
  unless src == dst && next.layout.strength == .allOutcomes do throw (IO.userError "wrong full result")
  let equal := observe s [] moves [(entry, ["b.mjs","a.mjs"])] .checked (orders s)
  let .checked (.linked _ ⟨false, src, dst, .error conflict⟩ _ _) .equalOrder := equal
    | throw (IO.userError "expected one link and two equal-order plans")
  let .error why := equal.result | throw (IO.userError "motion refusal lost")
  unless conflict.reason == "conflicting schedule" do throw (IO.userError conflict.reason)
  unless src != dst && why.scheduleFailure.isSome && why.retainedFailure.isNone do throw (IO.userError why.reason)
  retained false
  retained true
