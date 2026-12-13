module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.Object.Access
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Prototype

@[expose] public section

/-! String operations that may read a property or call JavaScript. -/

namespace CoreJS

variable {W : World}

def stringSplitLimit : Val → M W Nat
  | .undef => pure (2 ^ 32 - 1)
  | .num value => pure (Num.toUint32 value)
  | _ => unknown "String.prototype.split limit requires a Number or undefined"

/-- Split on nonempty runs of ECMAScript whitespace. Edge runs produce
empty fields, and an empty string has one field. -/
def splitSpaceRuns (text : JSString) : List JSString := Id.run do
  let mut fields := []
  let mut field := []
  let mut inSpace := false
  for u in text.units do
    if Num.isSpace (Char.ofNat u.toNat) then
      unless inSpace do
        fields := JSString.ofUnits field.reverse :: fields
        field := []
      inSpace := true
    else
      field := u :: field
      inSpace := false
  return (JSString.ofUnits field.reverse :: fields).reverse

def splitFields (fields : List JSString) (limit : Val) : M W Val := do
  let max ← stringSplitLimit limit
  .obj <$> alloc (sparseArrayObject [] ((fields.take max).map Val.str))

/-- With only lastIndex on the instance, lookup reaches the prototype's
own @@split data property. Comparing the entire descriptor list also rejects
deletion, which could expose an inherited hook or string fallback. -/
def spaceSeparator (obj proto : Obj) : Bool := Id.run do
  let some rx := obj.regexp | return false
  let [(PropertyKey.str "lastIndex", Property.data (.num index) true false false)] := obj.props
    | return false
  return index.toBits == 0 && obj.proto == some regexpProto && proto.proto == some objectProto &&
    proto.props == regexpPrototype.props && rx.pattern == "\\s+" && rx.flags.isEmpty

/-- Only the intrinsic, flagless whitespace separator. Reject own overrides
(including @@split and constructor), altered prototypes and nonnumeric limits.
The intrinsic splitter uses a fresh matcher, leaving lastIndex untouched. -/
def splitRegExp (text : JSString) (a : Addr) (limit : Val) : M W Val := do
  let obj ← getNonProxyObj a
  let proto ← getNonProxyObj regexpProto
  if spaceSeparator obj proto then splitFields (splitSpaceRuns text) limit
  else unknown "unsupported RegExp separator or prototype"

/-- The host selects this primitive for the intrinsic method, with no own
String.prototype[Symbol.split]. The inherited lookup can still reach a getter
or a hook installed on the modeled Object.prototype. Read and call the hook
before inspecting the limit; the hook receives its original value. -/
def stringSplit (call : Call W) (receiver separator limit : Val) : M W Val := do
  match receiver, separator with
  | .str text, .str delim =>
    let method ← getProp call separator (.symbol (.wellKnown .split))
    if method = .undef ∨ method = .null then
      splitFields (text.split delim) limit
    else
      call method separator [receiver, limit]
  | .str text, .obj a => splitRegExp text a limit
  | _, _ => unknown "String.prototype.split requires a primitive string and supported separator"

end CoreJS

end
