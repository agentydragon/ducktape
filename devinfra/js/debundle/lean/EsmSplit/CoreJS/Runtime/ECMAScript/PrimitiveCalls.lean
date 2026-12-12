module

public import EsmSplit.CoreJS.Runtime.ECMAScript.String.CodeUnits

public section

/-! Standard calls on primitive inputs used during startup. Calls requiring
object coercion or deployment input stay in the embedding. -/

namespace CoreJS.NativePrimitiveCalls

/-- Min/max over numeric arguments. ECMAScript breaks ties at zero by sign.
A NaN result or a coercion requires behavior beyond the pinned numeric calls. -/
private def mathExtremum (maximum : Bool) (args : List Primitive) : HostResult :=
  let bound := Float.ofBits (if maximum then 0xfff0000000000000 else 0x7ff0000000000000)
  let result := args.foldlM (m := Option) (fun current arg => do
    let .num x := arg | none
    guard (!x.isNaN)
    let preferZero := x == 0 && current == 0 && ((x.toBits == 0) == maximum)
    return if preferZero || (if maximum then current < x else x < current) then x else current) bound
  match result with
  | some n => .ret (.num n)
  | none => .unknown "Math.min/max requires numeric arguments without NaN"

inductive NumericOperation where
  | max | min | parseFloat | abs | floor | number | clz32
  deriving BEq

def numericOperation? : String → Option NumericOperation
  | "%Math.max%" => some .max
  | "%Math.min%" => some .min
  | "parseFloat" => some .parseFloat
  | "%Math.abs%" => some .abs
  | "%Math.floor%" => some .floor
  | "Number" => some .number
  | "%Math.clz32%" => some .clz32
  | _ => none

/-- Supported native numeric calls on primitive inputs. -/
def numericCall (fn : String) (args : List Primitive) : Option HostResult := do
  let op ← numericOperation? fn
  match op with
  | .max => return mathExtremum true args
  | .min => return mathExtremum false args
  | .parseFloat =>
    match toStr (args.headD .undef).val with
    | .ok text => return .ret (.num (Num.parseFloat (text.units.map (Char.ofNat ∘ UInt16.toNat))))
    | .error (.error kind message) => return .error kind message
    | .error (.unknown reason) | .error (.declined reason) => return .unknown reason
  | .abs | .floor =>
    match toNumber (args.headD .undef).val with
    | .ok n => return .ret (.num (if op == .abs then n.abs else n.floor))
    | .error (.error kind message) => return .error kind message
    | .error (.unknown reason) | .error (.declined reason) => return .unknown reason
  | .number | .clz32 =>
    let first := args.headD (.num 0)
    match toNumber first.val with
    | .ok n =>
      if op == .number then return .ret (.num n)
      let word := Num.toUint32 n
      return .ret (.num (Float.ofNat (if word == 0 then 32 else 31 - word.log2)))
    | .error (.error kind message) => return .error kind message
    | .error (.unknown reason) | .error (.declined reason) => return .unknown reason

/-- The one-string-argument forms used in browser feature detection. String
indices are UTF-16 code unit indices, including for isolated surrogates. -/
def stringSearch (fn : String) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  let .str input := receiver | none
  let [.str query] := args | none
  let source := input.units
  let needle := query.units
  let atIndex := fun (i : Nat) => needle.isPrefixOf (source.drop i)
  match fn with
  | "String.prototype.startsWith" => return .ret (.bool (atIndex 0))
  | "String.prototype.includes" => return .ret (.bool ((List.range (source.length + 1)).any atIndex))
  | "String.prototype.indexOf" =>
    match (List.range (source.length + 1)).find? atIndex with
    | some i => return .ret (.num (Float.ofNat i))
    | none => return .ret (.num (-1))
  | _ => none

/-- ASCII case conversion needs only simple one-to-one mappings. -/
def asciiCase (fn : String) (receiver : Primitive) (args : List Primitive) : Option HostResult := do
  guard (args.isEmpty && (fn == "String.prototype.toLowerCase" || fn == "String.prototype.toUpperCase"))
  let .str input := receiver | none
  guard (input.units.all (fun unit => unit.toNat < 128))
  let text ← input.toString?
  let converted := if fn == "String.prototype.toUpperCase" then text.toUpper else text.toLower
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

def primitiveCall (fn : String) (self : Primitive) (args : List Primitive) : Option HostResult :=
  let stringResult (result : Except Abort JSString) : HostResult := match result with
    | .ok value => .ret (.str value)
    | .error (.error kind msg) => .error kind msg
    | .error (.unknown why) | .error (.declined why) => .unknown why
  match fn, self, args with
  | IntrinsicName.stringFromCharCode, _, args => some (stringResult (stringFromCharCode args))
  | "String.prototype.charCodeAt", .str text, args =>
    match toNumber (args.headD .undef).val with
    | .ok n =>
      let i := Num.truncInt n
      let unit := if n.isInf || i < 0 then none else text.units[i.toNat]?
      some (.ret (.num (unit.map (fun c => Float.ofNat c.toNat) |>.getD Num.nan)))
    | .error (.error k msg) => some (.error k msg)
    | .error (.unknown why) | .error (.declined why) => some (.unknown why)
  | IntrinsicName.stringPrototypeSubstring, .str text, args => some (stringResult (stringSubstring text args))
  | "String.prototype.slice", .str text, args => some (stringResult (stringSlice text args))
  | _, _, _ =>
    ((numericCall fn args).orElse fun _ => stringSearch fn self args).orElse fun _ => asciiCase fn self args

end CoreJS.NativePrimitiveCalls

end
