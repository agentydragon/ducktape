module

public import CoreJS.Runtime.ECMAScript.Error.Calls
public import CoreJS.Runtime.ECMAScript.TypedArrays.Prototypes
public import CoreJS.Runtime.Operators
public import CoreJS.Runtime.HostCall.Interaction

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

/-- Only a successful length allocation supplies implicit zeroes. Copies have
concrete bytes, and an absent or truncated buffer cannot answer a read. -/
inductive Buffer where
  | zeroed (size : Nat) (writes : Std.HashMap Nat UInt8)
  | copied (bytes : Array UInt8)

def Buffer.size : Buffer → Nat
  | .zeroed size _ => size
  | .copied bytes => bytes.size

def Buffer.read : Buffer → Nat → Option UInt8
  | .zeroed size writes, i => if i < size then some (writes.getD i 0) else none
  | .copied bytes, i => bytes[i]?

def Buffer.write (buffer : Buffer) (i : Nat) (value : UInt8) : Buffer :=
  match buffer with
  | .zeroed size writes =>
    .zeroed size (if value == 0 then writes.erase i else writes.insert i value)
  | .copied bytes => .copied (bytes.set! i value)

structure Memory where
  littleEndian : Bool
  /-- Per-allocation resource budget of the host model. The default retains
  the existing maximum of 1,048,576 32-bit elements for every view width. -/
  maxBufferBytes : Nat := 4 * 1024 * 1024
  buffers : Array Buffer := #[]
  views : Array View := #[]
  /-- The numeric snapshot reads only ordinary data and cannot reenter the host. -/
  pendingCopy : Option (Kind × WVal) := none

def view (memory : Memory) (kind : Kind) (target : WVal) (buffer byteOffset length : Nat) : Request × Memory :=
  (.newIntegerView kind.name (.view memory.views.size) length target,
    { memory with views := memory.views.push { buffer, kind, byteOffset, length } })

def byte (width : Nat) (littleEndian : Bool) (offset : Nat) : Nat :=
  if littleEndian then offset else width - 1 - offset

def encode (littleEndian : Bool) (kind : Kind) (n : Float) : List UInt8 :=
  let word := Num.toUint32 n
  (List.range kind.width).map fun i =>
    (word >>> (8 * byte kind.width littleEndian i)).toUInt8

def decode (littleEndian : Bool) (kind : Kind) (bytes : Buffer) (start : Nat) : Option Float := do
  let n ← (List.range kind.width).foldlM (fun word i => do
    let octet ← bytes.read (start + i)
    return word + (octet.toNat <<< (8 * byte kind.width littleEndian i))) 0
  return if kind == .int32 then Float.ofInt (int32Of n) else Float.ofNat n

/-- Both a numeric length and a dense copy request one new backing store.
An alias of an existing buffer only needs the offset and bounds checks. -/
def allocate (memory : Memory) (kind : Kind) (target : WVal) (source : Nat ⊕ List Float) : Request × Memory :=
  let length := Sum.elim id List.length source
  let size := length * kind.width
  if size > 9007199254740991 then
    (.throw (.error .range "typed-array byte length is out of range"), memory)
  else if size > memory.maxBufferBytes then
    let operation := match source with
      | .inl _ => ResourceOperation.typedArrayAllocate
      | .inr _ => ResourceOperation.typedArrayCopy
    (.resource ⟨operation, memory.maxBufferBytes, some size⟩, memory)
  else
    let bytes : Buffer := match source with
      | .inl _ => .zeroed size {}
      | .inr values => .copied (values.flatMap (encode memory.littleEndian kind)).toArray
    let buffer := memory.buffers.size
    let memory := { memory with buffers := memory.buffers.push bytes }
    view memory kind target buffer 0 length

def allocateLength (memory : Memory) (kind : Kind) (target : WVal) (n : Float) : Request × Memory :=
  let length := if n.isNaN then 0 else n.toUInt64.toNat
  if n ≤ -1 || n.isInf || n > 9007199254740991 then
    (.throw (.error .range "typed-array length is out of range"), memory)
  else allocate memory kind target (.inl length)

def toIndex (value : Primitive) : Except Abort Nat := do
  let n ← toNumber value.val
  if n.isNaN || n == 0 then return 0
  if n.isInf then throw (.error .range "typed-array index is out of range")
  let integer := Num.truncInt n
  if integer < 0 || integer > (9007199254740991 : Int) then
    throw (.error .range "typed-array index is out of range")
  return integer.toNat

def bufferView (memory : Memory) (kind : Kind) (target : WVal) (name : HostIdentity)
    (offsetArg lengthArg : Option Primitive) : Request × Memory := Id.run do
  let .buffer buffer := name | return (.unknown "unsupported typed-array source", memory)
  let some bytes := memory.buffers[buffer]? | return (.unknown "unknown typed-array backing buffer", memory)
  let offset : Except Abort Nat := match offsetArg with
    | none => .ok 0
    | some value => toIndex value
  let offset ← match offset with
    | .ok offset => pure offset
    | .error (.error errorKind message) => return (.throw (.error errorKind message), memory)
    | .error (.resource bound) => return (.resource bound, memory)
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
      | .error (.resource bound) => return (.resource bound, memory)
      | .error (.unknown reason) => return (.unknown reason, memory)
  if length > (bytes.size - offset) / kind.width then
    return (.throw (.error .range "typed-array view exceeds the buffer"), memory)
  return view memory kind target buffer offset length

def construct (memory : Memory) (kind : Kind) (target : WVal) (args : List WVal) : Request × Memory :=
  match args with
  | [] => allocate memory kind target (.inl 0)
  | [.prim primitive] =>
    match toNumber primitive.val with
    | .ok n => allocateLength memory kind target n
    | .error (.error kind message) => (.throw (.error kind message), memory)
    | .error (.resource bound) => (.resource bound, memory)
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
    return allocate memory kind target (.inr values)
  | _ => none

def index? (key : String) : Option Nat :=
  key.toNat?.filter (fun n => toString n == key && n ≤ 9007199254740991)

def number (n : Nat) : HostValue := .number (Float.ofNat n).toBits

/-- Only a complete fixed-length view of an allocated buffer supplies evidence
for [GetValueFromBuffer](https://tc39.es/ecma262/#sec-getvaluefrombuffer).
An absent or truncated buffer cannot supply even a zero byte. -/
def storage (memory : Memory) (name : HostIdentity) : Option (View × Buffer) := do
  let .view id := name | none
  let view ← memory.views[id]?
  let bytes ← memory.buffers[view.buffer]?
  guard (view.byteOffset % view.kind.width == 0 &&
    view.byteOffset + view.length * view.kind.width ≤ bytes.size)
  return (view, bytes)

def read (memory : Memory) (receiver : HostIdentity) (key : String) : Option HostValue := do
  if let .buffer buffer := receiver then
    guard (key == "byteLength")
    return number (← memory.buffers[buffer]?).size
  let (view, bytes) ← storage memory receiver
  match key with
  | "buffer" => return .identity (.buffer view.buffer)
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
def write (receiver : HostIdentity) (key : String) (value : Primitive) (memory : Memory) : Option (HostResult × Memory) := do
  let (view, bytes) ← storage memory receiver
  let index ← index? key
  match toNumber value.val with
  | .error (.error kind message) => return (.error kind message, memory)
  | .error (.resource bound) => return (.resource bound, memory)
  | .error (.unknown reason) => return (.unknown reason, memory)
  | .ok n =>
    if index ≥ view.length then return (.ret .undef, memory)
    let start := view.byteOffset + index * view.kind.width
    let bytes := ((encode memory.littleEndian view.kind n).zipIdx).foldl
      (fun bytes (byte, i) => bytes.write (start + i) byte) bytes
    return (.ret .undef, { memory with buffers := memory.buffers.set! view.buffer bytes })

end CoreJS.TypedArrays

namespace CoreJS

variable {W : World}

def integerViewBrand : Val → M W (Option IntegerView)
  | .obj a => (·.integerView) <$> getNonProxyObj a
  | .checkerSymbol _ _ => unknown probeInspection
  | .host name => unknown s!"cannot determine the typed array brand of {name}"
  | _ => pure none

/-- Only the accessors installed by the spec realm can read internal view metadata. -/
def integerViewGetterKey? : HostIdentity → Option String
  | .intrinsic .«get %TypedArray.prototype.buffer%» => some "buffer"
  | .intrinsic .«get %TypedArray.prototype.byteLength%» => some "byteLength"
  | .intrinsic .«get %TypedArray.prototype.byteOffset%» => some "byteOffset"
  | .intrinsic .«get %TypedArray.prototype.length%» => some "length"
  | _ => none

def integerViewGetter (key : String) (receiver : Val) : M W Val := do
  let view ← integerViewBrand receiver
  if key == "[Symbol.toStringTag]" then
    return view.map (fun v => .str v.kind.name) |>.getD .undef
  let some view := view | Error.raiseType "typed array getter requires a typed array"
  worldAnswer (.metadata view.backing key) fun value => pure value.val

end CoreJS

end
