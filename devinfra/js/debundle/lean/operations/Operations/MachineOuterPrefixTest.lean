module

import Operations.Graph
import Operations.MachineOuterPrefix
import EsmSplit.CoreJS.StateMatch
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
    {raises : Bool} {row : LinkedUnit} {id stmt env} {s : State World.probe}
    (before : Prefix (dispatch raises) 100 l [row, (id, stmt, env)] s) (result : Addr) : IO Unit := do
  match ran : run (dispatch raises) 100 [row] s with
  | .ok () prior =>
    have ready := before.step ran
    have moved := ready.transfer links r
    let .ok old _ := readVar env "second" l.ready | throw (IO.userError "missing original callee")
    match found : inspectStmt 100 env stmt {prior with region := id + 1} with
    | .atCall site spare t =>
      have left := (ready.hit found).factor
      have right := (moved.hit found).factor
      have _same := left.trans right.symm
      unless site.callee != old && site.args == [.num 8] && spare == 90 do
        throw (IO.userError "second call missed the callback write or the intervening declaration")
      let .ok (.num 0) _ := Machine.call spare old .undef site.args t
        | throw (IO.userError "stale callee control changed")
      let .ok () a := schedule (dispatch raises) 100 l | throw (IO.userError "source stopped")
      let .ok () b := schedule (dispatch raises) 100 r | throw (IO.userError "target stopped")
      unless (StateMatch.probe a b).isSome && a.cellAt result == some ⟨some (.num 9), false⟩ do
        throw (IO.userError "wrong result after reentry")
    | _ => throw (IO.userError "lost second request")
  | _ => throw (IO.userError "intervening declaration stopped")

private def exercise {p q : Program} (links : OrderedLinks p q)
    (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) (raises : Bool) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry l.linked)
  let some first := cells.lookup "first" | throw (IO.userError "missing first binding")
  let some result := cells.lookup "result" | throw (IO.userError "missing last binding")
  match rows : executableUnits l with
  | [(id, stmt, env), row, (j, next, scope)] =>
    have initial : Prefix (dispatch raises) 100 l [(id, stmt, env), row, (j, next, scope)] l.ready := by
      rw [← rows]
      exact Prefix.start _ _ (by decide)
    match found : inspectStmt 100 env stmt {l.ready with region := id + 1} with
    | .atCall site spare s =>
      have hit := initial.hit found
      let .isTrue enough := (inferInstance : Decidable (3 ≤ spare)) | throw (IO.userError "short call")
      match reply : dispatch raises spare site.callee .undef site.args s with
      | .ok v t =>
        match stored : site.use.accept v t with
        | .ok flow u =>
          have after := hit.returned enough reply stored
          have _suffix := after.factor
          if raises then throw (IO.userError "expected callback throw")
          checkNext links r after result
        | _ => throw (IO.userError "first assignment failed")
      | .throw e t =>
        have _left := hit.thrown enough reply
        have _right := (hit.transfer links r).thrown enough reply
        let .ok old _ := readVar scope "second" l.ready | throw (IO.userError "missing callee")
        let .ok changed _ := readVar scope "second" t | throw (IO.userError "lost callee")
        unless raises && e == .num 42 && old != changed && t.cellAt first == some ⟨none, false⟩ &&
            t.cellAt result == some ⟨none, false⟩ do throw (IO.userError "bad throw state")
        for out in [schedule (dispatch raises) 100 l, schedule (dispatch raises) 100 r] do
          let .throw (.num 42) final := out | throw (IO.userError "resumed after a throw")
          unless (StateMatch.probe t final).isSome do throw (IO.userError "lost pre-throw state")
      | _ => throw (IO.userError "first dispatch stopped")
    | _ => throw (IO.userError "missing first request")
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
