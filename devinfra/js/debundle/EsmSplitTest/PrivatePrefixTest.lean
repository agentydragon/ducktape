module

import EsmSplit.CoreJS.Machine.Machine
import Operations.Machine.Private
import Operations.Machine.PrivateNumeric
import Operations.Machine.DirectCall

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (init : Expr) (arg := "read") : Program :=
  Program.single [
    .funDecl (.mk (.fixed "read") .normal false [] [.ret (.num 7)]),
    .funDecl (.mk (.fixed "register") .normal false ["fn"] [.ret (.call (.var "fn") [])]),
    .decl .const "hidden" init,
    .decl .const "result" (.call (.var "register") [.var arg]),
    .throw (.var "result")]

private def numeric (flag : Bool) (arg : Expr) : Program :=
  Program.single [
    .funDecl (.mk (.fixed "id") .normal false ["x"] [.ret (.var "x")]),
    .decl .const "hidden" (.bool flag),
    .decl .const "result" (.call (.var "id") [arg]),
    .throw (.var "result")]

private def hiddenCell {p} (link : CheckedLink p World.probe []) : Except String Addr := do
  let [(_, env)] := link.linked | throw "expected a single module"
  let some cell := env.vars.lookup "hidden" | throw "missing private binding"
  return cell

local instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def compareNumbers {p q} (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) :
    Except String Addr := do
  let hidden ← hiddenCell l
  unless hidden == (← hiddenCell r) do throw "moved private binding"
  let a ← MachinePrivate.ending (n := 85) (← MachinePrivate.request l 98 1) hidden
  let b ← MachinePrivate.ending (n := 85) (← MachinePrivate.request r 98 1) hidden
  let _ ← MachinePrivate.compare a b hidden (.bool true)
  return hidden

private def compareDispatch {p q} (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) :
    Except String Addr := do
  let hidden ← hiddenCell l
  unless hidden == (← hiddenCell r) do throw "moved private binding"
  let ⟨a, _⟩ ← MachineDirectCall.locate l 85 1
  let ⟨b, _⟩ ← MachineDirectCall.locate r 85 1
  let _ ← MachinePrivate.checkPair hidden a b
  let some _ := StateMatch.probe b.atCall (a.atCall.assign hidden (.bool true))
    | throw "changed callback state"
  return hidden

private def testNumbers : IO Unit := do
  let p := numeric false (.num 2)
  let q := numeric true (.binary .add (.num 1) (.num 1))
  let l ← IO.ofExcept (checkLink p)
  let r ← IO.ofExcept (checkLink q)
  let hidden ← IO.ofExcept (compareNumbers l r)
  for (program, flag) in [(p, false), (q, true)] do
    let .throw (.num 2) t := Machine.runProgram World.probe [] 100 program
      | throw (IO.userError "lost numeric result")
    unless (t.cellAt hidden).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong private initializer")
  for arg in [Expr.binary .add (.num 1) (.num 2), .call (.var "id") [.num 2]] do
    let other ← IO.ofExcept (checkLink (numeric true arg))
    if (compareNumbers l other).isOk then throw (IO.userError "accepted unequal or nested call argument")

public def main : IO Unit := do
  testNumbers
  let l ← IO.ofExcept (checkLink (program (.bool false)))
  let r ← IO.ofExcept (checkLink (program (.bool true)))
  let hidden ← IO.ofExcept (compareDispatch l r)
  for flag in [false, true] do
    let .throw (.num 7) final := Machine.runProgram World.probe [] 100 (program (.bool flag))
      | throw (IO.userError "lost callback or suffix")
    unless (final.cellAt hidden).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong private cell")
  let changed ← IO.ofExcept (checkLink (program (.bool true) "hidden"))
  if (compareDispatch l changed).isOk then throw (IO.userError "accepted changed dispatch argument")
  let host := program (.prim (.globalRef "flag") [])
  let .unknown (.unansweredHostRef (.binding "flag")) _ := Machine.runProgram World.probe [] 100 host
    | throw (IO.userError "expected an unanswered prefix read")
  if (compareDispatch l (← IO.ofExcept (checkLink host))).isOk then
    throw (IO.userError "accepted an interacting prefix")
