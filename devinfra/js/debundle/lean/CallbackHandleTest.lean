module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def request (handle : WVal) : M World.probe Told :=
  perform (callFn 4) (construct 4) hostCode [] (.call handle (.prim .undef) [])

/-- Both callbacks initially return false. After the write, substituting
the newest valid handle for the saved one silently returns a stale answer. -/
private def handoffs : M World.probe Unit := do
  let env ← declare ⟨[], .undef, none⟩ [("live", ⟨some (.bool false), true⟩)]
  let callback (body : Expr) := Func.mk (.fixed "") .arrow false [] [.ret body]
  let reader ← makeFunc env (callback (.var "live"))
  let other ← makeFunc env (callback (.bool false))
  let first ← toW reader
  let .value (.prim (.bool false)) ← request first | unknown "initial reader call failed"
  let last ← toW other
  let .value (.prim (.bool false)) ← request last | unknown "second callback disagreed before the write"
  let (.handle 0, .handle 1, .handle 0) := (first, last, ← toW reader)
    | unknown "expected distinct handles and reuse of the original slot"
  writeVar env "live" (.bool true)
  let .value (.prim (.bool true)) ← request first | unknown "the saved handle missed the write"
  let .value (.prim (.bool false)) ← request last | unknown "the wrong handle returned the live value"
  pure ()

def main : IO Unit :=
  match handoffs { initialState World.probe 1 [] with region := 1 } with
  | .ok () s =>
    unless s.world.handed.size == 2 do
      throw (IO.userError "handing over the reader twice added a duplicate slot")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "callback handoff did not complete")

end
