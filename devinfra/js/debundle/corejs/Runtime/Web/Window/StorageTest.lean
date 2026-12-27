module

import CoreJS.Machine.Basic
import CoreJS.Runtime.Web.Window.Storage

public section

open CoreJS

private def world (initial : WindowStorage.State) : World :=
  WindowStorage.premises.startupWorld {
    σ := WindowStorage.State
    init := initial
    step := fun name receiver args state => ((World.probe.step name receiver args ()).1, state)
    talk := fun message state =>
      (WindowStorage.talk message state).getD ((World.probe.talk message ()).1, state)
    hostObject := fun | .embedder name => WindowStorage.objectIdentity name | _ => none }

private def localArea : Expr := .prim (.globalRef "localStorage") []

private def sessionArea : Expr := .get (.host (.embedder "window")) (.str "sessionStorage")

private def getItem (area key : Expr) : Expr := .callMethod area (.str "getItem") [key]

private def expect (actual expected : Expr) (label : String) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str (.text label)))

def main : IO Unit := do
  let empty : WindowStorage.State := { localStorage := some [], sessionStorage := some [] }
  let key := Expr.str "theme"
  let statements := [
    expect localArea (.get (.host (.embedder "window")) (.str "localStorage")) "Window and global identities",
    expect (.get localArea (.str "getItem")) (.get sessionArea (.str "getItem")) "shared method identity",
    expect (getItem localArea key) .null "missing key in empty storage",
    expect (.callMethod localArea (.str "setItem") [key, .str "light"]) .undef "setItem return value",
    expect (getItem sessionArea key) .null "local write leaked into session storage",
    .expr (.callMethod sessionArea (.str "setItem") [key, .str "system"]),
    .expr (.callMethod localArea (.str "setItem") [key, .str "dark"]),
    expect (getItem localArea key) (.str "dark") "setItem did not overwrite",
    expect (.callMethod localArea (.str "removeItem") [key]) .undef "removeItem return value",
    expect (getItem localArea key) .null "removeItem did not remove",
    expect (getItem sessionArea key) (.str "system") "local removal changed session storage",
    .expr (.callMethod localArea (.str "setItem") [.num 7, .bool true]),
    expect (getItem localArea (.str "7")) (.str "true") "primitive DOMString conversion"]
  match Machine.runProgram (world empty) [] 1000 (.single statements) with
  | .ok .. => pure ()
  | .throw (.str label) _ => throw (IO.userError (label.toString?.getD "Web Storage assertion failed"))
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "Web Storage operations on empty areas failed")

  let initial : WindowStorage.State := { localStorage := some [("theme", "light")] }
  match Machine.runProgram (world initial) [] 1000
      (.single [expect (getItem localArea key) (.str "light") "hand-authored initial value"]) with
  | .ok .. => pure ()
  | _ => throw (IO.userError "Web Storage lost the hand-authored initial value")
  match Machine.runProgram (world initial) [] 1000 (.single [.expr (getItem sessionArea key)]) with
  | .unknown (.world "Storage call requires an explicit initial area") _ => pure ()
  | _ => throw (IO.userError "Web Storage treated an unspecified area as empty")

end
