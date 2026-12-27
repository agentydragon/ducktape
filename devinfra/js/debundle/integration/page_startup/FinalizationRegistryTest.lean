module

import PageStartup.Page
import CoreJS.Machine.Basic

public section

open CoreJS

private def world := PageStartup.page "https://example.test" {}

private def eval (expr : Expr) : M world Val :=
  Machine.run 100 (.expr ⟨[], .undef, none⟩ expr, []) >>= Machine.Ret.val?

private def newRegistry (callback : Expr) : M world Val := do
  let ctor ← readHostRef (.binding "FinalizationRegistry")
  let closure ← eval callback
  Machine.construct 100 ctor ctor [closure]

private def callback : Expr :=
  .func (.mk (.fixed "cleanup") .normal false [] [.throw (.str "cleanup ran during construction")])

private def startup : M world (List Val) := do
  let first ← newRegistry callback
  let second ← newRegistry callback
  let state ← getState
  let kind ← lift (unop state .typeof first)
  let same ← lift (binop .strictEq first first world.hostObject)
  let distinct ← lift (binop .strictNe first second world.hostObject)
  let absent ← getProp (Machine.call 100) first (.str "finalizeAllImmediately")
  return [kind, same, distinct, absent]

def main : IO Unit := do
  let initial := {initialState world 1 [] with region := 1}
  match startup initial with
  | .ok values state =>
    unless values == [.str "object", .bool true, .bool true, .undef] &&
        state.world.state.base.base.finalizationRegistries.callbacks.size == 2 do
      throw (IO.userError "FinalizationRegistry did not retain distinct registries and their callbacks")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "FinalizationRegistry did not return normally")
  match newRegistry (.num 1) initial with
  | .throw _ state =>
    unless state.world.state.base.base.finalizationRegistries.callbacks.isEmpty do
      throw (IO.userError "invalid cleanup callback allocated a registry")
  | _ => throw (IO.userError "FinalizationRegistry accepted a non-callable callback")
  let registration := do
    let registry ← newRegistry callback
    getProp (Machine.call 100) registry (.str "register")
  match registration initial with
  | .unknown _ _ => pure ()
  | _ => throw (IO.userError "FinalizationRegistry registration escaped the modeled subset")

end
