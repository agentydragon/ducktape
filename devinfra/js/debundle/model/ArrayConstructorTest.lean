module

import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def ctor : Val := .host (.intrinsic ⟨"%Array%"⟩)

private def prototypeWorld (identity : HostIdentity) : World :=
  { World.probe with
    hostRef := fun
      | .binding "Array", state => some (.identity (.intrinsic ⟨"%Array%"⟩), state)
      | .property (.intrinsic ⟨"%Array%"⟩) "prototype", state => some (.identity identity, state)
      | .property (.intrinsic ⟨"%Array%"⟩) "isArray", state => some (.identity (.intrinsic ⟨"%Array.isArray%"⟩), state)
      | _, _ => none }

private def objectPrototypeWorld (identity : Option HostIdentity) : World :=
  { World.probe with
    hostRef := fun
      | .binding "window", state => some (.identity (.embedder "window"), state)
      | .binding "Object", state
      | .property (.embedder "window") "Object", state => some (.identity (.intrinsic ⟨"%Object%"⟩), state)
      | .property (.intrinsic ⟨"%Object%"⟩) "prototype", state => identity.map fun name => (.identity name, state)
      | _, _ => none }

private def proxyWorld : World :=
  let base := prototypeWorld Array.prototypeHandle
  { base with
    talk := fun
      | .host (.intrinsic ⟨"%Array.isArray%"⟩) (.host (.intrinsic ⟨"%Array%"⟩)) [.host (.embedder "array proxy")] false, state =>
        (.done (.prim (.bool true)), state)
      | .host (.intrinsic ⟨"%Array.isArray%"⟩) (.host (.intrinsic ⟨"%Array%"⟩)) [.host (.embedder "object proxy")] false, state =>
        (.done (.prim (.bool false)), state)
      | .host (.intrinsic ⟨"%Array.isArray%"⟩) (.host (.intrinsic ⟨"%Array%"⟩)) [.host (.embedder "revoked proxy")] false, state =>
        (.throw (.error .type "revoked proxy"), state)
      | told, state => base.talk told state }

private def arrayBrandCall (args : List Expr) : Expr :=
  .callMethod (.prim (.globalRef "Array") []) (.str "isArray") args

private def ownData (o : Obj) (key : String) (value : Val) : Bool :=
  match o.props.lookup (.str key) with
  | some (.data v true true true) => v == value
  | _ => false

private def lengthIs (o : Obj) (n : Nat) (writable : Bool := true) : Bool :=
  match o.props.lookup (.str "length") with
  | some (.data (.num value) w false false) => value.toBits == (Float.ofNat n).toBits && w == writable
  | _ => false

private def rangeError (m : M World.probe Val) : M World.probe Bool := do
  match ← attempt m with
  | .error (.error .range _) => pure true
  | _ => pure false

private def singleArgument (make : List Val → M World.probe Val) : M World.probe (List Bool) := do
  let array (arg : Val) : M World.probe Obj := do
    let .obj a ← make [arg] | throwErr .type "expected an array"
    getNonProxyObj a
  let zero ← array (.num (-0.0))
  let max ← array (.num 4294967295)
  let number ← array (.num 2)
  let text ← array (.str "2")
  pure [lengthIs zero 0, zero.props.length == 1,
    lengthIs max 4294967295, max.props.length == 1,
    lengthIs number 2, number.props.length == 1,
    lengthIs text 1, ownData text "0" (.str "2"),
    ← rangeError (make [.num (-1)]), ← rangeError (make [.num 2.5]),
    ← rangeError (make [.num 4294967296])]

private def scenario : M World.probe (List Bool) := do
  let .obj sparse ← Machine.construct 30 ctor ctor [.num 3] | throwErr .type "Array constructor failed"
  let first ← getNonProxyObj sparse
  setProp (Machine.call 30) (.obj sparse) (.str "1") .undef
  let filled ← getNonProxyObj sparse
  defineOwn sparse (.str "length") { kind := .data (.writable false) }
  setProp (Machine.call 30) (.obj sparse) (.str "2") (.str "last")
  let frozenLength ← getNonProxyObj sparse
  let .obj denseOne ← Machine.call 30 ctor .undef [.undef] | throwErr .type "Array call failed"
  let one ← getNonProxyObj denseOne
  let .obj denseTwo ← Machine.construct 30 ctor ctor [.num 1, .num 2] |
    throwErr .type "dense Array constructor failed"
  let two ← getNonProxyObj denseTwo
  let setter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "set") .method false ["v"] [.ret .undef])
        ⟨[], .undef, none⟩ []) }
  defineOwn arrayProto (.str "0")
    { kind := .accessor (.getter .undef (some (.obj setter))), configurable := some true }
  let .obj inherited ← Machine.construct 30 ctor ctor [.num 3] | throwErr .type "setter Array failed"
  setProp (Machine.call 30) (.obj inherited) (.str "0") (.num 7)
  let afterSetter ← getNonProxyObj inherited
  pure
    [lengthIs first 3, (first.props.lookup (.str "0")).isNone,
      (first.props.lookup (.str "1")).isNone, ownData filled "1" .undef,
      (filled.props.lookup (.str "0")).isNone, lengthIs filled 3,
      ownData frozenLength "2" (.str "last"), lengthIs frozenLength 3 false,
      ownData one "0" .undef, lengthIs one 1,
      ownData two "0" (.num 1), ownData two "1" (.num 2), lengthIs two 2,
      (afterSetter.props.lookup (.str "0")).isNone, lengthIs afterSetter 3]

private def observedPrototypeScenario : M (prototypeWorld Array.prototypeHandle) (List Bool) := do
  let call := Machine.call 30
  let eval := ModelTest.runValue 30 ⟨[], .undef, none⟩
  let prototype := Expr.get (.prim (.globalRef "Array") []) (.str "prototype")
  let proto ← eval prototype
  let .obj a := proto | throwErr .type "Array.prototype is not a modeled object"
  let xs ← eval (.arr [.num 5, .num 6])
  let actual ← prim call .getPrototypeOf [xs]
  let brand ← eval (arrayBrandCall [prototype])
  let method ← getProp call proto (.str "at")
  let inherited ← getProp call xs (.str "at")
  let replacement ← eval <|
    .func (.mk (.fixed "replacement") .normal false ["index"]
      [.ret (.binary .add (.get .this (.var "index")) (.num 100))])
  setProp call proto (.str "at") replacement
  let reread ← eval prototype
  let current ← getProp call reread (.str "at")
  let currentInherited ← getProp call xs (.str "at")
  let result ← call currentInherited xs [.num 0]
  let methodDescriptor := (← getNonProxyObj a).props.lookup (.str "at")
  setProp call proto (.str "4294967295") (.num 1)
  let named ← getProp call proto (.str "4294967295")
  let protoLength ← getProp call proto (.str "length")
  let xsLength ← getProp call xs (.str "length")
  discard (deleteProp proto (.str "at"))
  let deleted ← getProp call xs (.str "at")
  pure [proto == actual, brand == .bool true, method == .host (.intrinsic ⟨"%Array.prototype.at%"⟩) && method == inherited,
    current == replacement, currentInherited == replacement, result == .num 105,
    methodDescriptor matches some (.data _ true false true),
    named == .num 1, protoLength == .num 0, xsLength == .num 2, deleted == .undef]

/-- Inherited and saved constructor reads survive rebinding of the global. An own
property installed on the shared prototype is visible to existing arrays. -/
private def replacedArrayWorld : World :=
  { World.probe with hostRef := fun
      | .binding "Array", s => some (.number 0, s)
      | _, _ => none }

private def constructorScenario : M replacedArrayWorld (List Bool) := do
  let call := Machine.call 30
  let eval := ModelTest.runValue 30 ⟨[], .undef, none⟩
  let array ← eval (.arr [])
  let saved ← getProp call array (.str "constructor")
  let result ← eval (.callMethod (.arr []) (.str "constructor") [.num 2])
  let originalLength ← getProp call result (.str "length")
  let global ← eval (.prim (.globalRef "Array") [])
  setProp call (.obj arrayProto) (.str "constructor") (.num 7)
  let current ← getProp call array (.str "constructor")
  let savedResult ← call saved .undef [.num 3]
  return [saved == ctor, global == .num 0, originalLength == .num 2, current == .num 7,
    (← getProp call savedResult (.str "length")) == .num 3]

private def constructorSemanticsWorld : World :=
  { World.probe with
    hostObject := fun name =>
      if name == IntrinsicName.array then some { identity := name } else none }

private def opaqueCompletionWorld (completion : WVal) : World :=
  { constructorSemanticsWorld with
    talk := fun told state =>
      match told with
      | .run _ _ _ _ _ true => (.done completion, state)
      | _ => (.unknown "unexpected opaque constructor request", state) }

/-- Base constructors use the selected `prototype`, return explicit object
results, and fall back to their receiver for primitive results. `Array` is a
known host object here, so returning it must preserve that identity. -/
private def baseConstructorScenario : M constructorSemanticsWorld (List Bool) := do
  let env : Env := ⟨[], .undef, none⟩
  let call := Machine.call 30
  let primitiveCtor ← makeFunc env
    (.mk (.fixed "PrimitiveCtor") .normal false [] [.ret (.num 7)])
  let .obj primitiveProto ← getProp call primitiveCtor (.str "prototype") |
    throwErr .type "primitive constructor prototype was not an object"
  let .obj primitiveResult ← Machine.construct 30 primitiveCtor primitiveCtor [] |
    throwErr .type "primitive-returning constructor failed"
  let primitiveObject ← getNonProxyObj primitiveResult
  let replacement ← alloc { proto := some objectProto, props := [] }
  let objectCtor ← makeFunc env
    (.mk (.fixed "ObjectCtor") .normal false ["replacement"] [.ret (.var "replacement")])
  let objectResult ← Machine.construct 30 objectCtor objectCtor [.obj replacement]
  let hostCtor ← makeFunc env
    (.mk (.fixed "HostCtor") .normal false [] [.ret (.host IntrinsicName.array)])
  let hostResult ← Machine.construct 30 hostCtor hostCtor []
  pure
    [primitiveObject.proto == some primitiveProto, objectResult == .obj replacement,
      hostResult == .host IntrinsicName.array]

/-- The opaque body's completion passes through the same base-constructor
return rule as an ordinary closure. -/
private def opaqueBaseConstructorScenario (completion : WVal) :
    M (opaqueCompletionWorld completion) (List Bool) := do
  let ctor ← makeOpaque 71 0 [] (.fixed "OpaqueCtor") 0 true
  let .obj proto ← getProp (Machine.call 30) ctor (.str "prototype") |
    throwErr .type "opaque constructor prototype was not an object"
  let result ← Machine.construct 30 ctor ctor []
  let expected ←
    match completion with
    | .prim _ =>
      match result with
      | .obj receiver => pure ((← getNonProxyObj receiver).proto == some proto)
      | _ => pure false
    | .host name => pure (result == .host name)
    | .error kind message => pure (result == .error kind message)
    | _ => pure false
  pure [expected]

private def withOpaqueArrayPrototype (isOpaque : Bool) : M World.probe Val := do
  let env : Env := ⟨[], .undef, none⟩
  let ctor ←
    if isOpaque then makeOpaque 72 0 [] (.fixed "OpaqueProto") 0 true
    else makeFunc env (.mk (.fixed "ClosureProto") .normal false [] [])
  setProp (Machine.call 30) ctor (.str "prototype") (.host IntrinsicName.array)
  Machine.construct 30 ctor ctor []

private def checkOpaqueArrayPrototypes : IO Unit := do
  for isOpaque in [false, true] do
    match withOpaqueArrayPrototype isOpaque (initialState World.probe 1 []) with
    | .unknown (.model message) _ =>
      unless message == s!"opaque constructor prototype {IntrinsicName.array} is inspected" do
        throw (IO.userError s!"unexpected constructor prototype refusal: {message}")
      IO.println "true"
    | _ => throw (IO.userError "an opaque object constructor prototype was replaced by Object.prototype")

private def checkUnclassifiedOpaqueReturn : IO Unit := do
  let completion := WVal.host (.embedder "unclassified return")
  let world := opaqueCompletionWorld completion
  match opaqueBaseConstructorScenario completion (initialState world 1 []) with
  | .unknown (.model message) _ =>
    unless message == "host value unclassified return is inspected" do
      throw (IO.userError s!"unexpected opaque return refusal: {message}")
  | _ => throw (IO.userError "an unclassified host return was treated as a primitive")

private def checkPrototypeRefusals : IO Unit := do
  let ref := HostRef.property (.intrinsic ⟨"%Array%"⟩) "prototype"
  let wrongWorld := prototypeWorld (.embedder "another.prototype")
  match getProp (Machine.call 30) ctor (.str "prototype") (initialState World.probe 1 []) with
  | .unknown (.unansweredHostRef actual) _ =>
    unless actual = ref do throw (IO.userError s!"unexpected missing host reference {repr actual}")
  | _ => throw (IO.userError "a missing Array.prototype observation was accepted")
  match getProp (Machine.call 30) ctor (.str "prototype") (initialState wrongWorld 1 []) with
  | .unknown (.model "ambient Array.prototype has an unsupported identity") _ => pure ()
  | _ => throw (IO.userError "a different Array.prototype identity was accepted")

private def objectPrototypeExpr : Expr := .get (.prim (.globalRef "Object") []) (.str "prototype")

private def observedObjectPrototypeScenario : M (objectPrototypeWorld (some Object.prototypeHandle)) (List Bool) := do
  let eval := ModelTest.runValue 30 ⟨[], .undef, none⟩
  let call := Machine.call 30
  let direct ← eval objectPrototypeExpr
  let windowObject := Expr.get (.prim (.globalRef "window") []) (.str "Object")
  let observedAlias ← eval (.get windowObject (.str "prototype"))
  let ordinary ← eval (.obj [])
  let actual ← prim call .getPrototypeOf [ordinary]
  setProp call observedAlias (.str "extraProperty") (.num 42)
  let ownValue ← getProp call direct (.str "extraProperty")
  let inheritedValue ← getProp call ordinary (.str "extraProperty")
  pure [direct == actual, observedAlias == direct, ownValue == .num 42, inheritedValue == .num 42]

private def checkObjectPrototypeRefusals : IO Unit := do
  let missing := UnknownReason.unansweredHostRef (.property (.intrinsic ⟨"%Object%"⟩) "prototype")
  let wrong := UnknownReason.model "ambient Object.prototype has an unsupported identity"
  for (identity, expected) in [(none, missing), (some (.embedder "another.prototype"), wrong)] do
    let w := objectPrototypeWorld identity
    match ModelTest.runValue 30 ⟨[], .undef, none⟩ objectPrototypeExpr (initialState w 1 []) with
    | .unknown actual _ =>
      unless actual == expected do throw (IO.userError s!"wrong Object.prototype refusal: {actual.message}")
    | _ => throw (IO.userError "an unverified Object.prototype observation was accepted")

private def arrayBrandScenario : M proxyWorld (List Bool) := do
  let brand := fun args => ModelTest.runValue 30 ⟨[], .undef, none⟩ (arrayBrandCall args)
  let array := Expr.arr [.num 1]
  let arrayLike := Expr.obj [.init (.str "length") (.num 1)]
  let inheritsArray := Expr.prim .create [array]
  let cases : List (List Expr × Bool) := [([array], true), ([array, .host (.embedder "unused")], true),
    ([arrayLike], false), ([inheritsArray], false), ([.null], false), ([], false),
    ([.host (.embedder "array proxy")], true), ([.host (.embedder "object proxy")], false)]
  let booleans ← cases.mapM fun (args, expected) => do
    return (← brand args) == .bool expected
  let revoked ← attempt (brand [.host (.embedder "revoked proxy")])
  return booleans ++ [revoked matches .error (.error .type _)]

private def checkUnresolvedArrayBrand : IO Unit := do
  let world := prototypeWorld Array.prototypeHandle
  let call := arrayBrandCall [.host (.embedder "unclassified proxy")]
  match ModelTest.runValue 30 ⟨[], .undef, none⟩ call (initialState world 1 []) with
  | .unknown (.world "host function %Array.isArray% is called") _ => pure ()
  | _ => throw (IO.userError "an opaque Array.isArray argument must be answered by its world")

private def printScenario {w : World} (run : M w (List Bool)) : IO Unit := do
  let s := { initialState w 1 [] with region := 1 }
  match run s with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .throw _ _ => throw (IO.userError "scenario unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "scenario exhausted fuel")
  | .violated promise => throw (IO.userError s!"scenario violated {promise}")


def main : IO Unit := do
  checkPrototypeRefusals
  checkObjectPrototypeRefusals
  checkUnresolvedArrayBrand
  let world := prototypeWorld Array.prototypeHandle
  let same := Expr.binary .strictEq (.get (.arr []) (.str "constructor")) (.prim (.globalRef "Array") [])
  match ModelTest.runValue 30 ⟨[], .undef, none⟩ same (initialState world 1 []) with
  | .ok (.bool true) _ => pure ()
  | _ => throw (IO.userError "the global and inherited Array did not compare as the same constructor")
  printScenario (singleArgument (Machine.call 30 ctor .undef))
  printScenario (singleArgument (Machine.construct 30 ctor ctor))
  printScenario scenario
  printScenario observedPrototypeScenario
  printScenario arrayBrandScenario
  printScenario observedObjectPrototypeScenario
  printScenario constructorScenario
  printScenario baseConstructorScenario
  printScenario (opaqueBaseConstructorScenario (.prim (.num 7)))
  printScenario (opaqueBaseConstructorScenario (.host IntrinsicName.array))
  printScenario (opaqueBaseConstructorScenario (.error .type "returned error"))
  checkUnclassifiedOpaqueReturn
  checkOpaqueArrayPrototypes

end
