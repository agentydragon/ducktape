module

import EsmSplit.CoreJS.Machine

public section

open CoreJS

private def performHost : Request → M World.probe Told :=
  perform (Machine.call 8) (fun fn args => Machine.construct 8 fn fn args) hostCode []

private def request (handle : WVal) : M World.probe Told :=
  performHost (.call handle (.prim .undef) [])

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

/-- Both objects already exist when the host guesses the second slot. After
handoff, a write through the first slot must be visible only to its alias. -/
private def objectIdentity : IO Unit := do
  let empty : Obj := { proto := none, props := [] }
  let start := { initialState World.probe 1 [] with region := 1 }
  let .ok a s := alloc empty start | throw (IO.userError "first allocation failed")
  let .ok b s := alloc empty s | throw (IO.userError "second allocation failed")
  unless a != b do throw (IO.userError "expected distinct allocations")
  let .ok (.handle first) s := toW (.obj a) s | throw (IO.userError "missing first handle")
  let key := WVal.prim (.str "changed")
  let write := fun k => performHost (.set (.handle k) key (.prim (.bool true)))
  let guessed := s.world.handed.size
  let .unknown (.model "the world names an object it was not handed") _ := write guessed s
    | throw (IO.userError "accepted a write using an unhanded handle")
  let .ok obj s := fromW (.handle first) s | throw (IO.userError "first handle did not resolve")
  let .ok (.handle second) s := toW (.obj b) s | throw (IO.userError "missing second handle")
  let .ok (.handle alias) s := toW obj s | throw (IO.userError "alias handoff failed")
  unless first == alias && first != second && second == guessed && s.world.handed.size == 2 do
    throw (IO.userError "handle table failed to distinguish identity from equal contents")
  let .ok _ s := write first s | throw (IO.userError "handed write failed")
  let .ok (.value (.prim (.bool true))) s := performHost (.get (.handle alias) key) s
    | throw (IO.userError "alias missed the write")
  let .ok (.value (.prim .undef)) s := performHost (.get (.handle second) key) s
    | throw (IO.userError "write leaked to the other object")
  let .ok _ _ := write guessed s | throw (IO.userError "same write failed after handoff")

def main : IO Unit := do
  objectIdentity
  match handoffs { initialState World.probe 1 [] with region := 1 } with
  | .ok () s =>
    unless s.world.handed.size == 2 do
      throw (IO.userError "handing over the reader twice added a duplicate slot")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "callback handoff did not complete")

end
