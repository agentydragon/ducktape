module

import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations

public section

open CoreJS

private def newView (memory : TypedArrays.Memory) (name : String) (args : List WVal) :
    Except String (String × TypedArrays.Memory) := do
  let some (request, memory) :=
    TypedArrays.talk (.host name (.host name) args true) memory
    | throw s!"{name} constructor was not modeled"
  match request with
  | .newIntegerView _ identity _ _ => pure (identity, memory)
  | .throw (.error .range message) => throw s!"{name} threw RangeError: {message}"
  | .throw _ => throw s!"{name} threw an unexpected value"
  | .unknown reason => throw s!"{name} stopped: {reason}"
  | _ => throw s!"{name} returned an unexpected request"

private def showHostValue : HostValue → String
  | .identity name => name
  | .number bits => Num.toString (Float.ofBits bits)
  | .undef => "undefined"

private def readText (memory : TypedArrays.Memory) (receiver key : String) : Except String String := do
  let some value := TypedArrays.read memory receiver key
    | throw s!"unsupported typed-array read {receiver}.{key}"
  pure (showHostValue value)

private def readIdentity (memory : TypedArrays.Memory) (receiver key : String) : Except String String := do
  let some (.identity identity) := TypedArrays.read memory receiver key
    | throw s!"expected identity at {receiver}.{key}"
  pure identity

private def write (memory : TypedArrays.Memory) (receiver key : String) (value : Primitive) :
    Except String TypedArrays.Memory := do
  let some (result, memory) := TypedArrays.write receiver key value memory
    | throw s!"unsupported typed-array write {receiver}[{key}]"
  match result with
  | .ret .undef => pure memory
  | .error _ message => throw s!"typed-array write failed: {message}"
  | .throw _ => throw "typed-array write threw"
  | .unknown reason => throw s!"typed-array write stopped: {reason}"
  | .ret _ => throw "typed-array write returned an unexpected value"

private def rangeError (memory : TypedArrays.Memory) (name : String) (args : List WVal) : Bool :=
  match TypedArrays.talk (.host name (.host name) args true) memory with
  | some (.throw (.error .range _), _) => true
  | _ => false

private def copyArray : Except String String := do
  let memory : TypedArrays.Memory := { littleEndian := true }
  let some (.numericArray (.handle 0), pending) :=
    TypedArrays.talk (.host "Int32Array" (.host "Int32Array") [.handle 0] true) memory
    | throw "typed-array array constructor did not request its numeric snapshot"
  let input : List Float := [-1.9, 2147483648, 4294967297, 0.0 / 0.0, 1.0 / 0.0]
  let some (.newIntegerView _ identity _ _, memory) := TypedArrays.talk (.numbers input) pending
    | throw "typed-array numeric snapshot was not copied"
  let values ← (List.range input.length).mapM fun i => readText memory identity (toString i)
  pure s!"copy:{String.intercalate ":" values}"

private def typeMetadata : Except String (List String) := do
  let kinds := ["Uint8Array", "Uint16Array", "Int32Array", "Uint32Array"]
  let mut memory : TypedArrays.Memory := { littleEndian := true }
  let mut lines := []
  for name in kinds do
    let (view, next) ← newView memory name [.prim (.num 2)]
    memory := next
    let length ← readText memory view "length"
    let byteLength ← readText memory view "byteLength"
    let byteOffset ← readText memory view "byteOffset"
    let first ← readText memory view "0"
    lines := lines ++ [s!"type:{name}:{length}:{byteLength}:{byteOffset}:{first}"]
  pure lines

private def aliasAndBounds : Except String (List String) := do
  let mut memory : TypedArrays.Memory := { littleEndian := true }
  let (bytes, next) ← newView memory "Uint8Array" [.prim (.num 8)]
  memory := next
  let buffer ← readIdentity memory bytes "buffer"
  let (signed, next) ← newView memory "Int32Array" [.host buffer]
  memory := next
  let (unsigned, next) ← newView memory "Uint32Array" [.host buffer]
  memory := next
  let (words, next) ← newView memory "Uint16Array" [.host buffer]
  memory := next
  let (offsetView, next) ← newView memory "Uint16Array"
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
  let outOfBounds := rangeError memory "Int32Array" [.host buffer, .prim (.num 4), .prim (.num 2)]
  let misaligned := rangeError memory "Uint16Array" [.host buffer, .prim (.num 1)]
  let beyondEnd := rangeError memory "Uint32Array" [.host buffer, .prim (.num 9)]
  let unsupportedRead := (TypedArrays.read memory "ordinary object" "0").isNone
  let unsupportedWrite := (TypedArrays.write "ordinary object" "0" (.num 1) memory).isNone
  lines := lines ++ [s!"bounds:{← before}:{← after}:{outOfBounds}:{misaligned}:{beyondEnd}",
    s!"unsupported:{unsupportedRead}:{unsupportedWrite}:{(IntegerViewKind.ofName? "Uint8ClampedArray").isNone}"]
  pure lines

def main : IO Unit := do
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
