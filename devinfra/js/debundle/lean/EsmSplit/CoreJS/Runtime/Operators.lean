module

public import EsmSplit.CoreJS.Runtime.Coercion
public import EsmSplit.CoreJS.Runtime.ECMAScript.BigInt
public import EsmSplit.CoreJS.Runtime.Host.Interaction
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

/-! ECMAScript operators over modeled values and the types of known intrinsics. -/

namespace CoreJS

variable {W : World}

def isCallable (s : State W) : Val → Bool
  | .obj a => (s.objAt a).any fun o => o.proxy.map (·.callable) |>.getD o.code.isSome
  | _ => false

/-- Type of a known intrinsic identity, independent of which binding or
property produced it. Opaque identities still require a world observation. -/
def intrinsicType? : String → Option TypeofTag
  | "Number" | "String" | IntrinsicName.symbol | IntrinsicName.symbolFor | IntrinsicName.symbolKeyFor
  | IntrinsicName.array | Array.isArrayHandle | IntrinsicName.regExp
  | IntrinsicName.function | IntrinsicName.object | Object.createHandle
  | Object.definePropertiesHandle | Object.definePropertyHandle | Object.freezeHandle | Object.hasOwnHandle
  | Object.getOwnPropertyDescriptorsHandle | Object.getOwnPropertyNamesHandle
  | Object.getOwnPropertySymbolsHandle | IntrinsicName.reflectOwnKeys
  | Object.isExtensibleHandle | Object.isFrozenHandle | Object.isSealedHandle
  | Object.preventExtensionsHandle | Object.sealHandle
  | IntrinsicName.reflectIsExtensible | IntrinsicName.reflectPreventExtensions
  | "Set.prototype.add" | "Set.prototype.has"
  | IntrinsicName.throwTypeError | Promise.identity | Error.identity => some .function
  | IntrinsicName.math | IntrinsicName.reflect => some .object
  | id => if staticFunctionIdentities.contains id then some .function
    else (CollectionKind.ofHostHandle? id).map fun _ => .function

def HostValue.typeof? (hostTypeof : String → Option String) : HostValue → Option String
  | .identity id => ((intrinsicType? id).map TypeofTag.text).orElse fun _ => hostTypeof id
  | .number _ => some TypeofTag.number.text
  | .undef => some TypeofTag.undefined.text

def typeOf (s : State W) : Val → Except Abort String
  | .undef => pure TypeofTag.undefined.text
  | .null => pure TypeofTag.object.text
  | .bool _ => pure TypeofTag.boolean.text
  | .bigint _ => pure TypeofTag.bigint.text
  | .num _ => pure TypeofTag.number.text
  | .str _ => pure TypeofTag.string.text
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure TypeofTag.symbol.text
  | .obj a => pure (if isCallable s (.obj a) then TypeofTag.function.text else TypeofTag.object.text)
  | .error .. => pure TypeofTag.object.text
  | .host name =>
    match (HostValue.identity name).typeof? W.hostTypeof with
    | some t => pure t
    | none => inspectsHost name

/-! ## BigInt (ECMA-262 § 6.1.6.2) and exponentiation (§ 6.1.6.1.3) -/

/-- Results larger than this many bits stop as `unknown` rather than exhaust memory. -/
def bigintBitLimit : Nat := 1048576

/-- A bitwise operation on two's-complement integers of any size (BigInt::bitwiseOp). -/
def bigintBitwise (f : Bool → Bool → Bool) (a b : Int) : Int :=
  let width := (max a.natAbs b.natAbs).log2 + 2
  let m := 2 ^ width
  let enc (x : Int) : Nat := (x % (m : Int)).toNat
  let r := Nat.bitwise f (enc a) (enc b) % m
  if r ≥ m / 2 then (r : Int) - m else r

/-- `x * 2 ^ shift`, rounding toward −∞ for a negative shift (BigInt::leftShift). -/
def bigintShift (x shift : Int) : Except Abort Int :=
  if shift < 0 then pure (Int.fdiv x (2 ^ shift.natAbs))
  else if x == 0 then pure 0
  else if x.natAbs.log2 + shift.toNat ≤ bigintBitLimit then pure (x * 2 ^ shift.toNat)
  else .error (.unknown "BigInt shift exceeds the modeled size")

/-- BigInt::exponentiate. -/
def bigintPow (base exponent : Int) : Except Abort Int :=
  if exponent < 0 then .error (.error .range "BigInt exponent must be non-negative")
  else if base == 0 then pure (if exponent == 0 then 1 else 0)
  else if base == 1 then pure 1
  else if base == -1 then pure (if exponent % 2 == 0 then 1 else -1)
  else if (base.natAbs.log2 + 1) * exponent.toNat ≤ bigintBitLimit then pure (base ^ exponent.toNat)
  else .error (.unknown "BigInt exponentiation exceeds the modeled size")

/-- The arithmetic and bitwise operators on two BigInts. -/
def bigintArith (op : BinOp) (a b : Int) : Except Abort Val :=
  .bigint <$> match op with
  | .add => pure (a + b)
  | .sub => pure (a - b)
  | .mul => pure (a * b)
  | .div => if b == 0 then .error (.error .range "BigInt division by zero") else pure (a.tdiv b)
  | .mod => if b == 0 then .error (.error .range "BigInt division by zero") else pure (a.tmod b)
  | .exp => bigintPow a b
  | .bitAnd => pure (bigintBitwise (· && ·) a b)
  | .bitOr => pure (bigintBitwise (· || ·) a b)
  | .bitXor => pure (bigintBitwise (· != ·) a b)
  | .shl => bigintShift a b
  | .shr => bigintShift a (-b)
  | .ushr => .error (.error .type "BigInts have no unsigned right shift")
  | _ => .error (.unknown "model: a comparison is not BigInt arithmetic")

/-- How a BigInt compares with a Number, or `none` against NaN (BigInt::lessThan, IsLooselyEqual). -/
def compareBigIntNumber (a : Int) (x : Float) : Option Ordering :=
  if x.isNaN then none
  else if x.isInf then some (if x > 0 then .lt else .gt)
  else
    let f := x.floor
    let i := Num.truncInt f
    if f == x then some (compare a i)
    else some (if a ≤ i then .lt else .gt)

def isOddInteger (x : Float) : Bool :=
  !x.isNaN && !x.isInf && x.floor == x && Num.fmod x 2 != 0

/-- Number::exponentiate. The specification leaves most results to the implementation. The model gives the
special values it fixes, and integer powers whose exact value is a safe integer: V8's fdlibm `pow` returns
those exactly. Every other result stops as `unknown`. -/
def numberExponentiate (base exponent : Float) : Except Abort Float :=
  let inf := Num.inf
  if exponent.isNaN then pure Num.nan
  else if exponent == 0 then pure 1
  else if base.isNaN then pure Num.nan
  else if base == inf then pure (if exponent > 0 then inf else 0)
  else if base == -inf then
    pure (if exponent > 0 then (if isOddInteger exponent then -inf else inf)
      else (if isOddInteger exponent then -0.0 else 0))
  else if base == 0 then
    if Num.isNegZero base then
      pure (if exponent > 0 then (if isOddInteger exponent then -0.0 else 0)
        else (if isOddInteger exponent then -inf else inf))
    else pure (if exponent > 0 then 0 else inf)
  else if exponent.isInf then
    if base.abs == 1 then pure Num.nan
    else if base.abs > 1 then pure (if exponent > 0 then inf else 0)
    else pure (if exponent > 0 then 0 else inf)
  else if base < 0 && exponent.floor != exponent then pure Num.nan
  else if base.floor == base && exponent.floor == exponent && exponent > 0 && exponent ≤ 64 then
    let r := Num.truncInt base ^ (Num.truncInt exponent).toNat
    if r.natAbs ≤ 2 ^ 53 then pure (Float.ofInt r)
    else .error (.unknown "the implementation approximates this exponentiation")
  else .error (.unknown "the implementation approximates this exponentiation")

def BinOp.comparison : BinOp → Bool
  | .eq | .ne | .strictEq | .strictNe | .lt | .le | .gt | .ge => true
  | _ => false

/-- A Number-side operand that ToNumeric turns into a Number without running code. -/
def Val.numberLike : Val → Bool
  | .num _ | .bool _ | .undef | .null | .str _ => true
  | _ => false

/-- `===`. Whether two error objects of the engine are one object is not recorded. -/
def strictEq (a b : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Bool :=
  match a, b with
  | .host a, .host b =>
    if (intrinsicType? a).isSome && (intrinsicType? b).isSome then pure (a == b)
    else match hostObject a, hostObject b with
      | some left, some right => pure (left.identity == right.identity)
      | none, _ => inspectsHost a
      | _, none => inspectsHost b
  | .host name, other | other, .host name =>
    -- SameValue also uses this path without a world. An intrinsic object
    -- cannot be the primitive on the other side of a descriptor check.
    if (hostObject name).isSome then pure false
    else if other.primitive?.isSome then
      match intrinsicType? name with
      | some .object | some .function => pure false
      | _ => inspectsHost name
    else inspectsHost name
  | .error .., .error .. => .error (.unknown "two engine errors are compared")
  | .undef, .undef | .null, .null => pure true
  | .wellKnownSymbol a, .wellKnownSymbol b => pure (a == b)
  | .bool a, .bool b => pure (a == b)
  | .bigint a, .bigint b => pure (a == b)
  | .num a, .num b => pure (a == b)
  | .str a, .str b => pure (a == b)
  | .symbol a, .symbol b => pure (a == b)
  | .registeredSymbol a, .registeredSymbol b => pure (a == b)
  | .obj a, .obj b => pure (a == b)
  | _, _ => pure false

/-- `SameValue`: as `===`, but a NaN is itself and the two zeros differ. -/
def sameValue : Val → Val → Except Abort Bool
  | .num a, .num b =>
    pure (if a.isNaN then b.isNaN else a == b && Num.isNegZero a == Num.isNegZero b)
  | a, b => strictEq a b

/-- `==`. A host object is loosely equal to null and undefined only if
it has the HTMLDDA internal slot (ECMA-262 Annex B). -/
def looseEq (a b : Val) (hostObject : String → Option HostObjectIdentity) : Except Abort Bool :=
  match a, b with
  | .host name, .null | .host name, .undef | .null, .host name | .undef, .host name =>
    match hostObject name with
    | some object => pure object.htmlDda
    | none => inspectsHost name
  | .host _, .host _ => strictEq a b hostObject
  | .host name, _ | _, .host name => inspectsHost name
  | .obj x, .obj y => pure (x == y)
  | .error .., .error .. => .error (.unknown "two engine errors are compared")
  | .bigint x, .bigint y => pure (x == y)
  | .str x, .str y => pure (x == y)
  | .wellKnownSymbol a, .wellKnownSymbol b => pure (a == b)
  | .symbol x, .symbol y => pure (x == y)
  | .registeredSymbol x, .registeredSymbol y => pure (x == y)
  | _, _ =>
    if isNullish a || isNullish b then pure (isNullish a && isNullish b)
    else
      match a, b with
      | .obj _, .error .. | .error .., .obj _ => pure false
      | .obj _, _ | _, .obj _ | .error .., _ | _, .error .. => needsPrimitive
      | .wellKnownSymbol _, _ | _, .wellKnownSymbol _ | .symbol _, _ | _, .symbol _
      | .registeredSymbol _, _ | _, .registeredSymbol _ => pure false
      | .bigint x, .str s | .str s, .bigint x => pure (BigInt.ofString? s == some x)
      | .bigint x, other | other, .bigint x => do
        pure (compareBigIntNumber x (← toNumber other) == some .eq)
      | _, _ => do
        pure ((← toNumber a) == (← toNumber b))

/-- The relational operators on operands that are not both BigInt-related. -/
def relationalOther (num : Float → Float → Bool) (str : Ordering → Bool) : Val → Val → Except Abort Bool
  | .str a, .str b => pure (str (compare a b))
  | .wellKnownSymbol _, .obj _ | .wellKnownSymbol _, .error .. | .symbol _, .obj _ | .symbol _,
    .error .. | .registeredSymbol _, .obj _ | .registeredSymbol _, .error .. => needsPrimitive
  | .wellKnownSymbol _, .host name | .symbol _, .host name | .registeredSymbol _, .host name =>
    inspectsHost name
  | a, b => do
    pure (num (← toNumber a) (← toNumber b))

/-- The relational operators compare two strings by UTF-16 code unit and convert other
primitive operands to numbers. IEEE comparisons all return false for an unordered pair.
A BigInt compares with a Number or a numeric string by mathematical value (IsLessThan). -/
def relational (num : Float → Float → Bool) (str : Ordering → Bool) (a b : Val) : Except Abort Bool :=
  match a, b with
  | .bigint x, .bigint y => pure (str (compare x y))
  | .bigint x, .str s => pure ((BigInt.ofString? s).any fun y => str (compare x y))
  | .str s, .bigint y => pure ((BigInt.ofString? s).any fun x => str (compare x y))
  | .bigint x, other =>
    if other.numberLike then do pure ((compareBigIntNumber x (← toNumber other)).any str)
    else relationalOther num str a b
  | other, .bigint y =>
    if other.numberLike then do pure ((compareBigIntNumber y (← toNumber other)).any fun o => str o.swap)
    else relationalOther num str a b
  | _, _ => relationalOther num str a b

/-- An int32 as its 32 bits, and back. -/
def bits32 (i : Int) : Nat :=
  (Int.emod i (2 ^ 32)).toNat

def int32Of (u : Nat) : Int :=
  if u % 2 ^ 32 ≥ 2 ^ 31 then ((u % 2 ^ 32 : Nat) : Int) - 2 ^ 32 else ((u % 2 ^ 32 : Nat) : Int)

def ofInt32 (i : Int) : Val :=
  .num (Float.ofInt i)

/-- `binop` once neither operand needs BigInt arithmetic. -/
def binopNumeric (op : BinOp) (a b : Val) (hostObject : String → Option HostObjectIdentity) :
    Except Abort Val :=
  let arith (f : Float → Float → Float) : Except Abort Val := do
    let x ← toNumber a
    pure (.num (f x (← toNumber b)))
  let bits (f : Nat → Nat → Nat) : Except Abort Val := do
    let x ← toNumber a
    pure (ofInt32 (int32Of (f (bits32 (Num.toInt32 x)) (bits32 (Num.toInt32 (← toNumber b))))))
  match op with
  | .add =>
    match a, b with
    | .obj _, _ | _, .obj _ | .error .., _ | _, .error .. => needsPrimitive
    | .wellKnownSymbol _, .host name | .symbol _, .host name | .registeredSymbol _, .host name =>
      inspectsHost name
    | .str x, _ => do
      pure (.str (x ++ (← toStr b)))
    | _, .str y => do
      pure (.str ((← toStr a) ++ y))
    | _, _ => arith (· + ·)
  | .sub => arith (· - ·)
  | .mul => arith (· * ·)
  | .div => arith (· / ·)
  | .mod => arith Num.fmod
  | .bitAnd => bits (· &&& ·)
  | .bitOr => bits (· ||| ·)
  | .bitXor => bits (· ^^^ ·)
  | .shl => do
    let x ← toNumber a
    pure (ofInt32 (int32Of (bits32 (Num.toInt32 x) <<< (Num.toUint32 (← toNumber b) % 32))))
  | .shr => do
    let x ← toNumber a
    pure (ofInt32 (Int.fdiv (Num.toInt32 x) (2 ^ (Num.toUint32 (← toNumber b) % 32))))
  | .ushr => do
    let x ← toNumber a
    pure (.num (Float.ofNat (Num.toUint32 x >>> (Num.toUint32 (← toNumber b) % 32))))
  | .exp => do
    let x ← toNumber a
    pure (.num (← numberExponentiate x (← toNumber b)))
  | .eq => .bool <$> looseEq a b hostObject
  | .ne => (fun r => .bool !r) <$> looseEq a b hostObject
  | .strictEq => .bool <$> strictEq a b hostObject
  | .strictNe => (fun r => .bool !r) <$> strictEq a b hostObject
  | .lt => .bool <$> relational (fun x y => decide (x < y)) (· == .lt) a b
  | .le => .bool <$> relational (fun x y => decide (x ≤ y)) (· != .gt) a b
  | .gt => .bool <$> relational (fun x y => decide (x > y)) (· == .gt) a b
  | .ge => .bool <$> relational (fun x y => decide (x ≥ y)) (· != .lt) a b

def binop (op : BinOp) (a b : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Val :=
  match a, b with
  | .bigint x, .bigint y =>
    if op.comparison then binopNumeric op a b hostObject else bigintArith op x y
  | .bigint _, other | other, .bigint _ =>
    -- `+` with a string concatenates; the other arithmetic operators require two BigInts.
    if op.comparison || (op == .add && other matches .str _) || !other.numberLike then
      binopNumeric op a b hostObject
    else .error (.error .type "cannot mix BigInt and other types")
  | _, _ => binopNumeric op a b hostObject

/-- Changing the classifier preserves a numeric result because only equality
consults it, and equality produces booleans. -/
theorem binopNumeric_numericResult {op : BinOp} {a b : Val} {n : Float}
    (result : binopNumeric op a b (fun _ => none) = .ok (.num n)) (hostObject : String → Option HostObjectIdentity) :
    binopNumeric op a b hostObject = .ok (.num n) := by
  cases op <;> try exact result
  all_goals
    simp only [binopNumeric, Functor.map, Except.map] at result
    split at result <;> cases result

theorem binop_numericResult {op : BinOp} {a b : Val} {n : Float}
    (result : binop op a b = .ok (.num n)) (hostObject : String → Option HostObjectIdentity) :
    binop op a b hostObject = .ok (.num n) := by
  unfold binop at result ⊢
  split at result <;> (try dsimp only) <;> (repeat' split at result) <;> (repeat' split) <;>
    first
    | exact binopNumeric_numericResult result hostObject
    | exact result
    | cases result
    | simp_all

/-- String operands of loose inequality compare their contents without coercion. -/
theorem binop_ne_strings (a b : JSString) : binop .ne (.str a) (.str b) = .ok (.bool (!(a == b))) :=
  rfl

/-- String(value) differs from ToString for symbols. Object conversion
requires ToPrimitive, so keep the coercion refusal from toStr. -/
def stringCallText : Val → Except Abort JSString
  | .wellKnownSymbol sym => pure (("Symbol(" ++ sym.description ++ ")" : String) : JSString)
  | .registeredSymbol key => pure (("Symbol(" : String) ++ key ++ (")" : String))
  | .symbol _ => .error (.unknown "String reads the description of a fresh symbol")
  | v => toStr v

def unop (s : State W) (op : UnOp) (v : Val) : Except Abort Val :=
  match op with
  | .neg =>
    match v with
    | .bigint n => pure (.bigint (-n))
    | _ => (fun x => .num (-x)) <$> toNumber v
  | .pos =>
    match v with
    | .bigint _ => .error (.error .type "cannot convert a BigInt value to a number")
    | _ => .num <$> toNumber v
  | .not => (fun b => .bool !b) <$> toBoolean v W.hostObject
  | .bitNot =>
    match v with
    | .bigint n => pure (.bigint (-n - 1))
    | _ => (fun x => ofInt32 (-(Num.toInt32 x) - 1)) <$> toNumber v
  | .typeof => (fun name => .str name) <$> typeOf s v
  | .void => pure .undef
  | .toString => .str <$> toStr v
  | .string => .str <$> stringCallText v

/-- Does `&&`, `||` or `??` stop at its left operand? -/
def shortCircuits (op : LogOp) (v : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Bool :=
  match op, v with
  | .nullish, .undef | .nullish, .null => pure false
  | .nullish, .host name =>
    if (hostObject name).isSome then pure true else inspectsHost name
  | .nullish, _ => pure true
  | .and, _ => (!·) <$> toBoolean v hostObject
  | .or, _ => toBoolean v hostObject

/-- A binding read may already settle `typeof`. Commit the state of that
read when it does; otherwise use the world's direct observation on the
original state. The two alternatives never execute two getter effects. -/
def World.observeBindingType (w : World) (name : String) (s : w.σ) : Option (HostResult × w.σ) :=
  (do
    let (value, next) ← w.hostRef (.binding name) s
    let t ← value.typeof? w.hostTypeof
    return (HostResult.ret (.str t), next)).orElse fun _ => w.globalTypeof name s

def observeGlobalTypeof (name : String) : M W Val := fun s =>
  match W.observeBindingType name s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => unknown s!"unsupported host typeof {name}" s

end CoreJS

end
