module

import CoreJS.Machine.Basic
import CoreJS.Runtime.ECMAScript.Startup.Basic

public section

open CoreJS

private def metadataWorld (answered : Bool) : World where
  σ := List HostRef
  init := []
  step := fun _ _ _ state => (.unknown "unexpected host function", state)
  talk := fun _ state => (.unknown "unexpected opaque code", state)
  hostRef := fun
    | .property (.embedder "backing") "length", requests =>
      if answered then
        some (.number 0x4000000000000000, requests ++ [.property (.embedder "backing") "length"])
      else
        none
    | _, _ => none

private def readViewLength (answered : Bool) : M (metadataWorld answered) Val := do
  let view ← alloc { proto := none, props := [], kind := .integerView ⟨.embedder "backing", 2, .uint8⟩ }
  Machine.call 8 (.host (.intrinsic ⟨"get %TypedArray.prototype.length%"⟩)) (.obj view) []

private def answerCommitsHostState : Bool :=
  let world := metadataWorld true
  match readViewLength true (initialState world 0 []) with
  | .ok (.num _) state =>
    decide ((show List HostRef from state.world.state) = [.property (.embedder "backing") "length"])
  | _ => false

private def missingReplyKeepsState : Bool :=
  let world := metadataWorld false
  match readViewLength false (initialState world 0 []) with
  | .unknown (.model "unsupported typed array metadata length") state =>
    decide ((show List HostRef from state.world.state) = [])
  | _ => false

/-- A length observation alone supplies no bytes. Neither an absent backing
nor an invalid index may fall through to an inherited numeric property. -/
private def checkBacking : IO Unit := do
  let initial := initialState (metadataWorld true) 0 []
  let .ok parent s := alloc { proto := none, props := [
      ("0", .data (.num 9) true true true), ("2", .data (.num 9) true true true)] } initial
    | throw (IO.userError "missing parent")
  let .ok view s := alloc { proto := some parent, props := [], kind := .integerView ⟨.embedder "backing", 2, .uint8⟩ } s
    | throw (IO.userError "missing view")
  let get := getProp (Machine.call 100) (.obj view)
  let .unknown (.world "missing typed-array backing") _ := get (.str "0") s
    | throw (IO.userError "missing storage answered an indexed read")
  let .unknown (.world "missing typed-array backing") _ := readOwnProperty view (.str "0") s
    | throw (IO.userError "missing storage answered a descriptor read")
  let .ok .undef _ := get (.str "2") s | throw (IO.userError "invalid index did not yield undefined")
  let .ok none _ := readOwnProperty view (.str "2") s | throw (IO.userError "invalid descriptor")
  let ctor := Val.obj (integerViewConstructor .uint8)
  let .ok (.obj real) allocated := Machine.construct 100 ctor ctor [.num 2] (initialState ECMAScriptStartup.world 0 [])
    | throw (IO.userError "could not allocate a typed array")
  let .ok (.num zero) _ := getProp (Machine.call 100) (.obj real) (.str "0") allocated
    | throw (IO.userError "missing allocated zero")
  unless zero.toBits == 0 do throw (IO.userError "allocated element should be +0")
  let .ok .undef _ := getProp (Machine.call 100) (.obj real) (.str "2") allocated
    | throw (IO.userError "allocated view returned an out-of-range element")
  let some {kind := .integerView heap, ..} := allocated.objAt real | throw (IO.userError "missing view metadata")
  let js : ECMAScriptStartup.RealmState := allocated.world.state
  let memory := js.memory
  let truncated := { memory with buffers := #[.copied #[0]] }
  -- Keep the actual constructed view and its host identity. Change only
  -- the bytes, including a short copy that still has a zero at index 0.
  let withBuffers (buffers : Array TypedArrays.Buffer) : State ECMAScriptStartup.world :=
    { allocated with world := { allocated.world with state := { js with memory := { memory with buffers } } } }
  let read := getProp (Machine.call 100) (.obj real)
  let .ok (.num stored) _ := read (.str "0") (withBuffers #[.copied #[0, 0]])
    | throw (IO.userError "could not read a stored zero")
  unless stored.toBits == 0 do throw (IO.userError "stored zero should be +0")
  for buffers in [#[], truncated.buffers] do
    let damaged := withBuffers buffers
    let .unknown (.world "missing typed-array backing") _ := attempt (read (.str "0")) damaged
      | throw (IO.userError "missing storage became a value or a catchable throw")
    let .unknown (.world "missing typed-array backing") _ := readOwnProperty real (.str "0") damaged
      | throw (IO.userError "descriptor read accepted incomplete storage")
    let .ok .undef _ := read (.str "2") damaged
      | throw (IO.userError "out-of-range read required storage")
    let .ok none _ := readOwnProperty real (.str "2") damaged
      | throw (IO.userError "out-of-range descriptor required storage")
  unless (TypedArrays.element truncated heap 0).isNone &&
      (TypedArrays.read truncated heap.backing "0").isNone &&
      (TypedArrays.write heap.backing "1" (.num 1) truncated).isNone &&
      (TypedArrays.element memory {heap with kind := .int32} 0).isNone &&
      (TypedArrays.element memory {heap with length := 1} 0).isNone do
    throw (IO.userError "incomplete or inconsistent storage accepted")

def main : IO Unit := do
  checkBacking
  unless answerCommitsHostState && missingReplyKeepsState do
    throw (IO.userError "typed-array metadata answers did not preserve the world transition")

end
