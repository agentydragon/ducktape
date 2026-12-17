module

public import EsmSplit.CoreJS.FactoryScope
public import EsmSplit.CoreJS.LinkedPivotStructure
public import EsmSplit.CoreJS.PrefixReadShape

public section

/-! Choose the receiver and any factory descriptor before evaluating a
prefix. The incoming edges suggest an exclusion set; the linked state
must still pass the access check. -/

namespace CoreJS.PrefixProjection

open LinkedBehavior in
/-- The receiver of a refused initializer and the linked closure of the
regions permitted to execute while preserving its binding and properties. -/
structure RecordReceiver (ready : State World.probe) where
  cell : Addr
  binding : Binding
  bound : ready.cellAt cell = some binding
  allowed : Nat → Bool
  closed : Access [] (fun node => allowed node.addr.region = true) ready
  factory : Option FactoryBinding
  factoryAtLink : FactoryAt factory ready

/-- Besides linked edges, propose the captures that local allocations might
store in their regions. The owner and frame checks justify each actual step. -/
private def allocationCaptures (incoming : Std.HashMap Nat (Std.HashSet Nat))
    (units : List LinkedUnit) (pivot : Nat) (factory : Option FactoryBinding) :
    Std.HashMap Nat (Std.HashSet Nat) := Id.run do
  let mut edges := incoming
  for u in units do
    if u.id == pivot then break
    let derives := match u.stmt with
      | .decl .let_ _ (.derived _ _ (.var _) members _) => plainClassMembers members
      | _ => false
    let callsFactory := match u.stmt with
      | .decl _ _ (.call (.var name) args) =>
        factory.any (fun f => u.env.vars.lookup name == some f.cell) && allocOnlyAll args
      | _ => false
    if derives || callsFactory || (u.stmt.allocs.isSome && !u.stmt.inert) then
      for node in (u.env.capture u.stmt.free).nodes do
        if node.addr.region != u.id + 1 then
          let owners := (edges.getD node.addr.region {}).insert (u.id + 1)
          edges := edges.insert node.addr.region owners
  return edges

open LinkedBehavior in
def recordReceiver? (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (units : List LinkedUnit) (pivot : Nat) (checkFactory : Bool := false) : Option (RecordReceiver ready) := do
  let u ← units.find? (fun u => u.id == pivot)
  let .decl _ _ e := u.stmt | none
  guard (memberRead e || nestedReads e)
  let [name] := e.free.eraseDups | none
  let c ← u.env.vars.lookup name
  match bound : ready.cellAt c with
  | none => none
  | some b => do
    let ⟨factory, ⟨known⟩⟩ : (factory : Option FactoryBinding) × PLift (FactoryAt factory ready) ←
      if checkFactory then do
        let ⟨f, fact⟩ ← FactoryBinding.forReceiver? ready units pivot c
        some ⟨some f, fact⟩
      else some ⟨none, ⟨trivial⟩⟩
    let edges := allocationCaptures ((incoming.get.map (·.incoming)).getD {}) units pivot factory
    let excluded := incomingRegionClosure edges c.region
    let factoryRegions := factory.map fun f =>
      (incomingRegionClosure edges f.cell.region, incomingRegionClosure edges f.addr.region)
    let allowed := fun r => !excluded.contains r &&
      !(factoryRegions.any fun regions => regions.1.contains r || regions.2.contains r)
    guard (allowed 0)
    if closed : accessOk ready [] (fun node => allowed node.addr.region) = true then
      return ⟨c, b, bound, allowed, accessOk_sound closed, factory, known⟩
    none

end CoreJS.PrefixProjection
