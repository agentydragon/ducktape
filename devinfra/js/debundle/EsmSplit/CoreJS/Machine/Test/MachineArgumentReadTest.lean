module

import EsmSplit.CoreJS.Machine.MachineArgumentRead
import EsmSplit.CoreJS.Footprint.HeapGraph

open CoreJS

/-- A different lexical name points at the same cell. A nested call through
the tail overwrites it. The outer call returns its already-read first argument;
a throwing tail skips the outer call but keeps the write. -/
private def overwrite (abrupt : Bool) : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let env : Env := { vars := [("first", src), ("other", src)], this := .undef }
  let s := { initialState World.probe 1 [] with cells := #[#[], #[⟨some (.str "old"), true⟩]] }
  let writer := Expr.func (.mk (.fixed "") .normal false [] [
    .expr (.assign (.var "other") (.str "new")),
    if abrupt then .throw (.str "stop") else .ret (.var "other")])
  let keep := Expr.func (.mk (.fixed "") .normal false ["saved", "ignored"] [.ret (.var "saved")])
  let call := Expr.call keep [.var "first", .call writer []]
  let last ← match abrupt, Machine.run 128 (.expr env call, []) s with
    | false, .ok (.val (.str "old")) t | true, .throw (.str "stop") t => pure t
    | _, _ => throw (IO.userError "lost the saved argument or caught the tail exception")
  let .ok (.str "new") _ := readVar env "first" last
    | throw (IO.userError "tail did not overwrite the aliased binding")

/-- Both stacks resume with the old head value after the source is overwritten.
Only the real stack retains the source cell: await saves the pending argument
frame with its whole lexical scope. Capturing just the tail's free names would
therefore change the heap edges of an await handler. -/
private def pausedScope : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let env : Env := { vars := [("first", src)], this := .undef }
  let tail : List Expr := [.prim .awaitValue [.num 1]]
  let s := { initialState World.probe 1 [] with cells := #[#[], #[⟨some (.str "old"), true⟩]] }
  let check (c : Machine.Config) (retainsSource : Bool) : IO Unit := do
    let .ok (.paused (.num 1) k) t := Machine.run 32 c s | throw (IO.userError "expected await")
    unless (k.flatMap Frame.nodes).contains (.cell src) == retainsSource do
      throw (IO.userError "wrong source cell retention at await")
    let .ok () changed := writeCell src (.str "new") t | throw (IO.userError "overwrite failed")
    let .ok (.vals [.str "old", .num 1]) _ := Machine.run 32 (.ret (.val (.num 1)), k) changed
      | throw (IO.userError "resume did not use the saved head and the fulfilled value")
  check (.args env (.var "first" :: tail), []) true
  check (.args (env.capture (freeExprs tail)) tail, [.argTail [.str "old"]]) false

public def main : IO Unit := do
  overwrite false
  overwrite true
  pausedScope
