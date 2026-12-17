module

import Operations.MachineReadArgument

open CoreJS CoreJS.Machine EsmSplit.Approaches.Operations.MachineReadArgument

private def exercise (abrupt : Bool) : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let fn : Addr := ⟨3, 0⟩
  let env : Env := { vars := [("first", src), ("keep", fn), ("other", fn), ("hidden", src)], this := .undef }
  let start := { initialState World.probe 3 [] with
    region := 3, cells := #[#[], #[⟨some (.str "old"), true⟩], #[], #[⟨none, true⟩]] }
  let keep := Expr.func (.mk (.fixed "") .normal false ["saved", "ignored"] [.ret (.var "saved")])
  let .ok (.val callee) ready := Machine.run 64 (.expr env keep, []) start
    | throw (IO.userError "failed to create the callee")
  let .ok () s := initVar env "keep" callee ready
    | throw (IO.userError "failed to install the callee")
  let writer := Expr.func (.mk (.fixed "") .normal false [] [
    .expr (.assign (.var "other") (.num 9)),
    if abrupt then .throw (.str "stop") else .ret (.num 1)])
  let tail := [Expr.call writer []]
  let some hit := check s 2 src env "keep" "first" tail
    | throw (IO.userError "rejected the independent writer")
  let closed := env.capture (freeExprs tail)
  unless closed.vars.lookup "other" == some fn && (closed.vars.lookup "first").isNone do
    throw (IO.userError "wrong tail capture")
  let .isTrue names := (inferInstance : Decidable
    ((freeExprs tail).all (fun x => decide (closed.vars.lookup x = env.vars.lookup x)) = true))
    | throw (IO.userError "tail lost a live binding")
  have agree : Agree (freeExprs tail) closed env :=
    ⟨rfl, rfl, fun x hx => of_decide_eq_true (List.all_eq_true.mp names x hx)⟩
  let stack := [Frame.exprStmt]
  let call := Expr.call (.var "keep") (.var "first" :: tail)
  have _same := hit.run agree stack 122
  let last ← match abrupt, hit.rest closed stack 122 s with
    | false, .ok (.flow .normal) t | true, .throw (.str "stop") t => pure t
    | _, _ => throw (IO.userError "wrong continuation or lost throw")
  unless last.cellAt fn == some ⟨some (.num 9), true⟩ do
    throw (IO.userError "lost the write before the return or throw")
  match abrupt, Machine.run 128 (.expr env call, []) s with
  | false, .ok (.val (.str "old")) _ | true, .throw (.str "stop") _ => pure ()
  | _, _ => throw (IO.userError "re-read the overwritten callee or lost the saved value")
  if (check s 2 src env "keep" "first" [.var "hidden"]).isSome then
    throw (IO.userError "accepted a second spelling of the source")
  if (check s 2 src env "keep" "first" [.prim .awaitValue [.num 1]]).isSome then
    throw (IO.userError "accepted an observable saved scope")

public def main : IO Unit := do
  exercise false
  exercise true
