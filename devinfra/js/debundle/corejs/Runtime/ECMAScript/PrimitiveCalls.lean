module

public import CoreJS.Runtime.ECMAScript.String.CodeUnits
public import CoreJS.Runtime.Operators

public section

/-! Standard calls on primitive inputs used during startup. Calls requiring
object coercion or deployment input stay in the embedding. -/

namespace CoreJS.NativePrimitiveCalls

/-- Coerce every argument, even after NaN: a later conversion can still fail.
For equal zeros max prefers +0 and min prefers -0. -/
private def mathExtremum (maximum : Bool) (args : List Primitive) : Except Abort Float :=
  args.foldlM (fun current arg => do
    let x ← toNumber arg.val
    if x.isNaN then return x
    let preferZero := x == 0 && current == 0 && ((x.toBits == 0) == maximum)
    return if preferZero || (if maximum then current < x else x < current) then x else current)
    (if maximum then -Num.inf else Num.inf)

inductive NumericOperation where
  | max | min | parseFloat | abs | sign | floor | ceil | trunc | imul | number | clz32
  | atan2 | cos | sin | sqrt
  deriving BEq

def numericOperation? : HostIdentity → Option NumericOperation
  | (.intrinsic ⟨"%Math.max%"⟩) => some .max
  | (.intrinsic ⟨"%Math.min%"⟩) => some .min
  | (.intrinsic ⟨"%parseFloat%"⟩) => some .parseFloat
  | (.intrinsic ⟨"%Math.atan2%"⟩) => some .atan2
  | (.intrinsic ⟨"%Math.cos%"⟩) => some .cos
  | (.intrinsic ⟨"%Math.sin%"⟩) => some .sin
  | (.intrinsic ⟨"%Math.sqrt%"⟩) => some .sqrt
  | (.intrinsic ⟨"%Math.abs%"⟩) => some .abs
  | (.intrinsic ⟨"%Math.sign%"⟩) => some .sign
  | (.intrinsic ⟨"%Math.floor%"⟩) => some .floor
  | (.intrinsic ⟨"%Math.ceil%"⟩) => some .ceil
  | (.intrinsic ⟨"%Math.trunc%"⟩) => some .trunc
  | (.intrinsic ⟨"%Math.imul%"⟩) => some .imul
  | (.intrinsic ⟨"%Number%"⟩) => some .number
  | (.intrinsic ⟨"%Math.clz32%"⟩) => some .clz32
  | _ => none

/-- Writable methods provided by the reference realm itself. A different
world can answer the same property read with a different function. This
does not add a stable-read premise to the layout checker. -/
def referenceMathMember? (owner : HostIdentity) (key : String) : Option HostValue := do
  guard (owner == IntrinsicName.math)
  let fn := (.intrinsic (.member "Math" key))
  match ← numericOperation? fn with
  | .atan2 | .cos | .sin | .sqrt => return .identity fn
  | _ => none

private def evalNumeric (op : NumericOperation) (args : List Primitive) : Except Abort Float := do
  let first := args.headD .undef
  match op with
  | .max => mathExtremum true args
  | .min => mathExtremum false args
  | .parseFloat =>
    let text ← toStr first.val
    return Num.parseFloat (text.units.map (Char.ofNat ∘ UInt16.toNat))
  | .atan2 =>
    -- [Math.atan2](https://tc39.es/ecma262/#sec-math.atan2) converts y
    -- then x, even when y is NaN. Binary64 atan2 preserves the signs of
    -- both zeros and implements the quadrant rules for infinite arguments.
    let y ← toNumber first.val
    let x ← toNumber (args[1]?.getD Primitive.undef).val
    return Float.atan2 y x
  -- Use the platform binary64 operations for the implementation-approximated
  -- results. In particular, sin and sqrt preserve -0 and cos(±0) is 1.
  | .cos => return (← toNumber first.val).cos
  | .sin => return (← toNumber first.val).sin
  | .sqrt => return (← toNumber first.val).sqrt
  | .abs => return (← toNumber first.val).abs
  | .sign =>
    let n ← toNumber first.val
    -- Math.sign preserves both zero signs, unlike a comparison-based result.
    return if n.isNaN || n == 0 then n else if n < 0 then -1 else 1
  | .floor => return (← toNumber first.val).floor
  -- Binary64 ceil keeps -0 for inputs in (-1, -0].
  | .ceil => return (← toNumber first.val).ceil
  | .trunc =>
    let n ← toNumber first.val
    -- Stay in binary64 to preserve negative zero and infinities.
    return if n < 0 then n.ceil else n.floor
  | .imul =>
    let x ← toNumber first.val
    let y ← toNumber (args[1]?.getD Primitive.undef).val
    -- The product can require all 64 bits before reduction to signed int32.
    return Float.ofInt (int32Of (Num.toUint32 x * Num.toUint32 y))
  | .number => toNumber (args.headD (.num 0)).val
  | .clz32 =>
    let word := Num.toUint32 (← toNumber first.val)
    return Float.ofNat (if word == 0 then 32 else 31 - word.log2)

/-- Supported native numeric calls on primitive inputs. -/
def numericCall (fn : HostIdentity) (args : List Primitive) : Option HostResult := do
  let op ← numericOperation? fn
  match evalNumeric op args with
  | .ok n => return .ret (.num n)
  | .error (.error kind message) => return .error kind message
  | .error (.resource bound) => return .resource bound
  | .error (.unknown reason) => return .unknown reason

/-- Dispatch by intrinsic identity. With primitive string receiver and query, ToString
is the identity and IsRegExp is false without a property lookup. Only
[endsWith](https://tc39.es/ecma262/#sec-string.prototype.endswith) defaults an
undefined position to the length. Compare code units even inside surrogate pairs. -/
def stringSearch (fn : HostIdentity) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  let .str input := receiver | none
  let .str query :: rest := args | none
  let source := input.units
  let needle := query.units
  let position := rest.headD .undef
  let offset ← match fn, position with
    | (.intrinsic ⟨"%String.prototype.endsWith%"⟩), .undef => some source.length
    | _, _ => (stringBound source.length position).toOption
  match fn with
  | (.intrinsic ⟨"%String.prototype.startsWith%"⟩) => return .ret (.bool (needle.isPrefixOf (source.drop offset)))
  | (.intrinsic ⟨"%String.prototype.endsWith%"⟩) =>
    return .ret (.bool (needle.length ≤ offset && needle.isPrefixOf (source.drop (offset - needle.length))))
  | (.intrinsic ⟨"%String.prototype.includes%"⟩) => return .ret (.bool (stringIndexOf source needle offset).isSome)
  | (.intrinsic ⟨"%String.prototype.indexOf%"⟩) =>
    match stringIndexOf source needle offset with
    | some i => return .ret (.num (Float.ofNat i))
    | none => return .ret (.num (-1))
  | _ => none

/-- ASCII case conversion needs only simple one-to-one mappings. -/
def asciiCase (fn : HostIdentity) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  guard (args.isEmpty && (fn == (.intrinsic ⟨"%String.prototype.toLowerCase%"⟩) || fn == (.intrinsic ⟨"%String.prototype.toUpperCase%"⟩)))
  let .str input := receiver | none
  guard (input.units.all (fun unit => unit.toNat < 128))
  let text ← input.toString?
  let converted := if fn == (.intrinsic ⟨"%String.prototype.toUpperCase%"⟩) then text.toUpper else text.toLower
  return .ret (.str converted)

/-- Encode the UTF-8 octets of a well-formed JavaScript string, preserving the
ECMAScript uriComponentUnescaped characters. Isolated surrogates raise URIError. -/
def encodeComponent (input : JSString) : Request := Id.run do
  let some text := input.toString? | return .throw (.error .uri "URI malformed")
  let hex := fun n => Char.ofNat (if n < 10 then 48 + n else 55 + n)
  let mut output := ""
  for byte in text.toUTF8 do
    let n := byte.toNat
    let c := Char.ofNat n
    if n < 128 && (c.isAlphanum || "-_.!~*'()".contains c) then
      output := output.push c
    else
      output := ((output.push '%').push (hex (n / 16))).push (hex (n % 16))
  return .done (.prim (.str output))

/-- The case mapping used by startup is ASCII, with no explicit locale.
Lowercase `i` is locale-sensitive (for example in Turkish and Azerbaijani). -/
def asciiLocaleUpperCase (text : JSString) : Option JSString := do
  let value ← text.toString?
  guard (value.toList.all (fun c => c.toNat < 0x80 && c != 'i'))
  return (value.toUpper : JSString)

def primitiveCall (fn : HostIdentity) (self : Primitive) (args : List Primitive) : Option HostResult :=
  let stringResult (result : Except Abort JSString) : HostResult := match result with
    | .ok value => .ret (.str value)
    | .error (.error kind msg) => .error kind msg
    | .error (.resource bound) => .resource bound
    | .error (.unknown why) => .unknown why
  match fn, self, args with
  | IntrinsicName.stringFromCharCode, _, args => some (stringResult (stringFromCharCode args))
  | (.intrinsic ⟨"%String.prototype.charAt%"⟩), .str text, args
  | (.intrinsic ⟨"%String.prototype.charCodeAt%"⟩), .str text, args =>
    match toNumber (args.headD .undef).val with
    | .ok n =>
      let i := Num.truncInt n
      let unit := if n.isInf || i < 0 then none else text.units[i.toNat]?
      if fn == (.intrinsic ⟨"%String.prototype.charAt%"⟩) then
        some (.ret (.str (JSString.ofUnits unit.toList)))
      else
        some (.ret (.num (unit.map (fun c => Float.ofNat c.toNat) |>.getD Num.nan)))
    | .error (.error k msg) => some (.error k msg)
    | .error (.resource bound) => some (.resource bound)
    | .error (.unknown why) => some (.unknown why)
  | (.intrinsic ⟨"%String.prototype.codePointAt%"⟩), .str text, args =>
    match stringCodePointAt text args with
    | .ok (some codePoint) => some (.ret (.num (Float.ofNat codePoint)))
    | .ok none => some (.ret .undef)
    | .error (.error kind message) => some (.error kind message)
    | .error (.resource bound) => some (.resource bound)
    | .error (.unknown why) => some (.unknown why)
  | IntrinsicName.stringPrototypeSubstring, .str text, args => some (stringResult (stringSubstring text args))
  | (.intrinsic ⟨"%String.prototype.trim%"⟩), .str text, [] =>
    -- All WhiteSpace and LineTerminator characters are BMP code points.
    -- Keep the remaining UTF-16 units intact, including lone surrogates.
    let space := fun u : UInt16 => Num.isSpace (Char.ofNat u.toNat)
    let units := ((text.units.dropWhile space).reverse.dropWhile space).reverse
    some (.ret (.str (JSString.ofUnits units)))
  | (.intrinsic ⟨"%String.prototype.slice%"⟩), .str text, args => some (stringResult (stringSlice text args))
  | _, _, _ =>
    ((numericCall fn args).orElse fun _ => stringSearch fn self args).orElse fun _ => asciiCase fn self args

end CoreJS.NativePrimitiveCalls

end
