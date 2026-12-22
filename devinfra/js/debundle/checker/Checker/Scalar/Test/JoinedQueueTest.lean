module

import Checker.Scalar.Joined
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior EsmSplit Debundle.Checker ModuleFiles

private def fixture : Except String GraphInput := do
  let files := [("prefix.mjs", "const a = 0; const b = 2; const c = 0; export const seed = a + b + c;"),
    ("main.mjs", "import { seed } from './prefix.mjs'; export let digits = 0; let ticks = 0; " ++
      "async function append(x) { const v = await Promise.resolve(x); " ++
      "while (ticks < 32) { ticks = ticks + 1; } digits = digits * 10 + v; } append(1); append(seed);")]
  files.foldlM (init := {}) fun input (name, source) => do
    let ast ← NativeJs.resolveSource source
    input.push (← GraphModule.fromAST name ast.program (some ast.writtenImports.toList))

private def moves : List Operation :=
  [.batch [⟨"prefix.mjs", "pair.mjs", [0,2], .declared []⟩,
    ⟨"prefix.mjs", "middle.mjs", [1], .declared []⟩]
    [("prefix.mjs", ["pair.mjs", "middle.mjs"])] .checked]

/-- Check the linked order and the live entry cell on the actual reinstallation.
The first reaction has enough work to exhaust execution even with two job slots. -/
private def observe (src q : Program) (d : Display) (k : Nat) : Except String Unit := do
  let links ← checkProbePair src q
  let source := AlignedScalarRows.source links
  let target := AlignedScalarRows.target links
  unless source.take 4 == [0,1,2,3] && target == [0,2,1,3] ++ source.drop 4 do
    throw s!"unexpected linked orders: {source} -> {target}"
  let w := ScalarStartup.world
  let api ← EntryExports.resolve q.entry links.after.linked
  let some digits := api.lookup "digits" | throw "missing public digits"
  let .ok () paused := beforeJobs w d k q | throw "entry did not reach the drain"
  unless paused.jobs.size == 2 do throw "expected two pending reactions"
  let .ok (.num 0) _ := readCell digits paused | throw "digits changed before the drain"
  if k == 128 then
    let .fuel := Machine.stepJob k paused | throw "expected exhaustion executing the first reaction"
    let .fuel := Machine.runProgram w d k q | throw "startup hid the drain failure"
  else
    let .fuel := Machine.drainJobs k 1 paused | throw "one job slot completed two reactions"
    let .ok () final := Machine.runProgram w d k q | throw "normal startup stopped"
    unless final.jobs.isEmpty do throw "incomplete drain"
    let .ok (.num 12) _ := readCell digits final | throw "wrong FIFO result"

private def suite (root : System.FilePath) : IO Unit := do
  let input ← IO.ofExcept fixture
  match initialized : GraphState.init [.ecmascript] "main.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    match applied : applyAll (·.apply · []) initial moves with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      let parts ← IO.ofExcept (final.checked.parts.mapM fun part => do
        let programs ← ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          final.nodes part.file.source (some part.file.name) part.renames.display
        return ({ programs, source := part.file.source, sourceNodes := part.file.nodes, renames := part.renames } : OutputPart))
      let stage (out : String) (k : Nat) := certifyOutput parts (root / out) (root / (out ++ "-work"))
        fun tree => pure do
          let ⟨physical⟩ ← GraphRealization.check input initial final tree
          if k == 128 then
            let ⟨q, _, _⟩ ← (physical.strict initialized applied).output
            observe initial.installed q final.startupDisplay k
          let v ← ScalarJoined.verify initialized applied k tree physical
          observe initial.installed v.program final.startupDisplay k
      let .error "machine drain exhausted" ← stage "short" 128 |
        throw (IO.userError "expected drain exhaustion before promotion")
      if ← (root / "short").pathExists then throw (IO.userError "failed startup was promoted")
      IO.ofExcept (← stage "enough" 2048)
      unless ← (root / "enough" / "main.mjs").pathExists do throw (IO.userError "missing promoted entry")

public def main : IO Unit := IO.FS.withTempDir suite
