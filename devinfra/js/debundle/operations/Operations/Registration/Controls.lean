module

import Operations.Registration.Fixture
import Operations.Registration.Cells
import EsmSplit.CoreJS.Equivalence.StateMatch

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

-- A checked hop accounts for the entire difference between the two thrown
-- states. In particular it cannot skip a second initializer or hide an export.
private def hop? (rows : EntryExports.Bindings) (cell : Addr) (flag : Bool)
    (early late : Res (host true) Unit) : Option (PLift (Corresponds rows early late)) := do
  match l : early, r : late with
  | .throw e s, .throw f t => do
    if error : e = f then
      if hidden : cell ∉ rows.map Prod.snd then
        let ⟨patch⟩ ← @StateMatch.state (host true) (inferInstanceAs (DecidableEq (List String))) s (t.assign cell (.bool flag))
        return ⟨⟨[(cell, .bool flag)], by
          intro row mem name hit
          obtain rfl := List.mem_singleton.mp mem
          exact hidden (List.mem_map.mpr ⟨(name, cell), hit, rfl⟩), by rw [l, r, error, patch]; rfl⟩⟩
      else none
    else none
  | _, _ => none

private def checkChain (expose : Bool) : IO Unit := do
  let (p, mid, q) ← crossings (if expose then "export const first = true;" else "const first = true;")
  let links ← IO.ofExcept (checkProbePair p q)
  let [_, _, _, _, a, b, _, _] := unitsOf links.before.linked | throw (IO.userError "wrong source schedule")
  let some x := a.env.vars.lookup "first" | throw (IO.userError "missing first flag")
  let some y := b.env.vars.lookup "second" | throw (IO.userError "missing second flag")
  let rows ← IO.ofExcept (EntryExports.resolve p.entry links.before.linked)
  for program in [mid, q] do
    let some actual := exports (host true) program | throw (IO.userError "missing entry exports")
    unless decide (rows.Perm actual) do throw (IO.userError "public aliases changed")
  let run := Machine.runProgram (host true) [] 100
  let some ⟨first⟩ := hop? rows y false (run p) (run mid) | throw (IO.userError "lost first hop")
  if (hop? rows y false (run p) (run q)).isSome then throw (IO.userError "skipped a stranded flag")
  if expose then
    unless rows.lookup "first" == some x && (hop? rows x true (run mid) (run q)).isNone &&
        atThrow x (.str "failed") (run mid) == some (some (.bool true)) &&
        atThrow x (.str "failed") (run q) == some none do throw (IO.userError "hid a changed public cell")
  else
    let some ⟨second⟩ := hop? rows x true (run mid) (run q) | throw (IO.userError "lost second hop")
    have _chain := first.trans second (List.Perm.refl rows)
    pure ()

private def composed : IO Unit := do
  let (p, mid, q) ← crossings "const first = true;"
  checkChain false
  checkChain true
  for program in [p, mid, q] do
    observe program false
    observe program true
    let some names := exports (host true) program | throw (IO.userError "link failed")
    let some live := names.lookup "live" | throw (IO.userError "missing live")
    let some seen := names.lookup "seen" | throw (IO.userError "missing seen")
    unless names.lookup "alias" == some live && seen != live do
      throw (IO.userError "lost alias or merged distinct export")
-- A machine declaration takes four ticks. At two the other schedule
-- can already report a refusal from opaque code in the linked world.
private def lowBudgetHost : IO Unit := do
  let lit : Nat × Stmt := (0, .decl .const "flag" (.bool true))
  let ask : Nat × Stmt := (1, .opaque 7 [] [] [] .world)
  let program (body : List (Nat × Stmt)) : Program := ⟨"main", [⟨"main", [], body, []⟩]⟩
  let p := program [lit, ask]
  let q := program [ask, lit]
  let .fuel := Machine.runProgram World.probe [] 2 p | throw (IO.userError "expected fuel before dispatch")
  let .unknown _ _ := Machine.runProgram World.probe [] 2 q | throw (IO.userError "expected the host refusal")

public def registrationControls : IO Unit := do
  lowBudgetHost
  composed
  let decl := "const flag = true;"
  let (p, q) ← exchange decl "next"
  let pair ← IO.ofExcept (checkProbePair p q)
  let some flag := (unitsOf pair.before.linked)[4]? | throw (IO.userError "missing private declaration")
  let some cell := flag.env.vars.lookup "flag" | throw (IO.userError "missing private binding")
  for program in [p, q] do
    observe program false
    observe program true
  let failed := atThrow (w := host true) cell (.str "failed")
  unless failed (Machine.runProgram (host true) [] 100 p) == some (some (.bool true)) do
    throw (IO.userError "the early cell did not hold the literal at throw")
  unless failed (Machine.runProgram (host true) [] 100 q) == some none do
    throw (IO.userError "the delayed cell was not in TDZ at throw")

  -- The callback now reads the private flag before writing live. The
  -- alternate schedule hits TDZ; the host catches it and returns false.
  let (unsafeEarly, unsafeLate) ← exchange decl "flag"
  let some runs := NormalExport.observe? (host false) [] unsafeEarly unsafeLate 100
    | throw (IO.userError "the captured flag schedules did not complete normally")
  let some mismatch := NormalExport.refute? (admitted (host false)) runs "live"
    | throw (IO.userError "the captured flag did not distinguish live")
  unless mismatch.before == .bool true && mismatch.after == .bool false &&
      mismatch.right.world.state == ["register", "callback threw"] do
    throw (IO.userError "expected the early live write and late callback throw")
