module

public import EsmSplit.CoreJS.StableIntrinsicDescriptor

@[expose] public section

namespace CoreJS.StableIntrinsic

/-- Recognition is structural: the exact descriptor, operands and supported
registry call are available without committing to any evaluation strategy. -/
inductive ValueShape (d : StableIntrinsic) : Expr → Type where
  | read (direct : d.DirectRead) : ValueShape d d.readExpr
  | registry (direct : d.DirectRead) (registry : d.property.value = .identity IntrinsicName.symbolFor)
      (text : JSString) : ValueShape d (d.registryExpr text)
  | divide (direct : d.DirectRead) {bits} (number : d.property.value = .number bits)
      (denominator : Float) : ValueShape d (.binary .div d.readExpr (.num denominator))

def recognize? (d : StableIntrinsic) (e : Expr) : Option (ValueShape d e) := do
  let ⟨direct⟩ ← d.directRead?
  if registry : d.property.value = .identity IntrinsicName.symbolFor then
    if let some ⟨text, eq⟩ := d.registryMatch e then
      return eq.symm ▸ ValueShape.registry direct registry text
  if let some ⟨eq⟩ := d.readMatch e then
    return eq.symm ▸ ValueShape.read direct
  match he : e with
  | .binary .div left (.num denominator) =>
    match kind : d.property.value with
    | .number _ =>
      let ⟨eq⟩ ← d.readMatch left
      return (by rw [he, eq]; exact .divide direct kind denominator)
    | _ => none
  | _ => none

structure Selection (entries : List StableIntrinsic) (e : Expr) where
  descriptor : StableIntrinsic
  member : descriptor ∈ entries
  shape : ValueShape descriptor e

/-- Select in promise order, retaining the exact descriptor that justified
the whole expression (including a possible registry call or division). -/
def selectValue? (entries : List StableIntrinsic) (e : Expr) :
    Option (Selection entries e) :=
  entries.attach.findSome? fun ⟨d, mem⟩ => do
    let shape ← d.recognize? e
    return ⟨d, mem, shape⟩

end CoreJS.StableIntrinsic

end
