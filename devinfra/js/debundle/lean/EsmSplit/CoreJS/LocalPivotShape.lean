module

public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.StableIntrinsicRecognition
public import EsmSplit.CoreJS.Transformation.Initializer.StringInitializerShape

@[expose] public section

namespace CoreJS.LinkedBehavior

inductive PureShape (ps : List HostPromise) (e : Expr) : Prop where
  | padded (hit : e.padded = true)
  | string (shape : StringShape (KnownString (fun _ => none)) e)
  | intrinsic (d : StableIntrinsic) (mem : d ∈ HostPromise.intrinsics ps) (shape : StableIntrinsic.ValueShape d e)

def pureShape? (ps : List HostPromise) (e : Expr) : Option (PLift (PureShape ps e)) := do
  if hit : e.padded then return ⟨.padded hit⟩
  if let some shape := knownStringShape? (fun _ => none) e then return ⟨.string shape⟩
  let ⟨d, mem, shape⟩ ← StableIntrinsic.selectValue? (HostPromise.intrinsics ps) e
  return ⟨.intrinsic d mem shape⟩

/-- Evidence shared by pivot nomination and the locality proof. Declarations
outside the structural fragment need both the region check for a resolved write and the initializer
rule's own operands and effective host promises. -/
inductive LocalPivotShape (ps : List HostPromise) : LinkedUnit → Prop where
  | structural {u} (ok : localPivotOk u = true) : LocalPivotShape ps u
  | decl {id kind name e env} (owned : inRegion (id+1) env name = true)
      (rhs : PureShape ps e ∨ AllocationShape ps e) : LocalPivotShape ps (id, .decl kind name e, env)

def localPivotShape? (ps : List HostPromise) (u : LinkedUnit) : Option (PLift (LocalPivotShape ps u)) := do
  if ok : localPivotOk u then return ⟨.structural ok⟩
  match hu : u with
  | (id, .decl _ name e, env) =>
    if own : inRegion (id+1) env name then
      if let some ⟨shape⟩ := pureShape? ps e then return ⟨hu.symm ▸ LocalPivotShape.decl own (.inl shape)⟩
      let ⟨shape⟩ ← allocationShape? ps e
      return ⟨hu.symm ▸ LocalPivotShape.decl own (.inr shape)⟩
    else none
  | _ => none

end CoreJS.LinkedBehavior

end
