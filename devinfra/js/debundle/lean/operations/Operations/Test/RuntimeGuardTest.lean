module

meta import Operations.Main
meta import Lean.Compiler.IR.EmitUtil
meta import Lean.Elab.Command

open Lean

-- The CLI may import proofs about the recursive evaluator. Follow emitted calls
-- and closure targets instead of proof terms. A meta import supplies full IR
-- even for private helpers; ordinary imports can leave only signatures.
set_option maxHeartbeats 8000000 in
run_cmd do
  let env ← getEnv
  let mut decls : Std.HashMap Name IR.Decl := {}
  let mut recursive : NameSet := {}
  for i in [:env.header.modules.size] do
    let evaluator := env.header.modules[i]!.module == `EsmSplit.CoreJS.Eval
    for d in IR.declMapExt.getModuleIREntries env i do
      decls := decls.insert d.name d
      if evaluator then recursive := recursive.insert d.name

  -- Retiring a runner removes its declaration and IR. While either remains,
  -- a renamed module or a missing body must not silently disable the guard.
  for runner in [`CoreJS.runProgram, `CoreJS.runUnits] do
    unless env.contains runner || decls.contains runner do continue
    unless recursive.contains runner && (decls[runner]? matches some (.fdecl ..)) do
      throwError "Missing recursive evaluator body in EsmSplit.CoreJS.Eval: {runner}"

  -- Breadth first, so the first failure shows a shortest dependency path.
  let mut queue := #[[`main]]
  let mut seen : NameSet := {}
  let mut i := 0
  while i < queue.size do
    let path := queue[i]!
    i := i + 1
    let n := path.head!
    if seen.contains n then continue
    seen := seen.insert n
    if recursive.contains n then
      throwError "CLI depends on the recursive evaluator: {path.reverse}"
    let some d := decls[n]? | throwError "Missing IR on CLI path: {path.reverse}"
    for f in IR.collectUsedDecls env [d] do
      unless seen.contains f do queue := queue.push (f :: path)
  unless seen.contains `CoreJS.Machine.run do
    throwError "Expected the Operations CLI to reach the suspending machine"
