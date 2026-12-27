module

import PageStartup.Page
import CoreJS.Machine.Basic

public section

open CoreJS

private def world := PageStartup.page "https://example.test" {}

private def eval (expr : Expr) : M world Val :=
  Machine.run 200 (.expr ⟨[], .undef, none⟩ expr, []) >>= Machine.Ret.val?

private def newObserver (callback : Expr) : M world Val :=
  eval (.new (.get (.host (.embedder "window")) (.str "MutationObserver")) [callback])

private def callback : Expr :=
  .func (.mk (.fixed "onMutation") .normal false [] [.throw (.str "callback ran during setup")])

private def observe (observer : Val) (target : Val) (options : Expr) : M world Val := do
  let call := Machine.call 200
  let method ← getProp call observer (.str "observe")
  call method observer [target, ← eval options]

private def characterData : Expr :=
  .obj [.init (.str "characterData") (.bool true)]

private def startup : M world (List Val) := do
  let first ← newObserver callback
  let second ← newObserver callback
  let document := Val.host (.embedder "document")
  let div ← eval (.callMethod (.host (.embedder "document")) (.str "createElement") [.str "div"])
  let text ← eval (.callMethod (.host (.embedder "document")) (.str "createTextNode") [.str ""])
  let result ← observe first document characterData
  let _ ← observe first document characterData
  let _ ← observe second div characterData
  let _ ← observe second text characterData
  return [first, second, div, text, result]

private def throwsThenRegisters : M world Val := do
  let observer ← newObserver callback
  let getter := Func.mk (.fixed "subtree") .normal false [] [.throw (.str "getter threw")]
  let options := .obj [.init (.str "characterData") (.bool true), .getter (.str "subtree") getter]
  match ← attempt (observe observer (.host (.embedder "document")) options) with
  | .error (.str "getter threw") => observe observer (.host (.embedder "root")) characterData
  | _ => unknown "observe lost the options getter's exception"

def main : IO Unit := do
  let initial := {initialState world 1 [] with region := 1}
  match startup initial with
  | .ok values state =>
    unless values == [.host (.embedder "dom.mutationObserver.0"), .host (.embedder "dom.mutationObserver.1"), .host (.embedder "dom.element.0"),
        .host (.embedder "dom.textNode.0"), .undef] &&
        state.world.state.base.base.mutationObservers.callbacks.size == 2 &&
        state.world.state.base.base.mutationObservers.observations ==
          [("dom.mutationObserver.1", "dom.textNode.0"), ("dom.mutationObserver.1", "dom.element.0"),
            ("dom.mutationObserver.0", "document")] do
      throw (IO.userError "MutationObserver setup lost an identity, callback or registration")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "MutationObserver setup did not return normally")
  match newObserver (.num 1) initial with
  | .throw _ state =>
    unless state.world.state.base.base.mutationObservers.callbacks.isEmpty do
      throw (IO.userError "invalid MutationObserver callback allocated an observer")
  | _ => throw (IO.userError "MutationObserver accepted a non-callable callback")
  match throwsThenRegisters initial with
  | .ok .undef state =>
    unless state.world.state.base.base.pending.isEmpty &&
        state.world.state.base.base.mutationObservers.observations == [("dom.mutationObserver.0", "root")] do
      throw (IO.userError "throwing options getter left a registration or pending request")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "MutationObserver did not recover from a throwing options getter")
  let unsupported := do
    let observer ← newObserver callback
    observe observer (.host (.embedder "document")) (.obj [.init (.str "childList") (.bool true)])
  match unsupported initial with
  | .unknown _ state =>
    unless state.world.state.base.base.pending.isEmpty && state.world.state.base.base.mutationObservers.observations.isEmpty do
      throw (IO.userError "unsupported options left a registration or pending request")
  | _ => throw (IO.userError "MutationObserver registered unsupported options")
  let unallocated := do
    let observer ← newObserver callback
    observe observer (.host (.embedder "dom.textNode.0")) characterData
  match unallocated initial with
  | .unknown _ state =>
    unless state.world.state.base.base.mutationObservers.observations.isEmpty do
      throw (IO.userError "an unallocated text node left a registration")
  | _ => throw (IO.userError "MutationObserver accepted an unallocated text node")

end
