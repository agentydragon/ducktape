module

public import EsmSplit.CoreJS.AliasPair
public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure

public section

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

/-- A record field holds a primitive literal or a minified boolean. -/
inductive LiteralFieldValue : Expr → Prop where
  | primitive {e} : e.isLiteral = true → LiteralFieldValue e
  | notNumber (n : Float) : LiteralFieldValue (.unary .not (.num n))

private def literalFieldValue? : (e : Expr) → Option (PLift (LiteralFieldValue e))
  | .unary .not (.num n) => some ⟨.notNumber n⟩
  | e => if literal : e.isLiteral = true then some ⟨.primitive literal⟩ else none

/-- The fields of a record with static string keys and local values. -/
inductive LiteralFields : List PropDef → List String → Prop where
  | nil : LiteralFields [] []
  | cons {key value name props names} : key.toString? = some name →
      LiteralFieldValue value → LiteralFields props names →
      LiteralFields (.init (.str key) value :: props) (name :: names)

def literalFields? : (props : List PropDef) → Option ((names : List String) ×' LiteralFields props names)
  | [] => some ⟨[], .nil⟩
  | .init (.str key) value :: props => do
    match decoded : key.toString? with
    | none => none
    | some name => do
      let ⟨field⟩ ← literalFieldValue? value
      let ⟨names, checked⟩ ← literalFields? props
      return ⟨name :: names, .cons decoded field checked⟩
  | _ => none

inductive PartnerInit (ready : State World.probe) (id : Nat) : Expr → Prop where
  | literal {e} (ok : e.isLiteral = true) : PartnerInit ready id e
  | arithmetic {e} (ok : e.literalArithmetic = true) : PartnerInit ready id e
  | func {f} (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) :
      PartnerInit ready id (.func f)
  | regexp {data} (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) :
      PartnerInit ready id (.regexp data)
  | record {props names} (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size)
      (fields : LiteralFields props names) (distinct : names.Nodup) :
      PartnerInit ready id (.obj props)

def partnerInit? (ready : State World.probe) (id : Nat) :
    (e : Expr) → Option (PLift (PartnerInit ready id e))
  | .func _ =>
    if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then some ⟨.func rows⟩ else none
  | .regexp _ =>
    if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then some ⟨.regexp rows⟩ else none
  | .obj props => do
    let ⟨names, fields⟩ ← literalFields? props
    if ok : (id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) ∧ names.Nodup then
      return ⟨.record ok.1 fields ok.2⟩
    else none
  | e => if ok : e.isLiteral then some ⟨.literal ok⟩
    else if ok : e.literalArithmetic then some ⟨.arithmetic ok⟩ else none

end CoreJS.ExactProjectedSwap

end
