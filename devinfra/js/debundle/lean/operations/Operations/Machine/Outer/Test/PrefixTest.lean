module

import Operations.Graph
import Operations.Machine.Outer.Lexical
import EsmSplit.CoreJS.Equivalence.StateMatch
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MachineOuter

private def dispatch (raises : Bool) (fuel : Nat) : Call World.probe := fun callee this args => do
  unless fuel == 90 && this == .undef do unknown "wrong call budget or receiver"
  match args with
  | [.obj callback] => Machine.call fuel (.obj callback) .undef [.bool raises]
  | [.num 8] => Machine.call fuel callee this args
  | _ => unknown "wrong argument"

private def checkNext {p q : Program} {l : CheckedLink p World.probe []}
    (links : OrderedLinks p q) (r : CheckedLink q World.probe [])
    (ok : (executableUnits l).all (fun u => supported u.stmt) = true)
    {raises : Bool} {row : LinkedUnit} {id stmt env} {s : State World.probe}
    (before : Prefix (dispatch raises) 100 l [row, (id, stmt, env)] s) (result : Addr) : IO Unit := do
  match ran : run (dispatch raises) 100 [row] s with
  | .ok () prior =>
    have ready := before.step ran
    let some ⟨next, checked⟩ := (directInitializer? prior (id, stmt, env)).attach
      | throw (IO.userError "second initializer did not resolve after the intervening row")
    have _both := ready.lexicalReplies (n := 87) links r ok checked
    have moved := ready.transfer links r
    let .ok old _ := readVar env "second" l.ready | throw (IO.userError "missing original callee")
    match found : inspectStmt 100 env stmt {prior with region := id + 1} with
    | .atCall site spare t =>
      have left := (ready.hit found).factor
      have right := (moved.hit found).factor
      have _same := left.trans right.symm
      unless next.callee == site.callee && next.argument == .num 8 && next.result == result &&
          site.callee != old && site.args == [.num 8] && spare == 90 do
        throw (IO.userError "second call missed the callback write or the intervening declaration")
      let .ok (.num 0) _ := Machine.call spare old .undef site.args t
        | throw (IO.userError "stale callee control changed")
      let .ok () a := schedule (dispatch raises) 100 l | throw (IO.userError "source stopped")
      unless a.cellAt result == some ⟨some (.num 9), false⟩ do throw (IO.userError "wrong result after reentry")
      for out in [schedule (dispatch raises) 100 r, linkedRun p [] (dispatch raises) 100,
          linkedRun q [] (dispatch raises) 100] do
        let .ok () b := out | throw (IO.userError "linked run stopped")
        unless (StateMatch.probe a b).isSome do throw (IO.userError "linked state changed after reentry")
    | _ => throw (IO.userError "lost second request")
  | _ => throw (IO.userError "intervening declaration stopped")

private def exercise {p q : Program} (links : OrderedLinks p q)
    (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) (raises : Bool) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry l.linked)
  let some first := cells.lookup "first" | throw (IO.userError "missing first binding")
  let some result := cells.lookup "result" | throw (IO.userError "missing last binding")
  let .isTrue ok := (inferInstance : Decidable ((executableUnits l).all (fun u => supported u.stmt) = true))
    | throw (IO.userError "unsupported active statement")
  match rows : executableUnits l with
  | [(id, stmt, env), row, (j, next, scope)] =>
    have initial : Prefix (dispatch raises) 100 l [(id, stmt, env), row, (j, next, scope)] l.ready := by
      rw [← rows]
      exact Prefix.start _ _ (by decide)
    if (directInitializer? l.ready (j, next, scope)).isSome then
      throw (IO.userError "accepted the second initializer before its argument was bound")
    let some ⟨site, checked⟩ := (directInitializer? l.ready (id, stmt, env)).attach
      | throw (IO.userError "missing first request")
    have contract := initial.lexicalReplies (n := 87) links r ok checked
    match reply : dispatch raises 90 site.callee .undef [site.argument] {l.ready with region := site.id + 1} with
    | .ok v t =>
      if raises then throw (IO.userError "expected callback throw")
      have after := (contract.1 v t reply).1
      have _suffix := after.factor
      checkNext links r ok after result
    | .throw e t =>
      have _both := contract.2
      let .ok old _ := readVar scope "second" l.ready | throw (IO.userError "missing callee")
      let .ok changed _ := readVar scope "second" t | throw (IO.userError "lost callee")
      unless raises && e == .num 42 && old != changed && t.cellAt first == some ⟨none, false⟩ &&
          t.cellAt result == some ⟨none, false⟩ do throw (IO.userError "bad throw state")
      for out in [schedule (dispatch raises) 100 l, schedule (dispatch raises) 100 r,
          linkedRun p [] (dispatch raises) 100, linkedRun q [] (dispatch raises) 100] do
        let .throw (.num 42) final := out | throw (IO.userError "resumed after a throw")
        unless (StateMatch.probe t final).isSome do throw (IO.userError "lost pre-throw state")
    | _ => throw (IO.userError "first dispatch stopped")
  | _ => throw (IO.userError "expected two calls around an ordinary declaration")

public def main : IO Unit := do
  let source := "function invoke(fn) { return fn(false); } function second(n) { return 0; } " ++
    "function replacement(n) { return n + 1; } " ++
    "function update(fail) { second = replacement; if (fail) throw 42; return 7; } " ++
    "export const first = invoke(update); const arg = first + 1; export const result = second(arg);"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] file.name input)
  let op := Operation.move ⟨state.entry, "functions.mjs", [0, 1, 2, 3], .exact []⟩
  match accepted : state.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "missing ordered evidence")
    let l ← IO.ofExcept (checkLink state.installed)
    let r ← IO.ofExcept (checkLink moved.layout.installed)
    for raises in [false, true] do
      exercise (GraphState.apply_orderedLinks accepted ordered) l r raises
