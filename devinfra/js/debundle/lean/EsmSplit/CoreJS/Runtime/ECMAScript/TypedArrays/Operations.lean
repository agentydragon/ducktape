module

public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Prototypes
public import EsmSplit.CoreJS.Runtime.Operators
public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

/-!
Integer typed arrays in a synchronous host world. Views keep a buffer identity;
allocating a view over a buffer shares its bytes, while a dense Array initializer
copies its values. The world supplies its native endianness. This supports
whole views of fixed buffers, indexed writes of numbers, strings, booleans or
nullish values, and the listed metadata reads. Methods, arbitrary keys and
other exotic-object observations stay with the host boundary.
-/

namespace CoreJS.TypedArrays

abbrev Kind := IntegerViewKind

structure View where
  buffer : Nat
  kind : Kind
  byteOffset : Nat
  length : Nat

structure Memory where
  littleEndian : Bool
  buffers : Array (Array UInt8) := #[]
  views : Array View := #[]
  /-- The numeric snapshot reads only ordinary data and cannot reenter the host. -/
  pendingCopy : Option (Kind × WVal) := none

def bufferPrefix := "typed-array buffer "
def viewPrefix := "typed-array view "

def identityIndex (stem name : String) : Option Nat :=
  (name.dropPrefix? stem).bind (·.toString.toNat?)

def view (memory : Memory) (kind : Kind) (target : WVal) (buffer byteOffset length : Nat) : Request × Memory :=
  (.newIntegerView kind.name s!"{viewPrefix}{memory.views.size}" length target,
    { memory with views := memory.views.push { buffer, kind, byteOffset, length } })

def allocate (memory : Memory) (kind : Kind) (target : WVal) (bytes : Array UInt8) : Request × Memory :=
  let buffer := memory.buffers.size
  let memory := { memory with buffers := memory.buffers.push bytes }
  view memory kind target buffer 0 (bytes.size / kind.width)

def byte (width : Nat) (littleEndian : Bool) (offset : Nat) : Nat :=
  if littleEndian then offset else width - 1 - offset

def encode (littleEndian : Bool) (kind : Kind) (n : Float) : List UInt8 :=
  let word := Num.toUint32 n
  (List.range kind.width).map fun i =>
    (word >>> (8 * byte kind.width littleEndian i)).toUInt8

def decode (littleEndian : Bool) (kind : Kind) (bytes : Array UInt8) (start : Nat) : Option Float := do
  let n ← (List.range kind.width).foldlM (fun word i => do
    let octet ← bytes[start + i]?
    return word + (octet.toNat <<< (8 * byte kind.width littleEndian i))) 0
  return if kind == .int32 then Float.ofInt (int32Of n) else Float.ofNat n

def lengthLimit : Nat := 1048576

def allocateLength (memory : Memory) (kind : Kind) (target : WVal) (n : Float) : Request × Memory :=
  let length := if n.isNaN then 0 else n.toUInt64.toNat
  if n ≤ -1 || n.isInf || n > 9007199254740991 then
    (.throw (.error .range "typed-array length is out of range"), memory)
  else if length > lengthLimit then
    (.unknown "typed-array allocation exceeds the host model bound", memory)
  else allocate memory kind target (Array.replicate (length * kind.width) 0)

def toIndex (value : Primitive) : Except Abort Nat := do
  let n ← toNumber value.val
  if n.isNaN || n == 0 then return 0
  if n.isInf then throw (.error .range "typed-array index is out of range")
  let integer := Num.truncInt n
  if integer < 0 || integer > (9007199254740991 : Int) then
    throw (.error .range "typed-array index is out of range")
  return integer.toNat

def bufferView (memory : Memory) (kind : Kind) (target : WVal) (name : String)
    (offsetArg lengthArg : Option Primitive) : Request × Memory := Id.run do
  let some buffer := identityIndex bufferPrefix name | return (.unknown "unsupported typed-array source", memory)
  let some bytes := memory.buffers[buffer]? | return (.unknown "unknown typed-array backing buffer", memory)
  let offset : Except Abort Nat := match offsetArg with
    | none => .ok 0
    | some value => toIndex value
  let offset ← match offset with
    | .ok offset => pure offset
    | .error (.error errorKind message) => return (.throw (.error errorKind message), memory)
    | .error (.unknown reason) => return (.unknown reason, memory)
  if offset % kind.width != 0 then
    return (.throw (.error .range "typed-array byte offset is not aligned"), memory)
  if offset > bytes.size then
    return (.throw (.error .range "typed-array byte offset exceeds the buffer"), memory)
  let lengthArg := lengthArg.filter (· != .undef)
  let length ← match lengthArg with
    | none =>
      let remaining := bytes.size - offset
      if remaining % kind.width != 0 then
        return (.throw (.error .range "typed-array buffer size is not aligned"), memory)
      pure (remaining / kind.width)
    | some value =>
      match toIndex value with
      | .ok length => pure length
      | .error (.error errorKind message) => return (.throw (.error errorKind message), memory)
      | .error (.unknown reason) => return (.unknown reason, memory)
  if length > (bytes.size - offset) / kind.width then
    return (.throw (.error .range "typed-array view exceeds the buffer"), memory)
  return view memory kind target buffer offset length

def construct (memory : Memory) (kind : Kind) (target : WVal) (args : List WVal) : Request × Memory :=
  match args with
  | [] => allocate memory kind target #[]
  | [.prim primitive] =>
    match toNumber primitive.val with
    | .ok n => allocateLength memory kind target n
    | .error (.error kind message) => (.throw (.error kind message), memory)
    | .error (.unknown reason) => (.unknown reason, memory)
  | [a@(.handle _)] => (.numericArray a, { memory with pendingCopy := some (kind, target) })
  | [.host name] => bufferView memory kind target name none none
  | [.host name, .prim offset] => bufferView memory kind target name (some offset) none
  | [.host name, .prim offset, .prim length] =>
    bufferView memory kind target name (some offset) (some length)
  | _ => (.unknown "unsupported typed-array constructor arguments", memory)

/-- [TypedArray constructors](https://tc39.es/ecma262/#sec-typedarray-constructors).
A call without NewTarget throws before inspecting the already evaluated arguments.
Construction can suspend for a verified numeric-array snapshot. -/
def talk (message : Told) (memory : Memory) : Option (Request × Memory) :=
  match message with
  | .host handle target args constructCall => do
    let kind ← IntegerViewKind.ofHostHandle? handle
    if !constructCall then return (.throw (.error .type s!"{kind.name} requires new"), memory)
    return construct memory kind target args
  | .numbers values => do
    let (kind, target) ← memory.pendingCopy
    let memory := { memory with pendingCopy := none }
    return allocate memory kind target (values.flatMap (encode memory.littleEndian kind)).toArray
  | _ => none

def index? (key : String) : Option Nat :=
  key.toNat?.filter (fun n => toString n == key && n ≤ 9007199254740991)

def number (n : Nat) : HostValue := .number (Float.ofNat n).toBits

/-- Only a complete fixed-length view of an allocated buffer supplies evidence
for [GetValueFromBuffer](https://tc39.es/ecma262/#sec-getvaluefrombuffer).
An absent or truncated buffer cannot supply even a zero byte. -/
def storage (memory : Memory) (name : String) : Option (View × Array UInt8) := do
  let id ← identityIndex viewPrefix name
  guard (name == s!"{viewPrefix}{id}")
  let view ← memory.views[id]?
  let bytes ← memory.buffers[view.buffer]?
  guard (view.byteOffset % view.kind.width == 0 &&
    view.byteOffset + view.length * view.kind.width ≤ bytes.size)
  return (view, bytes)

def read (memory : Memory) (receiver key : String) : Option HostValue := do
  if let some buffer := identityIndex bufferPrefix receiver then
    guard (key == "byteLength")
    return number (← memory.buffers[buffer]?).size
  let (view, bytes) ← storage memory receiver
  match key with
  | "buffer" => return .identity s!"{bufferPrefix}{view.buffer}"
  | "byteLength" => return number (view.length * view.kind.width)
  | "byteOffset" => return number view.byteOffset
  | "length" => return number view.length
  | key =>
    let index ← index? key
    if index < view.length then
      return .number
        (← decode memory.littleEndian view.kind bytes (view.byteOffset + index * view.kind.width)).toBits
    return .undef

/-- A pure snapshot of a view element for the CoreJS property walker. -/
def element (memory : Memory) (heap : IntegerView) (index : Nat) : Option Float := do
  let (view, bytes) ← storage memory heap.backing
  guard (heap.kind == view.kind && heap.length == view.length && index < view.length)
  decode memory.littleEndian view.kind bytes (view.byteOffset + index * view.kind.width)

/-- Convert the value before checking bounds, as integer-indexed `[[Set]]` does. -/
def write (receiver key : String) (value : Primitive) (memory : Memory) : Option (HostResult × Memory) := do
  let (view, bytes) ← storage memory receiver
  let index ← index? key
  match toNumber value.val with
  | .error (.error kind message) => return (.error kind message, memory)
  | .error (.unknown reason) => return (.unknown reason, memory)
  | .ok n =>
    if index ≥ view.length then return (.ret .undef, memory)
    let start := view.byteOffset + index * view.kind.width
    let bytes := ((encode memory.littleEndian view.kind n).zipIdx).foldl
      (fun bytes (byte, i) => bytes.set! (start + i) byte) bytes
    return (.ret .undef, { memory with buffers := memory.buffers.set! view.buffer bytes })

end CoreJS.TypedArrays

namespace CoreJS

variable {W : World}

def integerViewBrand : Val → M W (Option IntegerView)
  | .obj a => (·.integerView) <$> getNonProxyObj a
  | .host name => unknown s!"cannot determine the typed array brand of {name}"
  | _ => pure none

def integerViewGetter (key : String) (receiver : Val) : M W Val := do
  let view ← integerViewBrand receiver
  if key == "[Symbol.toStringTag]" then
    return view.map (fun v => .str v.kind.name) |>.getD .undef
  let some view := view | throwErr .type "typed array getter requires a typed array"
  worldAnswer (W.hostRef (.property view.backing key)) (fun value => pure value.val)
    (.model s!"unsupported typed array metadata {key}")

end CoreJS

end
