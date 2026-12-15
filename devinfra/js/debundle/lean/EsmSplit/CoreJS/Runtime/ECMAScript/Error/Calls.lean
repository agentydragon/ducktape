module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS.Error

/-- [Error](https://tc39.es/ecma262/#sec-error-message) and
[NativeError](https://tc39.es/ecma262/#sec-nativeerror) use their own
fixed prototype on plain calls and direct construction. An alternate
newTarget may run a getter. Options and message coercion can also reenter. -/
def start (kind : Option NativeErrorKind) (receiver : WVal) (args : List WVal)
    (construct : Bool) : Request :=
  let name := (kind.map NativeErrorKind.name).getD "Error"
  let ctor := (kind.map NativeErrorKind.identity).getD Error.identity
  let direct := match receiver with
    | .host target => target == ctor
    | _ => false
  if construct && !direct then
    .unknown s!"{name} construction requires the intrinsic {name} new target"
  else match args with
    | [] | [.prim .undef] => .newError kind none
    | [.prim (.str text)] => .newError kind (some text)
    | _ => .unknown s!"unsupported {name} message coercion or options"

/-- Resolve the same live prototype that the selected constructor exposes.
Without a snapshot only the default Error prototype is available. -/
def prototype? : Option ErrorRealmSnapshot → Option NativeErrorKind → Option Addr
  | none, none => some errorProto
  | none, some _ => none
  | some .chromium, none => some chromiumErrorProto
  | some .chromium, some k => some (nativeErrorProto k)
  | some .node, kind => some (errorFamilyProto true kind)
  | some .standard, kind => some (errorFamilyProto false kind)

/-- CreateNonEnumerableDataPropertyOrThrow on a fresh object cannot call
user code. Keep the original UTF-16 units. An omitted message is inherited.
A stack observation requires host evidence even for an empty Error. -/
def object (proto : Addr) (message : Option JSString) : Obj :=
  { proto := some proto, props := ("stack", .unobserved) ::
      message.toList.map fun text => ("message", .data (.str text) true false true) }

def allocate (kind : Option NativeErrorKind) (message : Option JSString) : M W Addr :=
  match prototype? W.errorRealm kind with
  | none => unknown "native Error allocation requires an Error realm"
  | some proto => alloc (object proto message)

/-- Built-in TypeErrors use the active realm's intrinsic prototype, never a
mutable global binding. Worlds without native prototypes retain their opaque
engine errors. In a selected realm allocation failure propagates as a stop. -/
def raiseType {α : Type} (message : String) : M W α :=
  match prototype? W.errorRealm (some .type) with
  | none => throwErr .type message
  | some proto => do
    let address ← alloc (object proto (some (.text message)))
    throwVal (.obj address)

theorem prototype_region {snapshot kind proto} (found : prototype? snapshot kind = some proto) :
    proto.region = 0 := by
  cases snapshot with
  | none => cases kind <;> cases found <;> rfl
  | some realm => cases realm <;> cases kind <;> cases found <;> rfl

end CoreJS.Error

end
