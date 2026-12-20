module

import EsmSplit.CoreJS.Machine.MachineCall

public section

open CoreJS

/-- Saving the function preserves the closure identity. Its captured
binding is still live when the caller supplies a receiver and argument. -/
private def savedCall : IO Unit := do
  let original := Func.mk (.fixed "f") .normal false ["x"]
    [.ret (.binary .add (.binary .add .this (.var "x")) (.var "live"))]
  let replacement := Func.mk (.fixed "") .arrow false [] [.ret (.num 0)]
  let p := Program.single [
    .decl .let_ "live" (.num 1),
    .decl .let_ "f" (.func original),
    .decl .const "g" (.var "f"),
    .expr (.assign (.var "f") (.func replacement)),
    .expr (.assign (.var "live") (.num 2))]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "could not link the saved call")
  let [(_, env)] := linked | throw (IO.userError "expected a single module")
  let .ok () s := Machine.runUnits 128 (unitsOf linked) ready
    | throw (IO.userError "could not replace the callee")
  let .ok (.obj saved) _ := readVar env "g" s | throw (IO.userError "missing copy")
  let .ok (.obj current) _ := readVar env "f" s | throw (IO.userError "missing replacement")
  if saved == current then throw (IO.userError "overwriting f changed its saved copy")
  let .ok (.num 15) _ := Machine.call 64 (.obj saved) (.num 10) [.num 3] s
    | throw (IO.userError "lost the receiver, argument or updated capture")
  let .fuel := Machine.call 6 (.obj current) (.num 10) [.num 3] s
    | throw (IO.userError "dispatch did not consume a tick")
  let .ok (.num 0) _ := Machine.call 7 (.obj current) (.num 10) [.num 3] s
    | throw (IO.userError "the replacement did not return at seven ticks")

private def closure (f : Func) : Obj :=
  { proto := some functionProto, props := [], code := some (.closure f ⟨[], .num 9, none⟩ []) }

/-- Keep the body and receiver fixed. An arrow reads its lexical this,
an ordinary function reads the supplied this and a class rejects Call. -/
private def receiver : IO Unit := do
  let s := initialState World.probe 1 []
  let readThis := fun kind => Func.mk (.fixed "read") kind false [] [.ret .this]
  let .ok ordinary t := alloc (closure (readThis .normal)) s
    | throw (IO.userError "missing ordinary closure")
  let .ok (.num 4) _ := Machine.call 7 (.obj ordinary) (.num 4) [] t
    | throw (IO.userError "ordinary closure used its creation receiver")
  let .ok arrow u := alloc (closure (readThis .arrow)) t
    | throw (IO.userError "missing arrow")
  let .ok (.num 9) _ := Machine.call 7 (.obj arrow) (.num 4) [] u
    | throw (IO.userError "arrow dropped its lexical receiver")
  let .ok ctor v := alloc (closure (readThis .classCtor)) u
    | throw (IO.userError "missing class constructor")
  let .throw (.error .type _) _ := Machine.call 7 (.obj ctor) (.num 4) [] v
    | throw (IO.userError "invoked a class constructor without new")

  -- A callable proxy with no apply trap forwards to its target. Even a
  -- matching closure record on the proxy itself cannot override that target.
  let .ok handler w := alloc { proto := none, props := [] } v
    | throw (IO.userError "missing proxy handler")
  let proxy := { closure (readThis .normal) with kind := .proxy ⟨arrow, handler, true⟩ }
  let .ok wrapper reached := alloc proxy w | throw (IO.userError "missing proxy")
  let .ok (.num 9) _ := Machine.call 7 (.obj wrapper) (.num 4) [] reached
    | throw (IO.userError "selected the proxy's closure instead of its target")

  let deferred := Func.opaque (.fixed "read") .normal false 0 0 0 [] (.refused "blocked")
  let .ok blocked last := alloc (closure deferred) reached | throw (IO.userError "missing deferred function")
  let .unknown (.model "deferred function read: blocked") _ := Machine.call 7 (.obj blocked) (.num 4) [] last
    | throw (IO.userError "entered the body of a refused function")

def main : IO Unit := do
  savedCall
  receiver

end
