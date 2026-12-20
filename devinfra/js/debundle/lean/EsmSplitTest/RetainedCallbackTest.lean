module

import EsmSplit.CoreJS.Callback.CallbackInitialization
import EsmSplit.CoreJS.Callback.CallbackReentry
import EsmSplit.CoreJS.ThrowingRegistration

public section

open CoreJS CoreJS.RetainedCallback

private def checkThrow (early : Bool) : IO Unit := do
  let .throw (.str "registration failed") saved := ThrowingRegistration.startup original early
    | throw (IO.userError "expected registration to throw")
  let .ok (.bool value) _ := ThrowingRegistration.callSaved 8 saved
    | throw (IO.userError "lost the reader after throw")
  unless value == early do throw (IO.userError "incorrect write order at throw")
  let .fuel := ThrowingRegistration.callSaved 7 saved
    | throw (IO.userError "reader returned without finishing its return frames")
  unless CallbackReentry.firstReply (CallbackReentry.run original 2 0 early) == some early do
    throw (IO.userError "reentry missed the write order")

private def checkTDZ (propagate : Bool) : IO Unit := do
  let w := CallbackInitialization.host propagate
  let .ok (.handle 0) t := CallbackInitialization.handReader (initialState w 2 [])
    | throw (IO.userError "reader was not handed over")
  match Machine.converse 8 hostCode [] (.host "register" (.prim .undef) [.handle 0] false) t with
  | .throw (.error .reference message) saved =>
    unless propagate && message == CallbackInitialization.message &&
        saved.cellAt ⟨1, 0⟩ == some ⟨none, true⟩ do
      throw (IO.userError "wrong TDZ error or initialized after throw")
  | .ok .undef saved =>
    if propagate then throw (IO.userError "swallowed TDZ error")
    let .ok .normal next := initializeValue owner saved
      | throw (IO.userError "declaration did not resume")
    let .ok (.bool false) _ := Machine.converse 8 hostCode [] (.host "later" (.prim .undef) [] false) next
      | throw (IO.userError "retained callback did not observe initialization")
  | _ => throw (IO.userError "unexpected TDZ result")

def main : IO Unit := do
  checkThrow false
  checkThrow true
  checkTDZ false
  checkTDZ true

end
