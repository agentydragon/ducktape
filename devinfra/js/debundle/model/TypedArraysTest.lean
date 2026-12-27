module

import CoreJS.Runtime.ECMAScript.TypedArrays.Operations

public section

open CoreJS

private def newView (memory : TypedArrays.Memory) (kind : IntegerViewKind) (args : List WVal) :
    Except String (HostIdentity × TypedArrays.Memory) := do
  let some (request, memory) :=
    TypedArrays.talk (.host (.intrinsic kind.identity) (.handle 0) args true) memory
    | throw s!"{kind.name} constructor was not modeled"
  match request with
  | .newIntegerView _ identity _ _ => pure (identity, memory)
  | .throw (.error .range message) => throw s!"{kind.name} threw RangeError: {message}"
  | .throw _ => throw s!"{kind.name} threw an unexpected value"
  | .unknown reason => throw s!"{kind.name} stopped: {reason}"
  | _ => throw s!"{kind.name} returned an unexpected request"

private def showHostValue : HostValue → String
  | .identity name => toString name
  | .number bits => Num.toString (Float.ofBits bits)
  | .undef => "undefined"

private def readText (memory : TypedArrays.Memory) (receiver : HostIdentity) (key : String) : Except String String := do
  let some value := TypedArrays.read memory receiver key
    | throw s!"unsupported typed-array read {receiver}.{key}"
  pure (showHostValue value)

private def readIdentity (memory : TypedArrays.Memory) (receiver : HostIdentity) (key : String) : Except String HostIdentity := do
  let some (.identity identity) := TypedArrays.read memory receiver key
    | throw s!"expected identity at {receiver}.{key}"
  pure identity

private def write (memory : TypedArrays.Memory) (receiver : HostIdentity) (key : String) (value : Primitive) :
    Except String TypedArrays.Memory := do
  let some (result, memory) := TypedArrays.write receiver key value memory
    | throw s!"unsupported typed-array write {receiver}[{key}]"
  match result with
  | .ret .undef => pure memory
  | .error _ message => throw s!"typed-array write failed: {message}"
  | .throw _ => throw "typed-array write threw"
  | .unknown reason => throw s!"typed-array write stopped: {reason}"
  | .resource bound => throw (UnknownReason.resource bound).message
  | .ret _ => throw "typed-array write returned an unexpected value"

private def rangeError (memory : TypedArrays.Memory) (kind : IntegerViewKind) (args : List WVal) : Bool :=
  match TypedArrays.talk (.host (.intrinsic kind.identity) (.handle 0) args true) memory with
  | some (.throw (.error .range _), _) => true
  | _ => false

private def copyArray : Except String String := do
  let memory : TypedArrays.Memory := { littleEndian := true }
  let some (.numericArray (.handle 0), pending) :=
    TypedArrays.talk (.host (.intrinsic IntegerViewKind.int32.identity) (.handle 1) [.handle 0] true) memory
    | throw "typed-array array constructor did not request its numeric snapshot"
  let input : List Float := [-1.9, 2147483648, 4294967297, 0.0 / 0.0, 1.0 / 0.0]
  let some (.newIntegerView _ identity _ _, memory) := TypedArrays.talk (.numbers input) pending
    | throw "typed-array numeric snapshot was not copied"
  let values ← (List.range input.length).mapM fun i => readText memory identity (toString i)
  pure s!"copy:{String.intercalate ":" values}"

private def typeMetadata : Except String (List String) := do
  let mut memory : TypedArrays.Memory := { littleEndian := true }
  let mut lines := []
  for kind in IntegerViewKind.all do
    let (view, next) ← newView memory kind [.prim (.num 2)]
    memory := next
    let length ← readText memory view "length"
    let byteLength ← readText memory view "byteLength"
    let byteOffset ← readText memory view "byteOffset"
    let first ← readText memory view "0"
    lines := lines ++ [s!"type:{kind.name}:{length}:{byteLength}:{byteOffset}:{first}"]
  pure lines

private def aliasAndBounds : Except String (List String) := do
  let mut memory : TypedArrays.Memory := { littleEndian := true }
  let (bytes, next) ← newView memory .uint8 [.prim (.num 8)]
  memory := next
  let buffer ← readIdentity memory bytes "buffer"
  let (signed, next) ← newView memory .int32 [.host buffer]
  memory := next
  let (unsigned, next) ← newView memory .uint32 [.host buffer]
  memory := next
  let (words, next) ← newView memory .uint16 [.host buffer]
  memory := next
  let (offsetView, next) ← newView memory .uint16
    [.host buffer, .prim (.num 2), .prim (.num 2)]
  memory := next
  let start ← readText memory signed "0"
  let byteLength ← readText memory bytes "byteLength"
  let bufferLength ← readText memory buffer "byteLength"
  let byteOffset ← readText memory unsigned "byteOffset"
  let signedLength ← readText memory signed "length"
  let offset := readText memory offsetView "byteOffset"
  let offsetLength := readText memory offsetView "byteLength"
  let offsetCount := readText memory offsetView "length"
  let offset ← offset
  let offsetLength ← offsetLength
  let offsetCount ← offsetCount
  let mut lines :=
    [s!"start:{start}:{byteLength}:{bufferLength}:{byteOffset}:{signedLength}",
      s!"offset:{offset}:{offsetLength}:{offsetCount}:{← readText memory words "byteOffset"}"]

  memory ← write memory bytes "0" (.num 258.9)
  memory ← write memory bytes "3" (.num (-1.2))
  lines := lines ++ [s!"bytes:{← readText memory bytes "0"}:{← readText memory bytes "3"}:" ++
    s!"{← readText memory signed "0"}:{← readText memory unsigned "0"}"]

  memory ← write memory signed "0" (.num (-4294967298.7))
  lines := lines ++ [s!"signed:{← readText memory signed "0"}:{← readText memory unsigned "0"}:" ++
    s!"{← readText memory bytes "0"}:{← readText memory bytes "3"}"]

  memory ← write memory unsigned "1" (.num 4294967299.8)
  lines := lines ++ [s!"unsigned:{← readText memory signed "1"}:{← readText memory unsigned "1"}:" ++
    s!"{← readText memory bytes "4"}:{← readText memory bytes "7"}"]

  memory ← write memory words "1" (.num 66051.9)
  lines := lines ++ [s!"words:{← readText memory words "1"}:{← readText memory bytes "2"}:" ++
    s!"{← readText memory bytes "3"}:{← readText memory unsigned "0"}"]

  memory ← write memory offsetView "0" (.num 4660)
  lines := lines ++ [s!"offset-write:{← readText memory offsetView "0"}:" ++
    s!"{← readText memory bytes "2"}:{← readText memory bytes "3"}:{← readText memory signed "0"}"]

  memory ← write memory bytes "0" (.str "257")
  memory ← write memory bytes "1" (.bool true)
  memory ← write memory bytes "2" .undef
  memory ← write memory bytes "8" (.num 9)
  lines := lines ++ [s!"coercion:{← readText memory bytes "0"}:{← readText memory bytes "1"}:" ++
    s!"{← readText memory bytes "2"}:{← readText memory bytes "8"}"]

  let before := readText memory bytes "8"
  memory ← write memory bytes "8" (.num 42)
  let after := readText memory bytes "8"
  let outOfBounds := rangeError memory .int32 [.host buffer, .prim (.num 4), .prim (.num 2)]
  let misaligned := rangeError memory .uint16 [.host buffer, .prim (.num 1)]
  let beyondEnd := rangeError memory .uint32 [.host buffer, .prim (.num 9)]
  let unsupportedRead := (TypedArrays.read memory (.embedder "ordinary object") "0").isNone
  let unsupportedWrite := (TypedArrays.write (.embedder "ordinary object") "0" (.num 1) memory).isNone
  lines := lines ++ [s!"bounds:{← before}:{← after}:{outOfBounds}:{misaligned}:{beyondEnd}",
    s!"unsupported:{unsupportedRead}:{unsupportedWrite}:{(IntegerViewKind.ofName? "Uint8ClampedArray").isNone}"]
  pure lines

private def checkAllocationBudget : IO Unit := do
  let memory : TypedArrays.Memory := { littleEndian := true, maxBufferBytes := 4 }
  let target := WVal.handle 0
  let (.newIntegerView _ backing 4 _, allocated) :=
    TypedArrays.construct memory .uint8 target [.prim (.num 4)]
    | throw (IO.userError "the byte budget should admit four bytes")
  let some (TypedArrays.Buffer.zeroed 4 writes) := allocated.buffers[0]?
    | throw (IO.userError "expected zeroed storage")
  unless writes.isEmpty do throw (IO.userError "fresh storage materialized zeroes")
  let written ← IO.ofExcept (write allocated backing "3" (.num 17))
  let some (TypedArrays.Buffer.zeroed 4 writes) := written.buffers[0]?
    | throw (IO.userError "lost zeroed storage")
  unless writes.size == 1 do throw (IO.userError "a byte write touched unrelated storage")
  let cleared ← IO.ofExcept (write written backing "3" (.num 0))
  let some (TypedArrays.Buffer.zeroed 4 writes) := cleared.buffers[0]?
    | throw (IO.userError "lost cleared storage")
  unless writes.isEmpty do throw (IO.userError "a cleared byte still occupies space")
  let (.resource ⟨.typedArrayAllocate, 4, some 6⟩, refused) := TypedArrays.construct memory .uint16 target [.prim (.num 3)]
    | throw (IO.userError "over-budget length should stop without a JavaScript exception")
  let (.numericArray _, pending) := TypedArrays.construct refused .uint16 target [.handle 1]
    | throw (IO.userError "expected a numeric snapshot request")
  let some (.resource ⟨.typedArrayCopy, 4, some 6⟩, final) := TypedArrays.talk (.numbers [1, 2, 3]) pending
    | throw (IO.userError "copy bypassed the byte budget")
  unless final.buffers.isEmpty && final.views.isEmpty && final.pendingCopy.isNone do
    throw (IO.userError "refused allocation committed a buffer, view or pending copy")
  unless rangeError memory .uint32 [.prim (.num (-1))] &&
      rangeError memory .uint32 [.prim (.num 9007199254740991)] do
    throw (IO.userError "a resource refusal masked a RangeError")

def main : IO Unit := do
  checkAllocationBudget
  for kind in IntegerViewKind.all do
    for construct in [false, true] do
      unless (TypedArrays.talk (.host (.embedder kind.name) (.handle 0) [] construct) {littleEndian := true}).isNone do
        throw (IO.userError s!"the plain binding name {kind.name} reached native dispatch")
  let lines ← match copyArray with
    | .ok line => pure [line]
    | .error reason => throw (IO.userError reason)
  let metadata ← match typeMetadata with
    | .ok values => pure values
    | .error reason => throw (IO.userError reason)
  let aliases ← match aliasAndBounds with
    | .ok values => pure values
    | .error reason => throw (IO.userError reason)
  IO.println (String.intercalate "\n" (lines ++ metadata ++ aliases))

end
