module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! Syntactic conditions used to certify completion, including computed
object keys and static field initializers. No evaluator runs these checks. -/

namespace CoreJS

/-- The decoded name of a string literal key. -/
def Expr.keyName? : Expr → Option String
  | .str k => k.toString?
  | _ => none

/-- The decoded names of object literal entries. -/
def propNames : List PropDef → List String
  | [] => []
  | .init k _ :: ps | .method k _ :: ps => k.keyName?.toList ++ propNames ps
  | _ :: ps => propNames ps

/-- Decoded names of static fields, and of static methods and accessors. -/
def staticFieldNames : List ClassMember → List String
  | [] => []
  | .field true k _ :: ms => k.keyName?.toList ++ staticFieldNames ms
  | _ :: ms => staticFieldNames ms

def staticMemberNames : List ClassMember → List String
  | [] => []
  | .method true k _ :: ms | .getter true k _ :: ms | .setter true k _ :: ms =>
    k.keyName?.toList ++ staticMemberNames ms
  | _ :: ms => staticMemberNames ms

mutual
/-- The bindings read as computed object literal keys. Static class field
initializers in the total fragment read nothing. -/
def Expr.keyReads : Expr → List Name
  | .obj props => keyReadsProps props
  | .arr elems => keyReadsAll elems
  | _ => []
def keyReadsAll : List Expr → List Name
  | [] => []
  | e :: es => e.keyReads ++ keyReadsAll es
def keyReadsProps : List PropDef → List Name
  | [] => []
  | .init k v :: ps => k.readsNow ++ v.keyReads ++ keyReadsProps ps
  | _ :: ps => keyReadsProps ps
end

/-- A computed key that completes once a binding it reads holds a `keyable` value. -/
def Expr.keyTotal : Expr → Bool
  | .str s => s.toString?.isSome
  | .undef | .null | .bool _ | .num _ | .var _ => true
  | e@(.binary ..) => e.literalArithmetic
  | _ => false

/-- Data properties with `keyTotal` keys and primitive literal or literal
arithmetic values. The keys may repeat: each definition replaces a
configurable property whose value is plain. -/
def keyedProps : List PropDef → Bool
  | [] => true
  | .init k v :: ps => k.keyTotal && (v.isLiteral || v.literalArithmetic) && keyedProps ps
  | _ :: _ => false

mutual
/-- The fragment proven to complete: as `Expr.ready`, with decodable literal
keys, `!` only on literals, and static class fields with distinct names that
read nothing. An object literal has distinct string literal keys, or
`keyedProps`. -/
def Expr.total : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ | .host _ | .this | .func _
  | .regexp _ => true
  | e@(.binary ..) => e.literalArithmetic
  | e@(.seq ..) => e.padded
  | .unary op operand => localUnaryOperand op operand && operand.isLiteral
  | .cls _ _ _ members =>
    totalMembers members && (staticFieldNames members).Nodup &&
      (staticFieldNames members).all fun x =>
        !(staticMemberNames members).contains x && !["length", "name", "prototype"].contains x
  | .arr elems => totalAll elems
  | .obj props => totalProps props && (propNames props).Nodup || keyedProps props
  | _ => false
def totalAll : List Expr → Bool
  | [] => true
  | e :: es => e.total && totalAll es
def totalProps : List PropDef → Bool
  | [] => true
  | .init (.str k) v :: ps => k.toString?.isSome && v.total && totalProps ps
  | .method (.str k) _ :: ps => k.toString?.isSome && totalProps ps
  | _ :: _ => false
def totalMembers : List ClassMember → Bool
  | [] => true
  | .method static (.str k) _ :: ms | .getter static (.str k) _ :: ms
  | .setter static (.str k) _ :: ms =>
    k.toString?.isSome && (!static || k.toString? != some "prototype") && totalMembers ms
  | .field static (.str k) init :: ms =>
    k.toString?.isSome &&
        (!static || (init.total && init.readsNow.isEmpty && init.keyReads.isEmpty)) &&
      totalMembers ms
  | _ :: _ => false
end

/-- A value `ToPropertyKey` converts to a string key: a primitive other than
a symbol or a string with an isolated surrogate. -/
def Val.keyable : Val → Bool
  | .undef | .null | .bool _ | .num _ => true
  | .str s => s.toString?.isSome
  | _ => false

/-- An initializer whose value is `keyable`: a primitive literal other than a
string with an isolated surrogate, or literal arithmetic. -/
def Expr.keyLiteral (e : Expr) : Bool :=
  e.isLiteral && e.keyTotal || e.literalArithmetic

end CoreJS

end
