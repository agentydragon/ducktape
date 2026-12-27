module

import CoreJS.HostContract.Promise
import CoreJS.Machine.Basic

public section

open CoreJS

private def runExpr (w : World) (fuel : Nat) : Expr → M w Val :=
  (Machine.hooks w fuel).expr ⟨[], .undef, none⟩

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def refuses (r : Except String HostPromises) (needle : String) (why : String) : IO Unit :=
  match r with
  | .ok _ => throw (IO.userError s!"{why}: accepted")
  | .error msg => require ((msg.splitOn needle).length > 1) s!"{why}: {msg}"

private def comparisonWorld : World :=
  { World.probe with
    hostRef := fun
      | .binding "window", state => some (.identity (.embedder "window"), state)
      | .property (.embedder "window") "self", state => some (.identity (.embedder "self"), state)
      | .property (.embedder "window") "document", state => some (.identity (.embedder "document"), state)
      | .property (.embedder "document") "all", state => some (.identity (.embedder "document.all"), state)
      | _, _ => none
    hostObject := fun
      | .embedder "window" | .embedder "self" => some { identity := .embedder "window" }
      | .embedder "document" => some { identity := .embedder "document" }
      | .embedder "document.all" => some { identity := .embedder "document.all", htmlDda := true }
      | _ => none }

private def checkHostComparisons : IO Unit := do
  match strictEq (.host (.intrinsic .«%Number%»)) (.host (.intrinsic .«%Number%»)) with
  | .ok true => pure ()
  | _ => throw (IO.userError "the registered Number identity was not compared as an intrinsic")
  match strictEq (.host (.intrinsic .«%Number%»)) (.host (.intrinsic .«%Number.isFinite%»)) with
  | .ok false => pure ()
  | _ => throw (IO.userError "distinct registered Number identities were conflated")
  match strictEq (.host (.intrinsic .«%Number%»)) (.host (.embedder "unclassified")) with
  | .error (.unknown "host value %Number% is inspected") => pure ()
  | _ => throw (IO.userError "a native identity compared with an opaque host value")
  let window := Expr.prim (.globalRef "window") []
  let self := Expr.get window (.str "self")
  let document := Expr.get window (.str "document")
  let all := Expr.get document (.str "all")
  let comparisons := [
    ("window === window.self", Expr.binary .strictEq window self),
    ("window !== window.document", .binary .strictNe window document),
    ("window == window.self", .binary .eq window self),
    ("window != window.document", .binary .ne window document),
    ("document.all == document.all", .binary .eq all all),
    ("window !== {}", .binary .strictNe window (.obj [])),
    ("document.all !== undefined", .binary .strictNe all .undef),
    ("null !== document.all", .binary .strictNe .null all),
    ("document != null", .binary .ne document .null),
    ("undefined != document", .binary .ne .undef document),
    ("document.all == undefined", .binary .eq all .undef),
    ("null == document.all", .binary .eq .null all),
    ("!(document.all != null)", .unary .not (.binary .ne all .null))]
  for (name, expr) in comparisons do
    match Machine.runProgram comparisonWorld [] 1000 (.single [.ite expr (.block []) (.throw (.str name))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError s!"{name}: {reason}")
    | _ => throw (IO.userError name)
  let opaqueHandle := Expr.host (.embedder "unclassified")
  for expr in [Expr.binary .strictEq window opaqueHandle, .binary .strictNe opaqueHandle opaqueHandle,
      .binary .eq window opaqueHandle, .binary .ne opaqueHandle opaqueHandle,
      .binary .eq opaqueHandle .null, .binary .ne .undef opaqueHandle] do
    match Machine.runProgram comparisonWorld [] 1000 (.single [.expr expr]) with
    | .unknown (.model "host value unclassified is inspected") _ => pure ()
    | _ => throw (IO.userError "comparison accepted an unclassified handle")
  match Machine.runProgram World.probe [] 1000 (.single [.expr (.binary .eq (.host (.embedder "document.all")) .null)]) with
  | .unknown (.model "host value document.all is inspected") _ => pure ()
  | _ => throw (IO.userError "a handle's spelling supplied its HTMLDDA classification")
  match Machine.runProgram comparisonWorld [] 1000 (.single [.expr (.binary .eq document (.num 0))]) with
  | .unknown (.model "host value document is inspected") _ => pure ()
  | _ => throw (IO.userError "object-to-primitive coercion bypassed the host boundary")

private def splitWorld : World :=
  { World.probe with talk := fun
      | .host (.intrinsic .«%String.prototype.split%») receiver [separator, limit] false, state =>
        (.prim .stringSplit [receiver, separator, limit], state)
      | .value result, state => (.done result, state)
      | message, state => World.probe.talk message state }

private def checkStringSplit : IO Unit := do
  let splitKey := Expr.get (.host (.intrinsic .«%Symbol%»)) (.str "split")
  let getterMark := Expr.assignOp (.var "trace") .add (.str "get:")
  let splitter := Expr.func (.mk (.fixed "") .normal false ["text", "limit"]
    [.ret (.binary .add .this (.var "limit"))])
  let getter := Expr.func (.mk (.fixed "") .normal false []
    [.ite (.binary .strictEq .this (.str ".")) (.expr getterMark) (.throw (.str "wrong getter receiver")),
     .ret splitter])
  let descriptor := Expr.obj [.init (.str "get") getter]
  let stringProto := Expr.get (.get (.prim .globalObject []) (.str "String")) (.str "prototype")
  for owner in [stringProto, .prim .getPrototypeOf [.obj []]] do
    let body := [
      Stmt.decl .let_ "trace" (.str ""),
      .expr (.prim .defineProperty [owner, splitKey, descriptor]),
      .decl .const "split" (.callMethod (.str "a.b") (.str "split") [.str ".", .str "raw limit"]),
      .ite (.binary .strictEq (.binary .add (.var "trace") (.var "split")) (.str "get:.raw limit"))
        (.block []) (.throw (.str "inherited split getter"))]
    match Machine.runProgram splitWorld [] 1000 (.single body) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError reason.message)
    | _ => throw (IO.userError "inherited split getter order or receiver")

  let pieces (text separator : String) (limit : Expr) : Expr :=
    .callMethod (.str (.text text)) (.str "split") [.str (.text separator), limit]
  let cases : List (Expr × List JSString) := [
    (pieces "" "" .undef, []),
    (pieces "a" "," (.num 0), []),
    (pieces ",a,," "," (.num 3), ["", "a", ""]),
    (pieces "ababa" "ab" .undef, ["", "", "a"]),
    (pieces "a--b--" "--" .undef, ["a", "b", ""]),
    (pieces "🙂" "" .undef, [JSString.ofUnits [0xd83d], JSString.ofUnits [0xde42]])]
  for (expr, expected) in cases do
    let state := initialState splitWorld 1 []
    let readPieces : M splitWorld (Val × List Val) := do
      let result ← runExpr splitWorld 1000 expr
      let read := getProp (Machine.call 1000) result
      return (← read (.str "length"), ← (List.range expected.length).mapM fun i => read (.str (toString i)))
    match readPieces state with
    | .ok (length, values) _ =>
      require (length == .num (Float.ofNat expected.length) && values == expected.map Val.str)
        "split returned different pieces"
    | .unknown reason _ => throw (IO.userError reason.message)
    | _ => throw (IO.userError "string split did not complete")

private def checkHostTruthiness : IO Unit := do
  let window := Expr.host (.embedder "window")
  let all := Expr.host (.embedder "document.all")
  let examples : List (String × Expr) := [
    ("window && true", .logical .and window (.bool true)),
    ("window || false", .binary .strictEq (.logical .or window (.bool false)) window),
    ("document.all && true", .binary .strictEq (.logical .and all (.bool true)) all),
    ("document.all || true", .logical .or all (.bool true)),
    ("document.all ?? true", .binary .strictEq (.logical .nullish all (.bool true)) all),
    ("!document.all", .unary .not all),
    ("window ? true : false", .cond window (.bool true) (.bool false)),
    ("window?.self", .binary .strictEq (.chain window [.guard, .get (.str "self")]) window)]
  for (name, expr) in examples do
    match Machine.runProgram comparisonWorld [] 1000 (.single [.ite expr (.block []) (.throw (.str name))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError s!"{name}: {reason}")
    | _ => throw (IO.userError name)
  let handle := Expr.host (.embedder "unclassified")
  for expr in [Expr.unary .not handle, .logical .nullish handle .null, .cond handle .null .undef] do
    match Machine.runProgram comparisonWorld [] 1000 (.single [.expr expr]) with
    | .unknown (.model "host value unclassified is inspected") _ => pure ()
    | _ => throw (IO.userError "truthiness accepted an unclassified handle")

private def checkDescriptorComparisons : IO Unit := do
  let original := Val.host (.embedder "original")
  let replacement := Val.str "replacement"
  let descriptor : Desc := { kind := .data (.value replacement none) }
  for configurable in [false, true] do
    match applyDesc (some (.data original true false configurable)) descriptor with
    | .ok (some (.data value true false flag)) =>
      require (value == replacement && flag == configurable) "write changed data property attributes"
    | _ => throw (IO.userError "a writable data update inspected the old value")
  match applyDesc (some (.data original false false true)) descriptor with
  | .ok (some (.data value false false true)) =>
    require (value == replacement) "configurable data property kept the old value"
  | _ => throw (IO.userError "a configurable data update inspected the old value")
  match applyDesc (some (.accessor original .undef false true)) { kind := .accessor (.getter .undef none) } with
  | .ok (some (.accessor .undef .undef false true)) => pure ()
  | _ => throw (IO.userError "a configurable accessor update inspected the old getter")
  let fixed := some (Property.data original false false false)
  match applyDesc fixed descriptor with
  | .error (.unknown _) => pure ()
  | _ => throw (IO.userError "updating a fixed value skipped the identity comparison")
  match applyDesc fixed { kind := .data (.value replacement (some true)) } with
  | .ok none => pure ()
  | _ => throw (IO.userError "a forbidden writable attribute inspected the old value")

private def checkFunctionMetadata : IO Unit := do
  let realm := (HostPromise.premisesFor [.ecmascript]).startupWorld World.probe
  let objectMethod := Expr.get (.prim (.globalRef "Object") []) (.str "toString")
  let functionPrototype := Expr.get (.prim (.globalRef "Function") []) (.str "prototype")
  let compare : M realm Bool := do
    let value ← runExpr realm 100 objectMethod
    let method ← runExpr realm 100 (.get functionPrototype (.str "toString"))
    let fn ← getNonProxyObj (← requireObj "Function.prototype.toString" method)
    let same := value == method
    match fn.props.lookup (.str "name"), fn.props.lookup (.str "length") with
    | some (.data (.str name) false false true), some (.data (.num length) false false true) =>
      pure (same && name == "toString" && length == 0)
    | _, _ => pure false
  let state := initialState realm 1 []
  match compare state with
  | .ok result _ => require result "native toString identity or descriptors differed"
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "reading native toString failed")
  let replaced : M realm Val := do
    let prototype ← runExpr realm 100 functionPrototype
    setProp (Machine.call 100) prototype (.str "toString") (.num 0)
    runExpr realm 100 objectMethod
  match replaced state with
  | .unknown (.model "cannot verify Object.toString after Function.prototype.toString changed") _ => pure ()
  | _ => throw (IO.userError "the Object.toString observation survived replacing Function.prototype.toString")

private def checkAmbientUndefinedType : IO Unit := do
  for binding in ["require", "loaderHook"] do
    let promise := HostPromise.typeofUndefined binding
    let supplied : HostPromise := .observations "loader" { typeofBindings := [(binding, .function)] }
    let loader ← IO.ofExcept (({} : HostPromises).add supplied)
    refuses (loader.add promise) "same typeof observation" s!"a loader exposes callable {binding}"
    for (premise, expected) in [(promise, "undefined"), (supplied, "function")] do
      let world := (HostPromise.premisesFor [premise]).startupWorld World.probe
      let state := initialState world 0 []
      match runExpr world 100 (.prim (.globalTypeof binding) []) state with
      | .ok (.str value) _ => require (value == (expected : JSString)) "the host typeof result changed"
      | _ => throw (IO.userError s!"the host did not answer typeof {binding}")
      match readHostRef (.binding binding) state with
      | .unknown (.unansweredHostRef (.binding name)) _ =>
        require (name == binding) "the unanswered host reference changed"
      | _ => throw (IO.userError "the typeof premise established a bare binding read")

/-- A permissive base must not accept an invisible write behind a promised
slot, even when the only read names another handle or is typeof. -/
private def checkRealmSlots : IO Unit := do
  let base := { World.probe with
    hostObject := fun
      | .embedder "alias" => some { identity := IntrinsicName.math }
      | _ => none
    hostSet := fun _ _ _ s => some (.ret .undef, s) }
  let facts : HostPremises := {
    refs := [(.property (.embedder "alias") "min", .identity (.intrinsic .«%Math.min%»))]
    typeofBindings := [("absent", .undefined), ("typeofOnly", .function)] }
  let world := facts.startupWorld base
  for name in ["absent", "typeofOnly"] do
    require (world.hostSet (.embedder "globalThis") name (.prim (.num 1)) world.init).isNone
      s!"a delegated {name} write could preserve a stale typeof"
  let some (.ret .undef, written) := world.hostSet IntrinsicName.math "min" (.handle 1 true) world.init
    | throw (IO.userError "a writable method cannot be replaced")
  for owner in [IntrinsicName.math, HostIdentity.embedder "alias"] do
    let some (.inr (.handle 1), _) := world.observeRef (.property owner "min") written
      | throw (IO.userError "an alias retained the original method")
    let .ok (true, _) := world.respond (.has owner "min") written
      | throw (IO.userError "an alias lost the written member")

/-- A reentrant write is committed even if the callback and its caller
both throw. The fresh read uses the state carried by the abrupt result. -/
private def checkThrowingWrite : IO Unit := do
  let base := { World.probe with
    talk := fun
      | .host (.embedder "invoke") _ [.handle k] false, s => (.call (.handle k) (.prim .undef) [], s)
      | .threw v, s => (.throw v, s)
      | _, s => (.unknown "unexpected interaction", s) }
  let w := HostPremises.ecmascript.startupWorld base
  let array := Expr.prim (.globalRef "Array") []
  let callback := Expr.func (.mk (.fixed "callback") .normal false [] [
    .expr (.assign (.member (.host (.embedder "globalThis")) (.str "Array")) (.num 12345)),
    .throw (.str "after write")])
  let .throw (.str "after write") s := Machine.runProgram w [] 100 (.single [
      .expr (.call (.host (.embedder "invoke")) [callback])])
    | throw (IO.userError "the callback did not complete abruptly")
  let .ok (.num n) _ := runExpr w 32 array s
    | throw (IO.userError "the callback write was lost")
  require (n == 12345) "a host reply restored the initial constructor"

/-- Repeated writes of one modeled object pass through the startup world's
host responder as the same handed handle, and a later global read resolves it
back to the original object. -/
private def checkRepeatedObjectWrite : IO Unit := do
  let world := HostPremises.ecmascript.startupWorld World.probe
  let object := Expr.obj []
  let run := Machine.runProgram world [] 100 (.single [
    .decl .const "value" object,
    .expr (.assign (.member (.host (.embedder "globalThis")) (.str "Array")) (.var "value")),
    .expr (.assign (.member (.host (.embedder "globalThis")) (.str "Array")) (.var "value")),
    .ite (.binary .strictEq (.var "value") (.prim (.globalRef "Array") [])) (.block [])
      (.throw (.str "host write changed object identity")),
  ])
  match run with
  | .ok _ state =>
    require (state.world.handed.size == 1) "the same object was handed more than once"
  | _ => throw (IO.userError "the startup world did not preserve repeated object writes")

private def checkRestore : IO Unit := do
  let w := HostPremises.ecmascript.startupWorld World.probe
  let key := Val.str "defineProperty"
  let constructor := Val.host IntrinsicName.object
  let run : M w (List Val) := do
    let call := Machine.call (W := w) 32
    let saved ← getProp call constructor key
    setProp call constructor key (.num 12345)
    let replaced ← getProp call constructor key
    setProp call constructor key saved
    return [saved, replaced, ← getProp call constructor key]
  let .ok values _ := run (initialState w 0 [])
    | throw (IO.userError "restoring the saved method stopped")
  let original := Val.host Object.definePropertyHandle
  require (values == [original, .num 12345, original]) "restoring a method changed its identity"

def main : IO Unit := do
  checkRestore
  checkThrowingWrite
  checkRepeatedObjectWrite
  checkRealmSlots
  for id in [Object.hasOwnHandle, Array.isArrayHandle] do
    unless toBoolean (.host id) matches .ok true do
      throw (IO.userError s!"expected truthy intrinsic {id}")
  unless toBoolean (.host (.embedder "document.all")) comparisonWorld.hostObject matches .ok false do
    throw (IO.userError "HTMLDDA must remain falsy")
  unless toBoolean (.host (.embedder "Object.hasOwn")) matches .error (.unknown _) do
    throw (IO.userError "a spelling alone does not identify an intrinsic")
  checkFunctionMetadata
  checkAmbientUndefinedType
  checkStringSplit
  checkDescriptorComparisons
  checkHostComparisons
  checkHostTruthiness
  match readHostRef (.binding "console") (initialState World.probe 0 []) with
  | .unknown (.unansweredHostRef (.binding "console")) _ => pure ()
  | _ => throw (IO.userError "an unanswered global read lost its host reference")
  -- `ecmascript` fixes the reads. The ECMAScript type follows even
  -- when the world supplies no separate typeof observations.
  let language := HostPromise.premisesFor [.ecmascript]
  require (language.typeofBindings == [("BigInt", .function)])
    "BigInt remains an independent typeof-only observation"
  require (!(language.typeofIdentities.any fun (id, _) =>
      [(HostIdentity.intrinsic .«%Math.abs%»), (HostIdentity.intrinsic .«%Math.clz32%»), (HostIdentity.intrinsic .«%Math.floor%»)].contains id))
    "ECMAScript derives registered Math callable types without duplicate observations"
  require ((intrinsicType? (HostIdentity.intrinsic .«%Number%»)).map TypeofTag.text == some "function" &&
      (intrinsicType? (HostIdentity.intrinsic .«%Math.abs%»)).map TypeofTag.text == some "function")
    "registered native identities supply their ECMAScript typeof"
  let symbol := HostRef.property (.intrinsic .«%Symbol%») "for"
  let realm := language.startupWorld World.probe
  let state := initialState realm 0 []
  let guardExpr := Expr.logical .and
    (.binary .strictEq (.prim (.globalTypeof "Symbol") []) (.str "function"))
    (.binary .strictEq (.unary .typeof (StableIntrinsic.unreplacedSymbol.readExpr)) (.str "function"))
  match runExpr realm 100 guardExpr state with
  | .ok (.bool true) _ => pure ()
  | _ => throw (IO.userError "unreplaced Symbol did not settle its typeof guard")
  for constructor in [CoreJS.Promise.identity, CoreJS.Error.identity] do
    let reads : HostPremises := { refs := [(.binding "saved", .identity constructor)] }
    let savedWorld := reads.startupWorld World.probe
    match runExpr savedWorld 100 (.prim (.globalTypeof "saved") [])
        (initialState savedWorld 0 []) with
    | .ok (.str t) _ => require (t == "function") s!"wrong typeof for {constructor}"
    | _ => throw (IO.userError s!"reading {constructor} did not settle typeof")
  let promise := Val.host CoreJS.Promise.identity
  let error := Val.host CoreJS.Error.identity
  match strictEq promise promise, strictEq promise error with
  | .ok true, .ok false => pure ()
  | _, _ => throw (IO.userError "native Promise and Error identities were not comparable")
  let replaced : HostPremises := { refs := [(.binding "Symbol", .identity (.intrinsic .«%Symbol%»)), (symbol, .number 0)] }
  let replacedWorld := replaced.startupWorld World.probe
  match runExpr replacedWorld 100 (.unary .typeof StableIntrinsic.unreplacedSymbol.readExpr)
      (initialState replacedWorld 0 []) with
  | .ok (.str t) _ => require (t == "number") "typeof ignored the replacement value"
  | _ => throw (IO.userError "typeof did not inspect the actual property value")
  -- Override the ambient binding while retaining the standard receiver's property reads.
  let bindings : HostPremises := { refs := [(.binding "saved", .identity (.intrinsic .«%Math%»)), (.binding "Math", .identity (.embedder "other"))] }
  let aliasWorld := bindings.startupWorld realm
  let member := fun name => Expr.get (.prim (.globalRef name) []) (.str "min")
  let read := fun name fuel => runExpr aliasWorld fuel (member name) (initialState aliasWorld 0 [])
  -- The property lookup can stop at tick seven. A successful read
  -- needs one more tick to return the method.
  let .fuel := read "saved" 7 | throw (IO.userError "saved method returned before the final tick")
  let .fuel := read "Math" 6 | throw (IO.userError "rebound method inspected before the property lookup")
  match read "saved" 8 with
  | .ok (.host (.intrinsic .«%Math.min%»)) _ => pure ()
  | _ => throw (IO.userError "saved realm receiver lost its static method")
  match read "Math" 7 with
  | .unknown (.unansweredHostRef (.property (.embedder "other") "min")) _ => pure ()
  | _ => throw (IO.userError "a rebound global inherited the native static method")
  let window := HostPromise.premisesFor [HostPromise.windowStartup]
  require (window.refs.lookup (.binding "document") == some (.identity (.embedder "document")) &&
    window.refs.lookup (.property (.embedder "document") "nodeType") == some (.number 0x4022000000000000) &&
    (window.typeofBindings.lookup "Worker").isNone && (window.refs.lookup symbol).isNone)
    "selecting Window described an undeclared capability"
  let given ← IO.ofExcept (({} : HostPromises).add HostPromise.ecmascript)
  refuses (given.add (.observations "other" { typeofIdentities := [((HostIdentity.intrinsic .«%Proxy%»), .object)] }))
    "same typeof observation" "conflicting host identity types"
  refuses (given.add (.observations "other" { typeofBindings := [("Proxy", .undefined)] }))
    "type of the value read from Proxy" "conflicting global types"
  refuses (given.add (.observations "other" { typeofIdentities := [((HostIdentity.intrinsic .«%Symbol.for%»), .object)] }))
    "intrinsic type" "the host cannot reclassify an intrinsic"
  let some base := (({} : HostPromises).add .ecmascript).toOption | throw (IO.userError "bundle refused")
  require (base.entries.map (fun (p, by_) => (p.id, by_)) ==
      [("ecmascript", none), (StableIntrinsic.standardMathPI.id, some "ecmascript"),
        (StableIntrinsic.unreplacedSymbol.id, some "ecmascript"),
        ("Object.defineProperty", some "ecmascript"),
        ("Object.defineProperties", some "ecmascript"), (StableIntrinsic.mathMin.id, some "ecmascript"),
        ("unreplaced_Map", some "ecmascript"), ("unreplaced_Set", some "ecmascript"),
        ("unreplaced_WeakMap", some "ecmascript"),
        ("unreplaced_WeakSet", some "ecmascript")])
    "a bundle brings what it implies"
  require (base.given == [.ecmascript]) "only the bundle is given"
  refuses (base.add .ecmascript) "is given twice (already given)" "bundle twice"
  refuses (base.add (.intrinsic .standardMathPI)) "is given twice (already implied by `ecmascript`)"
    "a promise the bundle implies"
  -- A test-only descriptor reading the binding `Math` as another host value.
  let other : StableIntrinsic := ⟨"test-other-Math", ⟨"Math", .unlisted "test.otherMath"⟩, ⟨"PI", .number 0⟩⟩
  refuses (base.add (.intrinsic other)) "contradicts `ecmascript`" "contradiction"
  let some both := (base.add (.importMetaAbsent "env")).toOption | throw (IO.userError "independent promise refused")
  require (both.given == [.ecmascript, .importMetaAbsent "env"]) "independent promises compose"
  require (HostPromise.sharedMeta both.given == [.absentKey "env"]) "absent keys"
  require (HostPromise.intrinsics both.given ==
      [.standardMathPI, .unreplacedSymbol, .objectDefineProperty, .objectDefineProperties, .mathMin])
    "implied intrinsics"
  let absent := HostPromise.globalPropertyUndefined "key:with:colons"
  require (HostPromise.globalAbsentRootKeys [.ecmascriptGlobal, absent] == [(.str "key:with:colons", absent.id)])
    "only an undefined global property observation protects its inherited key"
  -- A test-only descriptor reading the binding `WeakMap` as another host value.
  let otherWeakMap : StableIntrinsic := ⟨"test-other-WeakMap", ⟨"WeakMap", .unlisted "test.otherWeakMap"⟩, ⟨"size", .undef⟩⟩
  refuses (base.add (.intrinsic otherWeakMap)) "contradicts `ecmascript`" "a binding fact contradiction"
