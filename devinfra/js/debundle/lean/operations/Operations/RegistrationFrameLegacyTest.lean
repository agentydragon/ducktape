module

import Operations.RegistrationFixture
import Operations.RegistrationFrame
import EsmSplit.CoreJS.AppendExchangeReplay

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.RegistrationFrame
open EsmSplit.Approaches.Operations.RegistrationFixture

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
  composed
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
