module

import CoreJS.Runtime.ECMAScript.Premises
import CoreJS.Runtime.ECMAScript.Startup.Basic
import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def dataIs (obj : Option Obj) (key : String) (value : Val) (w e c : Bool) : Bool :=
  match obj.bind (fun o => o.props.lookup (.str key)) with
  | some (.data v writable enumerable configurable) =>
    decide (v = value) && writable == w && enumerable == e && configurable == c
  | _ => false

private def methodAttributes (obj : Option Obj) (key : String) : Bool :=
  match obj.bind (fun o => o.props.lookup (.str key)) with
  | some (.data (.host _) true false true) => true
  | _ => false

private def isUnknown {α : Type} : Res World.probe α → Bool
  | .unknown .. => true
  | _ => false

private def errorWorld (snapshot : Option ErrorRealmSnapshot) (error domException : HostValue) : World :=
  { World.probe with
    errorRealm := snapshot
    hostRef := fun
      | .binding "Error", state => some (error, state)
      | .binding "DOMException", state => some (domException, state)
      | .binding "window", state => some (.identity (.embedder "window"), state)
      | .property (.embedder "window") "Error", state => some (error, state)
      | .property (.intrinsic ⟨"%Error%"⟩) "stackTraceLimit", state => some (.number 0x4031000000000000, state)
      | .property (.intrinsic ⟨"%Error%"⟩) "captureStackTrace", state => some (.identity (.embedder "HostStackCapture"), state)
      | .property (.intrinsic ⟨"%Error%"⟩) "isError", state => some (.identity (.embedder "HostErrorCheck"), state)
      | _, _ => none
    hostGetValue := fun
      | .embedder "window", "DOMException", state =>
        match domException with
        | .identity name => some (.host name, state)
        | .number bits => some (.prim (.num (Float.ofBits bits)), state)
        | .undef => some (.prim .undef, state)
      | _, _, _ => none }

private def realm : World := errorWorld (.some .chromium) (.identity (.intrinsic ⟨"%Error%"⟩)) (.identity (.embedder "DOMException"))

private abbrev errorInstanceWorld : World :=
  HostPremises.ecmascript.specialize (ECMAScriptStartup.world {errorRealm := some .chromium})

private def binding (name : String) : Expr := .prim (.globalRef name) []

private def windowMember (name : String) : Expr := .get (binding "window") (.str name)

private def derived (base : Expr) : Expr := .derived (.fixed "Derived") false base [] none

private def runExpr (world : World) (expr : Expr) : Res world Val :=
  CoreJS.ModelTest.runValue 50 ⟨[], .undef, none⟩ expr
    { initialState world 1 [] with region := 1 }

private def heritage (expr : Expr) : M realm Bool := do
  let eval := CoreJS.ModelTest.runValue 50 ⟨[], .undef, none⟩
  let call := Machine.call 50
  let base ← eval expr
  let subclass ← eval (derived expr)
  let baseProto ← getProp call base (.str "prototype")
  let subclassProto ← getProp call subclass (.str "prototype")
  let parent ← prim call .getPrototypeOf [subclass]
  let parentProto ← prim call .getPrototypeOf [subclassProto]
  let constructor ← getProp call baseProto (.str "constructor")
  pure (parent == base && parentProto == baseProto && constructor == base)

private def checkDescriptors (call : Call realm) (error dom domPrototype : Val) : M realm Unit := do
  let errorKeys ← ownKeys error
  unless errorKeys == ["length", "name", "prototype", "captureStackTrace", "isError", "stackTraceLimit"].map .str do
    unknown "pinned Error own keys changed"
  let isError ← getOwnPropertyDescriptor error (.str "isError")
  unless (← getProp call isError (.str "value")) == .host (.embedder "Error.isError") &&
      (← getProp call isError (.str "writable")) == .bool true &&
      (← getProp call isError (.str "enumerable")) == .bool false &&
      (← getProp call isError (.str "configurable")) == .bool true do
    unknown "pinned Error.isError descriptor changed"
  let codes := domExceptionConstants.map Prod.fst
  unless (← ownKeys dom) == ["length", "name", "prototype"].map .str ++ codes &&
      (← ownKeys domPrototype) == ["code", "name", "message"].map .str ++ codes ++
        [.str "constructor", .symbol (.wellKnown .toStringTag)] do
    unknown "pinned DOMException own keys changed"
  let name ← getOwnPropertyDescriptor domPrototype (.str "name")
  unless (← getProp call name (.str "get")) == .host (.embedder "get DOMException.prototype.name") &&
      (← getProp call name (.str "set")) == .undef &&
      (← getProp call name (.str "enumerable")) == .bool true &&
      (← getProp call name (.str "configurable")) == .bool true do
    unknown "pinned DOMException.prototype.name descriptor changed"

private def modeledHeritage : M realm (List Bool) := do
  let eval := CoreJS.ModelTest.runValue 50 ⟨[], .undef, none⟩
  let call := Machine.call 50
  let error ← eval (binding "Error")
  let domException ← eval (binding "DOMException")
  let errorPrototype ← getProp call error (.str "prototype")
  let domPrototype ← getProp call domException (.str "prototype")
  let errorParent ← prim call .getPrototypeOf [error]
  let domParent ← prim call .getPrototypeOf [domException]
  let domProtoParent ← prim call .getPrototypeOf [domPrototype]
  let abortCode ← getProp call domException (.str "ABORT_ERR")
  let protoCode ← getProp call domPrototype (.str "ABORT_ERR")
  let tag ← getProp call domPrototype (.symbol (.wellKnown .toStringTag))
  let stackTraceLimit ← getProp call error (.str "stackTraceLimit")
  let captureStackTrace ← getProp call error (.str "captureStackTrace")
  checkDescriptors call error domException domPrototype
  let aliasError ← eval (windowMember "Error")
  setProp call aliasError (.str "stackTraceLimit") (.num 17)
  let aliasWrite ← getProp call error (.str "stackTraceLimit")
  pure [← heritage (binding "Error"), ← heritage (binding "DOMException"), domParent == errorParent,
    domProtoParent == errorPrototype, abortCode == .num 20, protoCode == .num 20, tag == .str "DOMException",
    aliasError == error, (← eval (windowMember "DOMException")) == domException,
    ← heritage (windowMember "Error"), ← heritage (windowMember "DOMException"),
    stackTraceLimit == .num 10, captureStackTrace == .host (.embedder "Error.captureStackTrace"), aliasWrite == .num 17]

private def checkBoundaries : IO Unit := do
  for (name, identity) in [("Error", "%Error%"), ("DOMException", "DOMException")] do
    match runExpr realm (.call (binding name) []), runExpr realm (.new (derived (binding name)) []) with
    | .unknown (.world called) _, .unknown (.world constructed) _ =>
      unless called == s!"host function {identity} is called" && constructed == s!"host value {identity} is constructed" do
        throw (IO.userError "error call or construction reached the wrong host identity")
    | _, _ => throw (IO.userError "error call and construction must remain host operations")
  let optedOut := errorWorld none (.identity (.intrinsic ⟨"%Error%"⟩)) (.identity (.embedder "DOMException"))
  for (expr, expected) in [(binding "Error", .host (.intrinsic ⟨"%Error%"⟩)), (windowMember "Error", .host (.intrinsic ⟨"%Error%"⟩)),
      (binding "DOMException", .host (.embedder "DOMException")), (windowMember "DOMException", .host (.embedder "DOMException")),
      (.get (binding "Error") (.str "stackTraceLimit"), .num 17),
      (.get (windowMember "Error") (.str "captureStackTrace"), .host (.embedder "HostStackCapture")),
      (.get (binding "Error") (.str "isError"), .host (.embedder "HostErrorCheck"))] do
    match runExpr optedOut expr with
    | .ok seen _ => unless seen == expected do throw (IO.userError "opted-out realm value changed")
    | _ => throw (IO.userError "opted-out realm value did not reach the host")
  let replaced := errorWorld (.some .chromium) (.identity (.embedder "CustomError")) (.identity (.embedder "CustomDOMException"))
  for (name, identity) in [("Error", "CustomError"), ("DOMException", "CustomDOMException")] do
    match runExpr replaced (binding name), runExpr replaced (.new (binding name) []) with
    | .ok (.host seen) _, .unknown (.world reason) _ =>
      unless seen == .embedder identity && reason == s!"host value {identity} is constructed" do
        throw (IO.userError "a replaced global lost its host identity")
    | _, _ => throw (IO.userError "a replaced error global was treated as intrinsic")
  match runExpr replaced (windowMember "Error"), runExpr replaced (windowMember "DOMException") with
  | .ok (.host (.embedder "CustomError")) _, .ok (.host (.embedder "CustomDOMException")) _ => pure ()
  | _, _ => throw (IO.userError "realm conversion used the member name to replace a host value")
  let replaced := errorWorld (.some .chromium) .undef .undef
  for name in ["Error", "DOMException"] do
    match runExpr replaced (derived (binding name)) with
    | .throw (.error .type _) _ => IO.println "TypeError"
    | _ => throw (IO.userError "a non-constructor error global became a superclass")
  match runExpr World.probe (binding "Error") with
  | .unknown (.unansweredHostRef (.binding "Error")) _ => pure ()
  | _ => throw (IO.userError "an unobserved Error binding became an intrinsic")

private def checkECMAScriptPrototype : IO Unit := do
  let world := HostPremises.ecmascript.specialize World.probe
  let error := binding "Error"
  let proto := Expr.get error (.str "prototype")
  let create := Expr.get (binding "Object") (.str "create")
  let program : M world Bool := do
    let eval := CoreJS.ModelTest.runValue 50 ⟨[], .undef, none⟩
    let call := Machine.call 50
    let p ← eval proto
    let parent ← prim call .getPrototypeOf [p]
    let child ← eval (.callMethod (binding "Object") (.str "create") [proto])
    let alias ← eval create
    let empty ← call alias .undef [.null, .undef]
    let childParent ← prim call .getPrototypeOf [child]
    let emptyParent ← prim call .getPrototypeOf [empty]
    let constructor ← getProp call p (.str "constructor")
    let original ← eval error
    let subclass ← eval (derived error)
    let subclassProto ← getProp call subclass (.str "prototype")
    let subclassParent ← prim call .getPrototypeOf [subclass]
    let subclassProtoParent ← prim call .getPrototypeOf [subclassProto]
    pure (p == .obj errorProto && parent == .obj objectProto && childParent == p &&
      child != p && emptyParent == .null && constructor == original &&
      subclassParent == original && subclassProtoParent == p)
  match program { initialState world 1 [] with region := 1 } with
  | .ok true _ => pure ()
  | _ => throw (IO.userError "the observed Error prototype did not preserve identity or inheritance")
  let inheritedStatic := Expr.get (derived error) (.str "captureStackTrace")
  match runExpr world inheritedStatic with
  | .unknown (.model "property lookup reaches a host constructor") _ => pure ()
  | _ => throw (IO.userError "the model decided an unobserved static Error property")
  match runExpr world (.call create [.num 0]) with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "Object.create accepted a non-object prototype")
  match runExpr world (.call create [.null, .obj []]) with
  | .unknown (.model "Object.create with properties") _ => pure ()
  | _ => throw (IO.userError "Object.create did not stop at the descriptor overload")
  let unobserved := errorWorld none (.identity (.intrinsic ⟨"%Error%"⟩)) .undef
  match runExpr unobserved proto with
  | .unknown (.unansweredHostRef (.property (.intrinsic ⟨"%Error%"⟩) "prototype")) _ => pure ()
  | _ => throw (IO.userError "an unobserved Error prototype became an intrinsic")

private def checkMessage (error : Val) (expected : Option JSString) : M errorInstanceWorld Bool := do
  let call := Machine.call 100
  let owns ← call (← getProp call error (.str "hasOwnProperty")) error [.str "message"]
  let descriptor ← getOwnPropertyDescriptor error (.str "message")
  if owns != .bool expected.isSome then return false
  match expected, descriptor with
  | none, .undef => return true
  | some text, .obj addr =>
    let obj := (← getState).objAt addr
    return dataIs obj "value" (.str text) true true true &&
      dataIs obj "writable" (.bool true) true true true &&
      dataIs obj "enumerable" (.bool false) true true true &&
      dataIs obj "configurable" (.bool true) true true true
  | _, _ => return false

private def errorIdentityScenario : M errorInstanceWorld (List Bool) := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := CoreJS.ModelTest.runValue 100 env
  let call := Machine.call 100
  let original ← eval (.new (binding "Error") [.str "same payload"])
  let called ← eval (.call (binding "Error") [.str "same payload"])
  let samePayload ← eval (.new (binding "Error") [.str "same payload"])
  let rethrow : Expr := .func (.mk (.fixed "rethrow") .normal false ["value"] [
    .tryCatch (.throw (.var "value")) (some "caught") (.throw (.var "caught"))])
  let rethrowFn ← eval rethrow
  let escaped ← attempt (call rethrowFn .undef [original])
  let .error escaped := escaped | unknown "rethrow helper returned instead of throwing"
  let sameIdentity ← lift (strictEq escaped original errorInstanceWorld.hostObject)
  let distinctIdentity ← lift (strictEq escaped samePayload errorInstanceWorld.hostObject)
  let sameAsCall ← lift (strictEq original called errorInstanceWorld.hostObject)
  let distinctFromCall := !sameAsCall
  unless distinctFromCall do
    unknown "new Error and Error call reused an address"
  let escapedMessage ← getProp call escaped (.str "message")
  let calledMessage ← getProp call called (.str "message")
  let otherMessage ← getProp call samePayload (.str "message")
  let empty ← eval (.new (binding "Error") [])
  let undefined ← eval (.new (binding "Error") [.undef])
  let emptyMessage ← getProp call empty (.str "message")
  let undefinedMessage ← getProp call undefined (.str "message")
  let distinctDefaults ← lift (strictEq empty undefined errorInstanceWorld.hostObject)
  let explicit ← eval (.call (binding "Error") [.str ""])
  let checks ← [empty, undefined, explicit, escaped].zip [none, none, some "", some "same payload"]
    |>.mapM fun (err, expected) => checkMessage err expected
  let prototype ← eval (.get (binding "Error") (.str "prototype"))
  setProp call prototype (.str "message") (.str "inherited")
  let inherited ← getProp call empty (.str "message")
  let own ← getProp call explicit (.str "message")
  pure [sameIdentity, !distinctIdentity, distinctFromCall,
    escapedMessage == .str "same payload", calledMessage == .str "same payload",
    otherMessage == .str "same payload", emptyMessage == .str "", undefinedMessage == .str "",
    !distinctDefaults, checks.all id, inherited == .str "inherited", own == .str ""]

private def checkConstructionBoundaries : IO Unit := do
  let state := initialState errorInstanceWorld 1 []
  let .ok (.obj a) next := CoreJS.ModelTest.runValue 100 ⟨[], .undef, none⟩
      (.new (binding "Error") []) state |
    throw (IO.userError "Error allocation did not yield a heap address")
  unless (next.objAt a).any (·.proto == some chromiumErrorProto) &&
      (state.objAt a).isNone do
    throw (IO.userError "Error allocation did not extend the heap with the live prototype")
  let .unknown .. := getOwnPropertyDescriptor (.obj a) (.str "stack") next |
    throw (IO.userError "unmodeled stack descriptor was decided")
  let .unknown .. := hasOwnProperty (.host (.embedder "Error instance 0")) (.str "message") next |
    throw (IO.userError "a string forged an Error handle")
  for expr in [
      .new (binding "Error") [.num 1],
      .call (binding "Error") [.num 1],
      .new (binding "Error") [.obj []],
      .new (binding "Error") [.str "same payload", .obj []]] do
    match runExpr errorInstanceWorld expr with
    | .unknown _ _ => pure ()
    | _ => throw (IO.userError "unsupported Error coercion or options crossed its boundary")

private def checkErrorTargets : IO Unit := do
  let state := { initialState errorInstanceWorld 1 [] with region := 1 }
  let error := Val.host Error.identity
  let call := Machine.call (W := errorInstanceWorld) 100
  let fn := Expr.func (.mk (.fixed "Alternate") .normal true [] [])
  let trap := Expr.func (.mk (.fixed "") .normal true [] [.throw (.str "lookup")])
  let proxy := Expr.new (binding "Proxy") [fn, .obj [.init (.str "get") trap]]
  let prepare : M errorInstanceWorld (Val × Val) := do
    let eval := CoreJS.ModelTest.runValue 100 ⟨[], .undef, none⟩
    let alternate ← eval fn
    let proto ← getProp call alternate (.str "prototype")
    setProp call proto (.str "message") (.str "alternate")
    return (alternate, ← eval proxy)
  let .ok (alternate, throwing) ready := prepare state |
    throw (IO.userError "could not prepare Error targets")
  let .throw (.str "lookup") _ := getProp call throwing (.str "prototype") ready |
    throw (IO.userError "control prototype lookup did not throw")
  for target in [alternate, throwing, .host IntrinsicName.object] do
    let .unknown (.world "Error construction requires the intrinsic Error new target") _ :=
        Machine.construct 100 target error [] ready |
      throw (IO.userError "alternate Error construction must stop at native dispatch")
  for run in [call error throwing [], Machine.construct 100 error error []] do
    let .ok result after := run ready |
      throw (IO.userError "plain call or ordinary Error construction failed")
    let .ok (.str "") _ := getProp call result (.str "message") after |
      throw (IO.userError "expected the intrinsic Error message")

private def checkEngineErrorBoundary : IO Unit := do
  let state : State errorInstanceWorld := initialState errorInstanceWorld 1 []
  let engineError := Val.error .type "same payload"
  match strictEq engineError engineError errorInstanceWorld.hostObject with
  | .error (.unknown detail) =>
    unless detail == "two engine errors are compared" do
      throw (IO.userError "engine error equality stopped for the wrong reason")
  | _ => throw (IO.userError "engine error equality inferred identity from its payload")
  match getProp (Machine.call 100) engineError (.str "message") state with
  | .unknown (.model detail) _ =>
    unless detail == "a property of an engine error" do
      throw (IO.userError "engine error inspection stopped for the wrong reason")
  | _ => throw (IO.userError "engine error property inspection crossed its boundary")

private def checkTypeErrors (snapshot : ErrorRealmSnapshot) (proto : Addr) : IO Unit := do
  let w := ECMAScriptStartup.world { errorRealm := some snapshot }
  let state := { initialState w 1 [] with region := 1 }
  let env : Env := ⟨[], .undef, none⟩
  let call := Machine.call (W := w) 100
  let fail := Expr.call .undef []
  let .throw (.obj a) first := CoreJS.ModelTest.runValue 100 env fail state |
    throw (IO.userError "a bad call did not throw an object")
  unless (first.objAt a).any (·.proto == some proto) &&
      dataIs (first.objAt a) "message" (.str "not a function") true false true do
    throw (IO.userError "wrong realm or message descriptor")
  let .ok (.str "TypeError") _ := getProp call (.obj a) (.str "name") first |
    throw (IO.userError "missing inherited error name")
  let .throw (.obj b) second := CoreJS.ModelTest.runValue 100 env fail first |
    throw (IO.userError "second call did not throw")
  unless a != b && dataIs (second.objAt a) "message" (.str "not a function") true false true do
    throw (IO.userError "same payload reused an object")
  let .ok scope ready := declare env [("saved", ⟨some .undef, true⟩)] state |
    throw (IO.userError "could not prepare catch")
  let rethrow := Stmt.tryCatch (.expr fail) (some "caught") (.block [
    .expr (.assign (.var "saved") (.var "caught")), .throw (.var "caught")])
  let .throw (.obj escaped) after := Machine.execStmt 100 scope rethrow ready |
    throw (IO.userError "missing rethrow")
  let .ok (.obj saved) _ := readVar scope "saved" after |
    throw (IO.userError "catch did not save its error")
  unless escaped == saved do throw (IO.userError "catch changed the thrown identity")
  let .unknown (.model _) _ := getProp call (.obj escaped) (.str "stack") after |
    throw (IO.userError "stack inspection must stop")
  for op in [call (.host IntrinsicName.symbolKeyFor) .undef [.num 1],
      call (.host IntrinsicName.throwTypeError) .undef [], weakSetAdd .null .undef,
      mapGet .null .undef, setHas .null .undef, integerViewGetter "byteLength" .null,
      integrityCall (.isExtensible true) .null] do
    let .throw (.obj addr) t := op state | throw (IO.userError "expected a native TypeError")
    unless (t.objAt addr).any (·.proto == some proto) do throw (IO.userError "wrong built-in prototype")
  let .unknown (.model _) _ :=
      attempt (CoreJS.ModelTest.runValue 100 env fail) { state with region := state.heap.size } |
    throw (IO.userError "allocation failure became catchable")

private def checkNativeThrow (snapshot : ErrorRealmSnapshot) (kind : NativeErrorKind)
    (proto : Addr) (body : Stmt) : IO Unit := do
  let w := ECMAScriptStartup.world { errorRealm := some snapshot }
  let state := { initialState w 1 [] with region := 1 }
  let .ok env ready := declare ⟨[], .undef, none⟩
      [("saved", ⟨some .undef, true⟩), ("side", ⟨some .undef, true⟩),
       (kind.name, ⟨some .null, true⟩), ("array", ⟨some (.host IntrinsicName.array), true⟩)] state |
    throw (IO.userError "could not prepare exception test")
  let code := Stmt.tryCatch (.block [.expr (.assign (.var "side") (.bool true)), body,
    .expr (.assign (.var "side") (.bool false))]) (some "caught") (.block [
      .expr (.assign (.var "saved") (.var "caught")), .throw (.var "caught")])
  let .throw (.obj a) first := Machine.execStmt 100 env code ready |
    throw (IO.userError s!"expected a caught and rethrown {kind.name}")
  let .ok (.obj saved) _ := readVar env "saved" first | throw (IO.userError "catch did not run")
  let .ok (.bool true) _ := readVar env "side" first | throw (IO.userError "wrong write order")
  let .ok (.str name) _ := getProp (Machine.call 100) (.obj a) (.str "name") first |
    throw (IO.userError "missing inherited name")
  let .ok (.str message) _ := getProp (Machine.call 100) (.obj a) (.str "message") first |
    throw (IO.userError "missing message")
  let .throw (.obj b) second := Machine.execStmt 100 env code first |
    throw (IO.userError "second exception was lost")
  unless a == saved && a != b && a.region == 1 && b.region == 1 && name == .text kind.name &&
      dataIs (second.objAt a) "message" (.str message) true false true &&
      [a, b].all (fun addr => (second.objAt addr).any (·.proto == some proto)) do
    throw (IO.userError s!"wrong {kind.name} identity, realm or descriptor")
  let .fuel := Machine.execStmt 0 env code ready |
    throw (IO.userError "fuel became catchable")

private def checkAbruptBoundaries : IO Unit := do
  let w := ECMAScriptStartup.world { errorRealm := some .node }
  let state := initialState w 1 []
  let dangling : Env := ⟨[("late", ⟨state.cells.size, 0⟩)], .undef, none⟩
  let .unknown (.model "model: missing binding cell") _ := attempt (readVar dangling "late") state |
    throw (IO.userError "missing cell was treated as a TDZ")
  let .unknown (.model _) _ := attempt (constructArray [.num (-1)]) { state with region := state.heap.size } |
    throw (IO.userError "allocation stop became a RangeError")
  for args in [[Val.num 4294967295], [.num (-0.0)], [.str "-1"], [.num (-1), .num 2]] do
    let .ok (.obj _) _ := constructArray args state | throw (IO.userError "valid Array arguments rejected")
  let legacy := initialState World.probe 1 []
  let .throw (.error .range "invalid array length") _ := constructArray [.num (-1)] legacy |
    throw (IO.userError "legacy RangeError changed")
  let .ok env ready := declare ⟨[], .undef, none⟩ [("x", ⟨none, true⟩)] legacy |
    throw (IO.userError "missing legacy binding")
  let .throw (.error .reference "cannot access 'x' before initialization") _ := readVar env "x" ready |
    throw (IO.userError "legacy ReferenceError changed")

def main : IO Unit := do
  checkAbruptBoundaries
  let s := initialState World.probe 1 []
  let ctor := s.objAt errorConstructor
  let proto := s.objAt errorProto
  unless (ctor.map (fun o => o.props.map Prod.fst)) == some
      [PropertyKey.str "length", .str "name", .str "prototype"] do
    throw (IO.userError "the standard Error constructor gained host-specific statics")
  let results :=
    [errorConstructor != errorProto, ctor.any (fun o => o.proto == some functionProto),
      proto.any (fun o => o.proto == some objectProto),
      dataIs ctor "name" (.str "Error") false false true,
      dataIs ctor "length" (.num 1) false false true,
      dataIs ctor "prototype" (.obj errorProto) false false false,
      dataIs proto "constructor" (.host (.intrinsic ⟨"%Error%"⟩)) true false true,
      dataIs proto "name" (.str "Error") true false true,
      dataIs proto "message" (.str "") true false true, methodAttributes proto "toString"]
  unless
    isUnknown (Machine.call 10 (.obj errorConstructor) .undef [] s) &&
      isUnknown (Machine.construct 10 (.obj errorConstructor) (.obj errorConstructor) [] s) do
    throw (IO.userError "unmodeled Error behavior must remain unknown")
  IO.println (String.intercalate "\n" (results.map toString))
  let state : State realm := { initialState realm 1 [] with region := 1 }
  match modeledHeritage state with
  | .ok heritage _ => IO.println (String.intercalate "\n" (heritage.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "error heritage failed")
  checkBoundaries
  checkECMAScriptPrototype
  checkEngineErrorBoundary
  let tdz := Stmt.block [.expr (.var "late"), .decl .let_ "late" (.num 1)]
  let invalid := Stmt.expr (.new (.var "array") [.num 4294967296])
  for realm in [ErrorRealmSnapshot.node, .standard, .chromium] do
    let proto := fun kind => match realm with
      | .node => errorFamilyProto true (some kind)
      | .standard => errorFamilyProto false (some kind)
      | .chromium => nativeErrorProto kind
    checkNativeThrow realm .reference (proto .reference) tdz
    checkNativeThrow realm .range (proto .range) invalid
  checkTypeErrors .node (errorFamilyProto true (some .type))
  checkTypeErrors .standard (errorFamilyProto false (some .type))
  checkTypeErrors .chromium (nativeErrorProto .type)
  checkErrorTargets
  checkConstructionBoundaries
  match errorIdentityScenario { initialState errorInstanceWorld 1 [] with region := 1 } with
  | .ok identities _ => IO.println (String.intercalate "\n" (identities.map toString))
  | .unknown why _ => throw (IO.userError s!"Error identity scenario stopped: {why.message}")
  | .throw _ _ => throw (IO.userError "Error identity scenario threw")
  | _ => throw (IO.userError "Error identity scenario did not complete")

end
