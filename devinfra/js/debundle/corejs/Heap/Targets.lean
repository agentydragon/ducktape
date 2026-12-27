module

public import CoreJS.Heap.Graph
public import Std.Data.HashSet.Basic

@[expose] public section

/-! The regions that a row of objects refers to. -/

namespace CoreJS

def objectTargets (targets : Std.HashSet Nat) (o : Obj) : Std.HashSet Nat := Id.run do
  let mut targets := targets
  if let some proto := o.proto then
    targets := targets.insert proto.region
  for (_, p) in o.props do
    for node in p.nodes do
      targets := targets.insert node.addr.region
  if let some code := o.code then
    match code with
    | .opaque _ _ cells _ =>
      for cell in cells do
        if let some addr := cell then
          targets := targets.insert addr.region
    | code =>
      for node in code.nodes do
        targets := targets.insert node.addr.region
  for node in o.internalNodes do
    targets := targets.insert node.addr.region
  return targets

/-- The capture list of an opaque function. -/
def Obj.opaqueCells? (o : Obj) : Option (List (Option Addr)) :=
  match o.code with
  | some (.opaque _ _ cells _) => some cells
  | _ => none

/-- Whether `cells` is the list `last` (a pointer comparison when it is). -/
def sameCells (cells : List (Option Addr)) : Option (List (Option Addr)) → Bool
  | some last => withPtrEq cells last (fun _ => cells == last) (fun h => by simp [h])
  | none => false

/-- `objectTargets` over a row. An opaque statement hands its functions one
capture list, often every binding of its module, so a list equal to the
previous function's adds no target and is skipped. -/
def rowTargets (row : Array Obj) : Std.HashSet Nat := Id.run do
  let mut targets : Std.HashSet Nat := {}
  let mut last : Option (List (Option Addr)) := none
  for o in row do
    match o.opaqueCells? with
    | some cells =>
      targets := objectTargets targets (if sameCells cells last then { o with code := none } else o)
      last := some cells
    | none => targets := objectTargets targets o
  return targets

end CoreJS

end
