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

def allocate (kind : Option NativeErrorKind) (message : Option JSString) : M W Addr :=
  match prototype? W.errorRealm kind with
  | none => unknown "native Error allocation requires an Error realm"
  | some proto => alloc (object proto message)

end CoreJS.Error

end
