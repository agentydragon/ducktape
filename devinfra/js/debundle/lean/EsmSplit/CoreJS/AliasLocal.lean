module

public import EsmSplit.CoreJS.AliasPair
public import EsmSplit.CoreJS.LinkedPivotStructure

public section

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

/-- A successful declaration supplies the cell. Keep that fact through
local steps in other regions; forget it at an unrecognized step. -/
@[expose] def trackInit (c : Addr) (known : Bool) (u : LinkedUnit) : Bool :=
  declaresCell c u || (known && localPivotOk u && c.region != u.id + 1)

@[expose] def readable (ready : State World.probe) (c : Addr) (pre : List LinkedUnit) : Bool :=
  writableAt ready c || ((ready.cellAt c).isSome && pre.foldl (trackInit c) false)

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

private def aliasPartner (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ _ (.obj _) | .decl _ _ (.func _) | .decl _ _ (.regexp _) => true
  | .decl _ _ e => e.isLiteral || e.literalArithmetic
  | _ => false

/-- Source readiness belongs to this prefix, not to the pair in isolation. -/
inductive AliasLocal (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) : Prop where
  | checked (alias : Alias ready a)
      (apart : a.id ≠ b.id) (away : alias.source.region ≠ b.id + 1)
      (owns : localPivotOk b = true) (live : readable ready alias.source pre = true)
      (partner : ∃ kind name e cell, b.stmt = .decl kind name e ∧
        b.env.vars.lookup name = some cell ∧ (kind = .var → Writable ready cell) ∧
        PartnerInit ready b.id e)

def aliasLocal? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (AliasLocal ready pre a b)) := do
  guard (aliasPartner b)
  let alias ← alias? ready a
  if valid : a.id ≠ b.id ∧ alias.source.region ≠ b.id + 1 ∧ localPivotOk b = true ∧
      readable ready alias.source pre = true then
    match shape : b.stmt with
    | .decl kind name e =>
      match linked : b.env.vars.lookup name with
      | some cell => do
        let ⟨writable⟩ ← declWritable? kind ready cell
        let ⟨init⟩ ← partnerInit? ready b.id e
        return ⟨.checked alias valid.1 valid.2.1 valid.2.2.1 valid.2.2.2
          ⟨kind, name, e, cell, shape, linked, writable, init⟩⟩
      | none => none
    | _ => none
  else none

end CoreJS.ExactProjectedSwap

end
