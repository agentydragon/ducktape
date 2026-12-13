module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS.Console

variable {W : World}

/-- Flat records use non-index keys so descriptor order is own-key order.
An array may store its length anywhere; require exactly one such descriptor
and indices 0 through length-1, in order. Neither path performs [[Get]]. -/
def fields (o : Obj) : Option (List (String × Primitive)) := do
  guard (o.proto == some (if o.array then arrayProto else objectProto))
  guard o.hasPlainDataSlots
  let entries := if o.array then o.props.filter (fun p => p.1 != .str "length") else o.props
  guard (entries.length ≤ 64)
  if o.array then
    guard (o.props.length == entries.length + 1)
    let some (.data (.num n) true false false) := o.props.lookup (.str "length") | none
    guard (n.toBits == (Float.ofNat entries.length).toBits)
  let names ← entries.zipIdx.mapM fun (entry, i) => do
    let (.str name, .data value true true true) := entry | none
    if o.array then guard (name == toString i)
    else guard (!name.isEmpty && name.toList.all Char.isAlpha)
    return (name, ← value.primitive?)
  guard ((names.map Prod.fst).eraseDups.length == names.length)
  return names

def slot (s : State W) : WVal → Option ConsoleSlot
  | .prim p => some (.scalar p)
  | .handle k => do
    let a ← s.world.handed[k]?
    let o ← s.objAt a
    return .reference k o.array (← fields o)
  | _ => none

/-- One indivisible observation of the post-argument heap. -/
def capture (s : State W) (args : List WVal) : Option (List ConsoleSlot) :=
  match args with
  | .prim (.str fmt) :: _ :: _ =>
    if fmt.units.contains '%'.toNat.toUInt16 then none else args.mapM (slot s)
  | _ => args.mapM (slot s)

def observe (args : List WVal) : M W Told := fun s =>
  match capture s args with
  | some slots => .ok (.console slots) s
  | none => .unknown (.model "unsupported Window console observation") s

end CoreJS.Console

end
