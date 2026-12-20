module

import Operations.Graph
import Operations.Scalar.Schedule
import Operations.Test.Fixtures.AlignedScalarFixture
import Operations.Scalar.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows

private def mixed : IO Unit := do
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs", [0,1,2,3],
    "const a = 2; var idle; const b = 3; export const result = a + b;")])
  let q ← IO.ofExcept (AlignedScalarFixture.decode [
    ("main.mjs", [1,3], "import {a,b} from './values.mjs'; var idle; export const result = a + b;"),
    ("values.mjs", [2,0], "export const b = 3; export const a = 2;")])
  let pair ← IO.ofExcept (checkProbePair p q)
  unless source pair == [0,1,2,3] && target pair == [2,0,1,3] do throw (IO.userError "unexpected DFS order")
  let .error "conflicting schedule" := ScalarSchedule.check pair | throw (IO.userError "expected inert barrier")
  unless ScalarSchedule.active (row pair) (source pair) != ScalarSchedule.active (row pair) (target pair) do
    throw (IO.userError "expected two active rows to cross")
  let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check pair .mixed)
  let exact := h.exactLayout [.ecmascript]
  have _all := exact.allOutcomes
  let normal ← IO.ofExcept (ScalarStartup.source p [])
  have _both := ScalarStartup.transfer normal (h.checkpoint _ _ _)
  for prog in [p,q] do
    let .ok () final := Machine.runProgram ScalarStartup.world [] 128 prog | throw (IO.userError "startup failed")
    let link ← IO.ofExcept (checkLink prog)
    let api ← IO.ofExcept (EntryExports.resolve prog.entry link.linked)
    let some cell := api.lookup "result" | throw (IO.userError "no result")
    let .ok (.num 5) _ := readCell cell final | throw (IO.userError "wrong result")

  let bad ← IO.ofExcept (AlignedScalarFixture.decode [
    ("main.mjs", [0,1,3,2], "const a = 2; var idle; export const result = a + b; const b = 3;")])
  let early ← IO.ofExcept (checkProbePair p bad)
  let .error "active order conflict" := ScalarSchedule.check early .mixed | throw (IO.userError "accepted early read")

private def firstTick : IO Unit := do
  -- Filtering everything must not turn nonempty programs into empty ones.
  let only (ids : List Nat) : Program :=
    ⟨"entry", [⟨"entry", [], ids.map (fun i => (i, .varDecl ("x" ++ toString i))), []⟩]⟩
  let allIdle ← IO.ofExcept (checkProbePair (only [0,1]) (only [1,0]))
  let ⟨same⟩ ← IO.ofExcept (ScalarSchedule.check allIdle .mixed)
  have _tick := same.checkpoint World.probe [] 1
  let .fuel := beforeJobs World.probe [] 0 (only [0,1]) | throw (IO.userError "lost the inert head")
  let pause : Nat × Stmt := (0, .expr (.prim (.await .discard) [.var "x"]))
  let idle : Nat × Stmt := (1, .varDecl "idle")
  let a : Nat × Stmt := (2, .decl .const "a" (.num 2))
  let b : Nat × Stmt := (3, .decl .const "b" (.num 3))
  -- Keep the scope of the pause fixed while both active and inert rows move.
  let prog (order : List String) : Program :=
    ⟨"entry", [⟨"entry", order.map (fun m => ⟨m, []⟩), [], []⟩,
      ⟨"pause", [], [pause, (4, .varDecl "x")], []⟩, ⟨"idle", [], [idle], []⟩,
      ⟨"a", [], [a], []⟩, ⟨"b", [], [b], []⟩]⟩
  let p := prog ["pause","a","idle","b"]
  let q := prog ["idle","pause","b","a"]
  let pair ← IO.ofExcept (checkProbePair p q)
  discard <| IO.ofExcept (AlignedScalarRows.check pair)
  unless (ScalarSchedule.slots pair .mixed).validate (ScalarSchedule.effect ∘ ScalarSchedule.Mode.mixed.unitAt pair) do
    throw (IO.userError "expected the active scan to pass")
  let .error "different first machine transition" := ScalarSchedule.check pair .mixed | throw (IO.userError "missed the pause")
  let .unknown .. := beforeJobs World.probe [] 1 p | throw (IO.userError "expected stopped await")
  let .fuel := beforeJobs World.probe [] 1 q | throw (IO.userError "expected fuel")
  for r in [p,q] do
    let .fuel := beforeJobs World.probe [] 0 r | throw (IO.userError "nonempty schedule completed at zero")

  let tailPair ← IO.ofExcept (checkProbePair p (prog ["pause","b","a","idle"]))
  let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check tailPair .mixed)
  have _sameStop := h.checkpoint World.probe [] 1

-- Both candidates pause with two pending jobs and the same public value.
-- Only the order of the two launches distinguishes them at the drain.
private def fifo : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("const a = 1; var idle; const b = 2; export let digits = 0; " ++
      "async function append(x) { const v = await Promise.resolve(x); digits = digits * 10 + v; } " ++
      "append(a); append(b);"))
  let file ← IO.ofExcept (GraphModule.fromAST "main.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] file.name input)
  let p := graph.installed
  let [m] := p.modules | throw (IO.userError "expected one module")
  let [a, idle, b, digits, append, first, second] := m.body | throw (IO.userError "unexpected FIFO rows")
  let normal ← IO.ofExcept (ScalarStartup.source p [] 256)
  for reverse in [false, true] do
    let calls := if reverse then [second, first] else [first, second]
    let q := { p with modules := [{ m with body := [b, a, idle, digits, append] ++ calls }] }
    let pair ← IO.ofExcept (checkProbePair p q)
    let api ← IO.ofExcept (EntryExports.resolve q.entry pair.after.linked)
    let some cell := api.lookup "digits" | throw (IO.userError "missing digits")
    let run ← IO.ofExcept (ScalarStartup.source q [] 256)
    unless run.evaluated.jobs.size == 2 && run.final.jobs.isEmpty do throw (IO.userError "expected two jobs")
    let .ok (.num 0) _ := readCell cell run.evaluated | throw (IO.userError "job ran before checkpoint")
    let .ok (.num n) _ := readCell cell run.final | throw (IO.userError "missing final digits")
    unless n == (if reverse then 21 else 12) do throw (IO.userError "wrong launch order")
    if reverse then
      let .error "active order conflict" := ScalarSchedule.check pair .mixed |
        throw (IO.userError "allowed two launches to cross")
    else
      let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check pair .mixed)
      have _both := ScalarStartup.transfer normal (h.checkpoint _ _ _)

public def main : IO Unit := do
  fifo
  mixed
  firstTick
