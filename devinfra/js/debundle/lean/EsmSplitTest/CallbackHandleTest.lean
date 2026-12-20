module

import EsmSplit.CoreJS.Callback.CallbackHandle
import EsmSplit.CoreJS.ExternalCall
import EsmSplit.CoreJS.Machine.Machine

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

/-- Log the actual slot sent by the machine. The final request uses a
later alias of the original object, after another object was appended. -/
private abbrev echo : World where
  σ := List Nat
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  talk := fun
    | .host "echo" (.prim .undef) [.handle k] false, log => (.done (.handle k), log ++ [k])
    | .host "fail" (.prim .undef) [.handle k] false, log => (.throw (.handle k), log ++ [k])
    | .host "alias" (.prim .undef) [.handle k] false, log => (.done (.handle 2), log ++ [k])
    | _, log => (.unknown "unexpected handoff", log)

private def duplicateSlots : IO Unit := do
  let empty : Obj := { proto := none, props := [] }
  let start := { initialState echo 1 [] with region := 1 }
  let .ok a s := alloc empty start | throw (IO.userError "missing original object")
  let .ok b s := alloc empty s | throw (IO.userError "missing second object")
  let .ok c s := alloc empty s | throw (IO.userError "missing new object")
  let seeded : State echo := { s with world := { s.world with handed := #[b, a, a] } }
  let .isTrue alias := (inferInstance : Decidable (seeded.world.handed[2]? = some a))
    | throw (IO.userError "missing duplicate slot")
  let ⟨first, reused, ⟨sent, info⟩⟩ := CallbackHandle.send seeded a
  let .isTrue route := (inferInstance : Decidable (ExternalCall.eligible seeded "echo" .undef [.obj a] = true))
    | throw (IO.userError "echo did not use the host conversation")
  have _dispatch := ExternalCall.machine_one route sent 1
  have old := info.keptLookup alias
  unless first == 1 && reused.world.handed == #[b, a, a] do
    throw (IO.userError "conversion did not reuse the first matching slot")
  let .fuel := Machine.call 1 (.host "echo") .undef [.obj a] seeded
    | throw (IO.userError "host replied without a conversation tick")
  let .ok (.obj original) t := Machine.call 2 (.host "echo") .undef [.obj a] seeded
    | throw (IO.userError "missing echo")
  unless original == a && t.world.state == [1] && t.world.handed == #[b, a, a] do
    throw (IO.userError "echo confused the canonical slot and its alias")
  let ⟨next, appended, ⟨_, fresh⟩⟩ := CallbackHandle.send reused c
  have _preserved := fresh.keptLookup old
  unless next == 3 && appended.world.handed == #[b, a, a, c] do
    throw (IO.userError "fresh conversion overwrote an existing slot")
  let .throw (.obj thrown) u := Machine.call 2 (.host "fail") .undef [.obj c] t
    | throw (IO.userError "host could not throw the new object")
  unless thrown == c && u.world.state == [1, 3] && u.world.handed == appended.world.handed do
    throw (IO.userError "throw lost the slot or the conversation state")
  let .ok (.obj returned) v := Machine.call 2 (.host "alias") .undef [.obj b] u
    | throw (IO.userError "old alias no longer resolves")
  unless returned == a && v.world.state == [1, 3, 0] && v.world.handed == u.world.handed do
    throw (IO.userError "a later handoff retargeted an old alias")

/-- Address conversion alone supplies no allocation evidence. -/
private def missingObject : IO Unit := do
  let start := initialState World.probe 1 []
  let missing : Addr := ⟨2, 0⟩
  let ⟨slot, t, ⟨_, info⟩⟩ := CallbackHandle.send start missing
  have _roundTrip := info.resolve
  let .ok (.obj actual) u := fromW (.handle slot) t
    | throw (IO.userError "handed address failed to round-trip")
  unless actual == missing && (start.objAt missing).isNone && (u.objAt actual).isNone do
    throw (IO.userError "conversion fabricated an allocation")

def main : IO Unit := do
  missingObject
  duplicateSlots
  objectIdentity
  match handoffs { initialState World.probe 1 [] with region := 1 } with
  | .ok () s =>
    unless s.world.handed.size == 2 do
      throw (IO.userError "handing over the reader twice added a duplicate slot")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "callback handoff did not complete")

end
