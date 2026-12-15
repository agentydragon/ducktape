module

public import EditorInit.Page

/-! A diagnostic embedding for one physical, anonymous Error capture. The
constructor is dispatched by the evaluator. The window slot starts absent;
only the program can install its value or write the registry object. -/
open CoreJS

namespace EditorInit.Registration

public inductive Pending where
  | limitDescriptor | limitValue | allocated | defined (receiver : WVal)
  | formatter | name | message (name : JSString)

public structure ProbeState where
  pageState : PageState := (basePage {}).init
  ctor : WVal := .prim .undef
  proto : WVal := .prim .undef
  descriptor : WVal := .prim .undef
  receiver : Option WVal := none
  captured : Option String := none
  cache : Option WVal := none
  formatted : Bool := false
  slot : WVal := .prim .undef
  pending : Option Pending := none

/-- Wrap the existing page. Only the named window expando and the bounded
intrinsic construction/stack access have new behavior. -/
@[expose] public def world (origin slot location : String) : World :=
  let getStack := "get Error instance.stack"
  let setStack := "set Error instance.stack"
  let handle? : WVal → Option Nat
    | .handle n => some n
    | _ => none
  let key (name : String) : WVal := .prim (.str name)
  let ask (r : Request) (p : Pending) (s : ProbeState) : Request × ProbeState :=
    (r, { s with pending := some p })
  let answer (r : Request) (s : ProbeState) : Request × ProbeState :=
    (r, { s with pending := none })
  let resume (s : ProbeState) (p : Pending) (v : WVal) : Request × ProbeState :=
    match p, v with
    | .limitDescriptor, d@(.handle _) => ask (.get d (key "value")) .limitValue s
    | .limitValue, .prim (.num limit) =>
      if limit == 1 then ask (.newObject (some s.proto)) .allocated s
      else answer (.unknown "capture requires Error.stackTraceLimit = 1") s
    | .allocated, r@(.handle _) =>
      ask (.prim .defineProperty [r, key "stack", s.descriptor]) (.defined r) s
    | .defined r, _ => answer (.done r) {s with receiver := some r, captured := some location}
    | .formatter, .prim (.bool false) =>
      ask (.get (s.receiver.getD (.prim .undef)) (key "name")) .name s
    | .name, .prim (.str n) => ask (.get (s.receiver.getD (.prim .undef)) (key "message")) (.message n) s
    | .message n, .prim (.str m) => Id.run do
      let header := if n.isEmpty then m else if m.isEmpty then n else n ++ ": " ++ m
      let some suffix := s.captured | return answer (.unknown "no captured frame") s
      let text : WVal := .prim (.str (header ++ JSString.text ("\n    at " ++ suffix)))
      return answer (.done text) {s with cache := some text, formatted := true}
    | _, _ => answer (.unknown "unsupported Error stack descriptor or formatter") s
  let talk (msg : Told) (s : ProbeState) (fallback : Unit → Request × ProbeState) : Request × ProbeState := Id.run do
    if let some p := s.pending then
      return match msg with
        | .value v => resume s p v
        | .threw v => answer (.throw v) s
        | _ => answer (.unknown "reentrant stack operation") s
    match msg with
    | .host Error.identity target [] true =>
      -- hostNew sends the intrinsic identity for the realm's Error. Read
      -- the live descriptor through the heap handle saved by prepare.
      let .host Error.identity := target |
        return (.unknown "unsupported Error new target or second capture", s)
      if (handle? s.ctor).isNone || s.captured.isSome then
        return (.unknown "unsupported Error new target or second capture", s)
      return ask (.prim .getOwnPropertyDescriptor [s.ctor, key "stackTraceLimit"]) .limitDescriptor s
    | .host fn this [] false =>
      if fn == getStack then
        if (handle? this).isNone || (s.receiver.bind handle?) != handle? this then return (.unknown "borrowed stack getter", s)
        if let some cached := s.cache then return (.done cached, s)
        return ask (.has (key "prepareStackTrace") s.ctor) .formatter s
    | .host fn this [v] false =>
      if fn == setStack && (handle? this).isSome && (s.receiver.bind handle?) == handle? this then return (.done (.prim .undef), {s with cache := some v})
    | _ => pure ()
    return fallback ()
  let base := page origin {}
  let liftPage {α : Type} (f : PageState → α × PageState) (s : ProbeState) : α × ProbeState :=
    let (v, t) := f s.pageState
    (v, {s with pageState := t})
  let liftOpt {α : Type} (f : PageState → Option (α × PageState)) (s : ProbeState) : Option (α × ProbeState) :=
    (f s.pageState).map fun (v, t) => (v, {s with pageState := t})
  { σ := ProbeState, init := {}, errorRealm := base.errorRealm
    sealed := base.sealed, absentRootKeys := base.absentRootKeys
    hostObject := base.hostObject, hostTypeof := base.hostTypeof, hostInObject := base.hostInObject
    step := fun n t a => liftPage (base.step n t a)
    errorInstance := fun owner s => base.errorInstance owner s.pageState
    integerElement := fun backing index s => base.integerElement backing index s.pageState
    hostRef := fun r => liftOpt (base.hostRef r)
    globalTypeof := fun n => liftOpt (base.globalTypeof n)
    hostIn := fun o k => liftOpt (base.hostIn o k)
    hostGetValue := fun o k s =>
      if o == "window" && k == slot then some (s.slot, s) else liftOpt (base.hostGetValue o k) s
    hostSetHandle := fun o k h fn s =>
      if o == "window" && k == slot then some (.ret .undef, {s with slot := .handle h})
      else liftOpt (base.hostSetHandle o k h fn) s
    hostSet := fun o k v s =>
      if o == "window" && k == slot then some (.ret .undef, {s with slot := .prim v})
      else liftOpt (base.hostSet o k v) s
    talk := fun msg s => talk msg s fun _ => liftPage (base.talk msg) s }

/-- Prepare private handles to the realm objects and stack accessors. The
receiver itself is allocated by the evaluator's newObject request at capture. -/
public def prepare {origin slot location} : M (world origin slot location) Unit := do
  let ctor ← toW (.obj chromiumErrorConstructor)
  let proto ← toW (.obj chromiumErrorProto)
  let accessor (identity : String) (arity : Float) : Obj :=
    { proto := some functionProto, code := some (.host identity), props := [
      ("length", .data (.num arity) false false true), ("name", .data (.str "") false false true)] }
  let getter ← alloc (accessor "get Error instance.stack" 0)
  let setter ← alloc (accessor "set Error instance.stack" 1)
  let desc ← alloc { proto := none, props := [("configurable", .data (.bool true) true true true),
    ("get", .data (.obj getter) true true true), ("set", .data (.obj setter) true true true)] }
  let descriptor ← toW (.obj desc)
  defineOwn chromiumErrorConstructor "stackTraceLimit" { value := some (.num 1) }
  modifyState fun s => {s with world := {s.world with state := {s.world.state with ctor, proto, descriptor}}}

end EditorInit.Registration
