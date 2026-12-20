module

import Operations.Machine.ReadArgument

open CoreJS CoreJS.Machine EsmSplit.Approaches.Operations.MachineReadArgument

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def exercise (abrupt : Bool) : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let fn : Addr := ⟨3, 0⟩
  let env : Env := { vars := [("first", src), ("keep", fn), ("other", fn), ("hidden", src)], this := .undef }
  let start := { initialState World.probe 3 [] with
    region := 3, cells := #[#[], #[⟨some (.str "old"), true⟩], #[⟨none, false⟩], #[⟨none, true⟩]] }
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
  let stack := [Frame.exprStmt]
  let call := Expr.call (.var "keep") (.var "first" :: tail)
  let dest : Addr := ⟨2, 0⟩
  let other : Env := { vars := [("copy", dest), ("renamed", src)], this := .undef }
  let some a := argumentAlias? 2 other "copy" "renamed"
    | throw (IO.userError "rejected a local destination and renamed source")
  have _local := alias_local (w := World.probe) (kind := .const) a 120
  if (argumentAlias? 3 other "copy" "renamed").isSome then
    throw (IO.userError "accepted a destination outside the local region")
  let alias : LinkedUnit := (1, .decl .const "copy" (.var "renamed"), other)
  let invoke : LinkedUnit := (2, .expr call, env)
  let suffix : List LinkedUnit := [(0, .throw (.var "copy"), other)]
  match checkAliasReplay s 120 invoke alias with
  | some ⟨same⟩ =>
    if abrupt then throw (IO.userError "certified a throwing call")
    have _withSuffix := same suffix
    let .throw (.str "old") _ := Machine.runUnits 128 (invoke :: alias :: suffix) s
      | throw (IO.userError "suffix did not see the copied value")
    pure ()
  | none => unless abrupt do throw (IO.userError "rejected an independent callback")
  let overwrite : LinkedUnit := (2, .expr (.assign (.var "first") (.num 0)), env)
  if (checkAliasReplay s 120 overwrite alias).isSome then
    throw (IO.userError "accepted a write to the alias source")
  let before := Machine.runUnits 128 [alias, invoke] s
  let after := Machine.runUnits 128 [invoke, alias] s
  match abrupt, before, after with
  | false, .ok () u, .ok () v =>
    for final in [u, v] do
      unless final.cellAt dest == some ⟨some (.str "old"), false⟩ &&
          final.cellAt fn == some ⟨some (.num 9), true⟩ do
        throw (IO.userError "lost the alias value or callback write")
  | true, .throw (.str "stop") u, .throw (.str "stop") v =>
    unless u.cellAt dest == some ⟨some (.str "old"), false⟩ && v.cellAt dest == some ⟨none, false⟩ do
      throw (IO.userError "reordered a throw past the alias")
  | _, _, _ => throw (IO.userError "incorrect call/alias result")
  for fuel in [:129] do
    have _same := hit.captured stack fuel
    match Machine.run fuel (.expr env call, stack) s, hit.rest closed stack (fuel - 6) s with
    | .fuel, .fuel => pure ()
    | .ok (.flow .normal) _, .ok (.flow .normal) _ => pure ()
    | .throw (.str "stop") _, .throw (.str "stop") _ => pure ()
    | _, _ => throw (IO.userError s!"tail outcome diverged at fuel {fuel}")
    have _stmt := hit.statement fuel
    match Machine.execStmt fuel env (.expr call) s, hit.rest closed stack (fuel - 7) s with
    | .fuel, .fuel => pure ()
    | .ok .normal _, .ok (.flow .normal) _ => pure ()
    | .throw (.str "stop") _, .throw (.str "stop") _ => pure ()
    | _, _ => throw (IO.userError s!"statement outcome diverged at fuel {fuel}")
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
