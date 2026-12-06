import EsmSplit.CoreJS.Value

/-!
Integer typed arrays in a synchronous host world. Views keep a buffer identity;
allocating a view over a buffer shares its bytes, while a dense Array initializer
copies its values. The world supplies its native endianness. Only whole views of
fixed buffers, primitive indexed writes, and the listed metadata reads are
defined. Methods, arbitrary keys and other exotic-object observations stay
with the host boundary.
-/

namespace CoreJS.TypedArrays

inductive Kind where
  | uint8
  | int32
  | uint32
  deriving BEq

def Kind.ofName? : String → Option Kind
  | "Uint8Array" => some .uint8
  | "Int32Array" => some .int32
  | "Uint32Array" => some .uint32
  | _ => none

private def Kind.width : Kind → Nat
  | .uint8 => 1
  | .int32 | .uint32 => 4

structure View where
  buffer : Nat
  kind : Kind

structure Memory where
  littleEndian : Bool
  buffers : Array (Array UInt8) := #[]
  views : Array View := #[]
  /-- The numeric snapshot reads only ordinary data and cannot reenter the host. -/
  pendingCopy : Option Kind := none

private def bufferPrefix := "typed-array buffer "
private def viewPrefix := "typed-array view "

private def identityIndex (stem name : String) : Option Nat :=
  (name.dropPrefix? stem).bind (·.toString.toNat?)

private def view (memory : Memory) (kind : Kind) (buffer : Nat) : Request × Memory :=
  (.done (.host s!"{viewPrefix}{memory.views.size}"),
    { memory with views := memory.views.push { buffer, kind } })

private def allocate (memory : Memory) (kind : Kind) (bytes : Array UInt8) : Request × Memory :=
  view { memory with buffers := memory.buffers.push bytes } kind memory.buffers.size

private def byte (width : Nat) (littleEndian : Bool) (offset : Nat) : Nat :=
  if littleEndian then offset else width - 1 - offset

private def encode (littleEndian : Bool) (kind : Kind) (n : Float) : List UInt8 :=
  (List.range kind.width).map fun i =>
    (Num.toUint32 n >>> (8 * byte kind.width littleEndian i)).toUInt8

private def decode (littleEndian : Bool) (kind : Kind) (bytes : Array UInt8) (index : Nat) : Float :=
  let n := (List.range kind.width).foldl (fun word i =>
    word + ((bytes.getD (index * kind.width + i) 0).toNat <<< (8 * byte kind.width littleEndian i))) 0
  if kind == .int32 then Float.ofInt (int32Of n) else Float.ofNat n

private def lengthLimit : Nat := 1048576

private def allocateLength (memory : Memory) (kind : Kind) (n : Float) : Request × Memory :=
  let length := if n.isNaN then 0 else n.toUInt64.toNat
  if n ≤ -1 || n.isInf || n > 9007199254740991 then
    (.throw (.error .range "typed-array length is out of range"), memory)
  else if length > lengthLimit then
    (.unknown "typed-array allocation exceeds the host model bound", memory)
  else allocate memory kind (Array.replicate (length * kind.width) 0)

private def construct (memory : Memory) (kind : Kind) (args : List WVal) : Request × Memory :=
  match args with
  | [] => allocate memory kind #[]
  | [.prim primitive] =>
    match toNumber primitive.val with
    | .ok n => allocateLength memory kind n
    | .error (.error kind message) => (.throw (.error kind message), memory)
    | .error (.unknown reason) => (.unknown reason, memory)
  | [a@(.handle _)] => (.numericArray a, { memory with pendingCopy := some kind })
  | [.host name] => Id.run do
    let some index := identityIndex bufferPrefix name | return (.unknown "unsupported typed-array source", memory)
    let some bytes := memory.buffers[index]? | return (.unknown "unknown typed-array backing buffer", memory)
    if bytes.size % kind.width != 0 then
      return (.throw (.error .range "typed-array buffer size is not aligned"), memory)
    return view memory kind index
  | _ => (.unknown "unsupported typed-array constructor arguments", memory)

/-- A whole-buffer constructor or the answer to its verified numeric-array snapshot. -/
def talk (message : Told) (memory : Memory) : Option (Request × Memory) :=
  match message with
  | .host name (.host target) args true => do
    let kind ← Kind.ofName? name
    if target == name then some (construct memory kind args)
    else some (.unknown "unsupported typed-array new target", memory)
  | .numbers values => do
    let kind ← memory.pendingCopy
    let memory := { memory with pendingCopy := none }
    return allocate memory kind (values.flatMap (encode memory.littleEndian kind)).toArray
  | _ => none

private def index? (key : String) : Option Nat :=
  key.toNat?.filter (fun n => toString n == key && n ≤ 9007199254740991)

private def number (n : Nat) : HostValue := .number (Float.ofNat n).toBits

def read (memory : Memory) (receiver key : String) : Option HostValue := do
  if let some buffer := identityIndex bufferPrefix receiver then
    guard (key == "byteLength")
    return number (← memory.buffers[buffer]?).size
  let view ← memory.views[(← identityIndex viewPrefix receiver)]?
  let bytes ← memory.buffers[view.buffer]?
  match key with
  | "buffer" => return .identity s!"{bufferPrefix}{view.buffer}"
  | "byteLength" => return number bytes.size
  | "byteOffset" => return number 0
  | "length" => return number (bytes.size / view.kind.width)
  | key =>
    let index ← index? key
    if index < bytes.size / view.kind.width then
      return .number (decode memory.littleEndian view.kind bytes index).toBits
    return .undef

/-- Convert the value before checking bounds, as integer-indexed `[[Set]]` does. -/
def write (receiver key : String) (value : Primitive) (memory : Memory) : Option (HostResult × Memory) := do
  let view ← memory.views[(← identityIndex viewPrefix receiver)]?
  let index ← index? key
  let bytes ← memory.buffers[view.buffer]?
  match toNumber value.val with
  | .error (.error kind message) => return (.error kind message, memory)
  | .error (.unknown reason) => return (.unknown reason, memory)
  | .ok n =>
    if index ≥ bytes.size / view.kind.width then return (.ret .undef, memory)
    let bytes := ((encode memory.littleEndian view.kind n).zipIdx).foldl
      (fun bytes (byte, i) => bytes.set! (index * view.kind.width + i) byte) bytes
    return (.ret .undef, { memory with buffers := memory.buffers.set! view.buffer bytes })

def owns (memory : Memory) (receiver : String) : Bool :=
  ((identityIndex viewPrefix receiver).bind fun i => memory.views[i]?).isSome ||
    ((identityIndex bufferPrefix receiver).bind fun i => memory.buffers[i]?).isSome

end CoreJS.TypedArrays
