module

import Checker.Compare.Product

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def arrow (params : List Name) (body : List Stmt) : Expr :=
  .func (.mk (.fixed "") .arrow false params body none)

private def const (x : Name) (e : Expr) : Stmt := .decl .const x e
private def call (f : Name) (args : List Expr := []) : Expr := .call (.var f) args
private def host (args : List Expr := []) : Expr := .call (.host (.embedder "external")) args
private def record (n : Float) : Expr := .obj [.init (.str "v") (.num n)]
private def read (x : Name) : Expr := .get (.var x) (.str "v")

private inductive Verdict where
  /-- Both statements have summaries, and they may swap. -/
  | swap
  /-- Both have summaries, but they meet or need a fact the prefix lost. -/
  | keep
  /-- One of them has no summary. -/
  | opaque
  deriving BEq, Repr

private def linkUnits (body : List Stmt) : IO (State World.probe × List LinkedUnit) := do
  let p := Program.single body
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  return (ready, unitsOf linked)

/-- Compare the last `n` statements with their reversal, after the ones before them. -/
private def decide (n : Nat) (body : List Stmt) (ps : List HostPromise := []) : IO Verdict := do
  let (ready, units) ← linkUnits body
  let window := units.drop (units.length-n)
  let before := units.take (units.length-n)
  let k := (Footprint.Known.start ps ready).extend before
  if (Relational.compare ps ready units (before ++ window.reverse)) matches .ok _ then
    return .swap
  return if window.all fun u => (Footprint.summary? k.answers k.state u).isSome then .keep else .opaque

/-- The summary of the last statement from the exactly known state. -/
private def lastSummary (body : List Stmt) (ps : List HostPromise := []) : IO (Option (Option Bool)) := do
  let (ready, units) ← linkUnits body
  let some u := units.getLast? | throw (IO.userError "empty program")
  let k := (Footprint.Known.start ps ready).extend units.dropLast
  return some ((Footprint.summary? k.answers k.state u).map fun x => x.throws)

/-- A native cursor requires the live iteration methods. Unlike a spread,
a short binding or assignment also observes return, including an inherited method. -/
private def checkIteratorGuards : IO Unit := do
  let array := Expr.arr [.num 1]
  let spread := const "copy" (.arr [.spreadArg array])
  let short := Stmt.bind .const (.array [some (.name "x")] none) array
  let (ready, units) ← linkUnits [spread, short, .expr (.assignArray [] array)]
  let [copy, bind, assign] := units | throw (IO.userError "expected three iterator users")
  let check (name : String) (owner : Addr) (key : PropertyKey) (expectCopy : Bool) := do
    let .ok () state := modifyObj owner (fun o =>
      { o with props := setOwn o.props key (.data (.num 0) true false true) }) ready
      | throw (IO.userError "cannot patch iterator method")
    let k := Footprint.Known.start [] state
    unless (Footprint.summary? k.answers k.state copy).isSome == expectCopy &&
        (Footprint.summary? k.answers k.state bind).isNone &&
        (Footprint.summary? k.answers k.state assign).isNone do
      throw (IO.userError s!"incorrect iterator guard for {name}")
  check "Symbol.iterator" arrayProto (.symbol (.wellKnown .iterator)) false
  check "next" arrayIteratorProto (.str "next") false
  check "return" iteratorProto (.str "return") true
  let chars (body : Stmt) := Stmt.forOf .const (.name "x") (.str "ab") body
  let (ready, units) ← linkUnits [chars .cont, chars .brk]
  let [drain, stop] := units | throw (IO.userError "expected two string loops")
  let .ok () patched := modifyObj SpecRealm.stringIteratorPrototype (fun o =>
    { o with props := setOwn o.props (.str "return") (.data (.num 0) true false true) }) ready
    | throw (IO.userError "cannot patch string iterator")
  let k := Footprint.Known.start [] patched
  unless (Footprint.summary? k.answers k.state drain).isSome &&
      (Footprint.summary? k.answers k.state stop).isNone do
    throw (IO.userError "only early exit should consult string iterator return")

/-- The installed getter reads the receiver, but a replacement on the
prototype takes precedence over the matcher slot. -/
private def checkRegExpSource : IO Unit := do
  let re := Expr.regexp ⟨"x", "g"⟩
  let source := Expr.get re (.str "source")
  let (ready, units) ← linkUnits [.ite (.binary .strictEq source (.str "x")) (.block []) (.throw .undef)]
  let [readSource] := units | throw (IO.userError "expected one source check")
  let check (state : State World.probe) (throws : Bool) := do
    let k := Footprint.Known.start [] state
    let some x := Footprint.summary? k.answers k.state readSource
      | throw (IO.userError "missing RegExp source summary")
    unless x.throws == throws do throw (IO.userError "incorrect RegExp source lookup")
  check ready false
  let .ok () replaced := modifyObj regexpProto (fun o =>
    { o with props := setOwn o.props (.str "source") (.data (.str "y") true false true) }) ready
    | throw (IO.userError "cannot replace RegExp source")
  check replaced true

/-- With no prototypes, six descriptor fields need one set of three guarded
walks each. Repeating the search for the present fields exceeds this budget. -/
private def checkDescriptorBudget : IO Unit := do
  let initial := { initialState World.probe 1 [] with region := 1 }
  let .ok target s := alloc { proto := none, props := [] } initial
    | throw (IO.userError "cannot allocate target")
  let .ok desc t := alloc { proto := none, props := [
      ("value", .data (.num 7) true true true), ("writable", .data (.bool true) true true true)] } s
    | throw (IO.userError "cannot allocate descriptor")
  let search := Footprint.defineProperty? (s := Footprint.Probe.of t) 10 (fun _ _ _ _ => failure)
    [.obj target, .str "v", .obj desc]
  let some result := search.run' 18 | throw (IO.userError "repeated descriptor lookup")
  let after := (Footprint.Probe.of t).runAll result.edits
  let some (.data (.num value) true false false) := (after.objAt target).bind (fun o => o.props.lookup (.str "v"))
    | throw (IO.userError "missing descriptor write")
  unless value == 7 do throw (IO.userError "wrong descriptor value")

private def checkIntegerViewWrites : IO Unit := do
  let initial := { initialState World.probe 1 [] with region := 1 }
  let .ok view s := alloc { proto := none, props := [], kind := .integerView ⟨.embedder "bytes", 1, .uint8⟩ } initial
    | throw (IO.userError "cannot allocate typed array")
  let .ok child t := alloc { proto := some view, props := [] } s
    | throw (IO.userError "cannot allocate receiver")
  let write (receiver : Addr) (key value : Val) :=
    (Footprint.setProperty? (s := Footprint.Probe.of t) 10 (fun _ _ _ _ => failure)
      (.obj receiver) key value).run' 100
  for key in [Val.num 1, .str "-0", .str "-1"] do
    let some result := write view key (.num 2) | throw (IO.userError "missing invalid index summary")
    unless result.edits.isEmpty && (result.outcome matches .ok ()) do
      throw (IO.userError "invalid index must not write the backing store")
  let some conversion := write view (.str "1") (.symbol (.wellKnown .iterator))
    | throw (IO.userError "missing symbol conversion")
  unless conversion.outcome matches .throw (.error .type _) do
    throw (IO.userError "invalid index must still convert the value")
  if (write view (.num 0) (.num 2)).isSome || (write child (.num 1) (.num 2)).isSome ||
      (write view (.num 1) (.obj child)).isSome then
    throw (IO.userError "backing writes, typed prototypes and unknown conversions must remain unsupported")

/-- A normal finalizer resumes the saved throw. These nine transitions only
move control; observing the completed result takes one more unit of fuel. -/
private def checkFinally : IO Unit := do
  let s := Footprint.Probe.of (initialState World.probe 1 [])
  let stmt := Stmt.tryFinally (.throw (.str "reason")) (.expr .undef)
  let run := fun fuel => Footprint.statement? {} fuel { vars := [], this := .undef } stmt s
  let some short := (run 9).run' 9 | throw (IO.userError "missing bounded finalizer summary")
  unless short.outcome matches .fuel do throw (IO.userError "premature finalizer result")
  if ((run 10).run' 8).isSome then throw (IO.userError "skipped a finalizer step")
  let some result := (run 10).run' 9 | throw (IO.userError "missing finalizer result")
  unless result.reads.isEmpty && result.edits.isEmpty && (result.outcome matches .throw (.str "reason")) do
    throw (IO.userError "expected the original throw without store effects")

private def checkSymbolIdentity : IO Unit := do
  let id : Footprint.SymbolId := ⟨4, ⟨2, 7⟩⟩
  let hostName := "\x00.4.2.7"
  let replacement := Val.obj ⟨9, 3⟩
  let valuation : Footprint.Valuation := fun _ => replacement
  unless Footprint.fillVal valuation (.host (.embedder hostName)) == .host (.embedder hostName) do
    throw (IO.userError "a host identity was mistaken for a checker symbol")
  unless Footprint.fillVal valuation (.checkerSymbol id.step id.binding) == replacement do
    throw (IO.userError "a checker symbol did not use its typed valuation")
  unless Footprint.closedVal (.host (.embedder hostName)) && !Footprint.closedVal (.checkerSymbol id.step id.binding) do
    throw (IO.userError "host and checker symbol closedness was conflated")

private def checkSharedOperatorDecisions : IO Unit := do
  let initial := { initialState World.probe 1 [] with region := 1 }
  let .ok target s := alloc { proto := none, props := [] } initial
    | throw (IO.userError "cannot allocate proxy target")
  let .ok handler s := alloc { proto := none, props := [] } s
    | throw (IO.userError "cannot allocate proxy handler")
  let proxy (callable : Bool) : Obj := { proto := none, props := [], kind := .proxy ⟨target, handler, callable⟩ }
  let .ok callableProxy s := alloc (proxy true) s
    | throw (IO.userError "cannot allocate callable proxy")
  let .ok ordinaryProxy s := alloc (proxy false) s
    | throw (IO.userError "cannot allocate noncallable proxy")
  let .ok ordinaryFunction s := alloc
      { proto := none, props := [], code := some (.host (.embedder "callable test function")) } s
    | throw (IO.userError "cannot allocate ordinary function")
  let fixedKey := PropertyKey.str "fixed"
  let .ok lockedObject s := alloc
      { proto := none, props := [(fixedKey, .data (.num 1) true true false)] } s
    | throw (IO.userError "cannot allocate non-configurable property owner")
  let .ok removableObject s := alloc
      { proto := none, props := [(fixedKey, .data (.num 2) true true true)] } s
    | throw (IO.userError "cannot allocate configurable property owner")
  let .ok unobservedObject s := alloc
      { proto := none, props := [(fixedKey, .unobserved)] } s
    | throw (IO.userError "cannot allocate unobserved property owner")
  let .ok absentObject s := alloc { proto := none, props := [] } s
    | throw (IO.userError "cannot allocate absent property owner")
  let probe := Footprint.Probe.of s
  for (address, expected) in [(callableProxy, true), (ordinaryProxy, false), (ordinaryFunction, true)] do
    unless isCallable s (.obj address) == expected do
      throw (IO.userError "incorrect shared callable decision")
    match CoreJS.typeOf s (.obj address) with
    | .ok actual =>
      let expectedTag := if expected then "function" else "object"
      unless actual == expectedTag do throw (IO.userError s!"typeof returned {actual} instead of {expectedTag}")
    | .error _ => throw (IO.userError "typeof inspected a modeled heap object")
    let same := Footprint.Alike.refl [.object address] probe.state
    have _agrees := Footprint.isCallable_object_agrees (s := probe) (a := address)
      (t := probe.state) same
    pure ()
  for (address, expected) in [
      (absentObject, OwnDeleteDecision.absent),
      (unobservedObject, .unobserved),
      (removableObject, .remove),
      (lockedObject, .reject)] do
    let same := Footprint.Alike.refl [.object address] probe.state
    have _decisionAgrees := Footprint.ownDeleteDecision_object_agrees (s := probe)
      (a := address) (k := fixedKey) (t := probe.state) same
    unless (probe.state.objAt address).map (·.ownDeleteDecision fixedKey) == some expected do
      throw (IO.userError "strict delete selected the wrong own-property decision")
  match CoreJS.deleteProp (.obj removableObject) (.str "fixed") s with
  | .ok (.bool true) after =>
    unless (after.objAt removableObject).any (fun obj => obj.props.lookup fixedKey == none) do
      throw (IO.userError "strict deletion did not remove a configurable property")
  | _ => throw (IO.userError "strict deletion failed for a configurable property")
  match CoreJS.deleteProp (.obj absentObject) (.str "fixed") s with
  | .ok (.bool true) _ => pure ()
  | _ => throw (IO.userError "strict deletion failed for an absent property")
  match CoreJS.deleteProp (.obj unobservedObject) (.str "fixed") s with
  | .unknown _ _ => pure ()
  | _ => throw (IO.userError "strict deletion observed an unobserved property")
  match CoreJS.deleteProp (.obj lockedObject) (.str "fixed") s with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "strict deletion did not throw for a non-configurable property")

private def checkBinaryRealmGuards : IO Unit := do
  let cases := [
    ("BigInt division by zero", BinOp.div, Val.bigint 42, Val.bigint 0, true),
    ("BigInt remainder by zero", BinOp.mod, Val.bigint 42, Val.bigint 0, true),
    ("BigInt negative exponent", BinOp.exp, Val.bigint 2, Val.bigint (-1), true),
    ("BigInt unsigned right shift", BinOp.ushr, Val.bigint 42, Val.bigint 0, true),
    ("BigInt plus Number", BinOp.add, Val.bigint 42, Val.num 1, true),
    ("Number minus BigInt", BinOp.sub, Val.num 1, Val.bigint 42, true),
    ("BigInt equality with Number", BinOp.eq, Val.bigint 42, Val.num 42, false),
    ("BigInt ordering with Number", BinOp.lt, Val.bigint 42, Val.num 43, false),
    ("BigInt string concatenation", BinOp.add, Val.bigint 42, Val.str "x", false),
    ("BigInt positive exponent", BinOp.exp, Val.bigint 2, Val.bigint 3, false),
    ("BigInt division by nonzero", BinOp.div, Val.bigint 42, Val.bigint 2, false),
  ]
  for (name, op, left, right, expected) in cases do
    unless CoreJS.binaryUsesRealm op left right == expected &&
        Footprint.plainOperands op left right == !expected do
      throw (IO.userError s!"runtime/checker binary realm guard disagrees for {name}")
  let host := Val.host IntrinsicName.mathRandom
  unless !CoreJS.binaryUsesRealm BinOp.add (Val.bigint 42) host &&
      !Footprint.plainOperands BinOp.add (Val.bigint 42) host do
    throw (IO.userError "BigInt plus host entered the realm-dependent plain-operand path")

public def main : IO Unit := do
  checkSymbolIdentity
  checkSharedOperatorDecisions
  checkBinaryRealmGuards
  checkFinally
  checkIntegerViewWrites
  checkDescriptorBudget
  checkRegExpSource
  checkIteratorGuards
  let check (name : String) (expected : Verdict) (body : List Stmt) (window := 2) (ps : List HostPromise := []) := do
    let got ← decide window body ps
    unless got == expected do throw (IO.userError s!"{name}: {repr got} instead of {repr expected}")
  let start := const "start" (host)
  let box := const "box" (record 1)
  let label := const "label" (.str "ready")
  let counter := Stmt.decl .let_ "calls" (.num 0)
  let assign (n : Float) := Stmt.expr (.assign (.var "calls") (.num n))
  let put (n : Float) := Stmt.expr (.assign (.member (.var "box") (.str "v")) (.num n))
  let count := const "count" (arrow [] [assign 1, .ret (.num 7)])
  let twice := const "twice" (arrow ["x"] [.ret (.binary .add (.var "x") (.var "x"))])
  -- Both statements follow the host call and use only what it cannot reach.
  check "literals" .swap [start, const "a" (.num 1), label]
  check "own read" .swap [start, box, const "picked" (read "box"), label]
  check "two allocations" .swap [start, box, const "other" (record 2)]
  check "two arrays" .swap [start, const "a" (.arr [.num 1]), const "b" (.arr [.num 2])]
  check "local call" .swap [start, twice, const "picked" (call "twice" [.num 21]), label]
  check "two local calls" .swap [start, twice, const "a" (call "twice" [.num 1]), const "b" (call "twice" [.num 2])]
  check "writer beside a literal" .swap [start, counter, count, const "a" (call "count"), label]
  check "own property write beside a literal" .swap [start, box, put 2, label]
  check "class beside a literal" .swap [start, .decl .const "C" (.cls (.fixed "C") false (.mk (.fixed "C") .classCtor false [] [] none)
    [.method false (.str "m") (.mk (.fixed "m") .method false [] [.ret (.num 1)] none)]), label]
  let base (members : List ClassMember) (body : List Stmt := []) :=
    const "Base" (.cls (.fixed "Base") false (.mk (.fixed "Base") .classCtor false [] body) members)
  let block (body : List Stmt) := ClassMember.staticBlock (.mk (.fixed "") .arrow false [] body)
  let seen := const "seen" (.var "calls")
  let each (body : Stmt) := Stmt.forOf .const (.name "item") (.arr [.num 1, .num 2, .num 3]) body
  let saveItem := Stmt.expr (.assign (.var "calls") (.var "item"))
  let chars := Stmt.forOf .const (.name "item") (.str "𝄞x") (.block [saveItem, .brk])
  check "string loop beside literal" .swap [counter, chars, label]
  check "string loop writes cell" .keep [counter, chars, seen]
  unless (← lastSummary [counter, .block [chars,
      .ite (.binary .strictEq (.var "calls") (.str "𝄞")) (.block []) (.throw .undef)]])
      matches some (some false) do
    throw (IO.userError "string cursor split a code point")
  check "for-of and independent literal" .swap [counter, each saveItem, label]
  check "for-of writes a captured cell" .keep [counter, each saveItem, seen]
  check "for-of closes on a caught throw" .keep
    [counter, .tryCatch (each (.block [saveItem, .throw .undef])) none (.block []), seen]
  check "for-of refuses unknown body call" .opaque [each (.expr (host)), label]
  let skip := Stmt.ite (.binary .strictEq (.var "item") (.num 1)) .cont (.block [])
  unless (← lastSummary [counter, .block [each (.block [skip, saveItem, .brk]),
      .ite (.binary .strictEq (.var "calls") (.num 2)) (.block []) (.throw .undef)]]) matches some (some false) do
    throw (IO.userError "continue must advance and break must stop the loop")
  let head := BindingPattern.array [some (.defaultValue (.name "x") (.num 3))] (some (.name "tail"))
  check "for-of binding default and rest" .keep
    [counter, .forOf .const head (.arr [.arr [.undef, .num 4]])
      (.expr (.assign (.var "calls") (.get (.var "tail") (.str "0")))), seen]
  let method (key : Expr) (body : List Stmt) :=
    PropDef.method key (.mk (.fixed "") .method false [] body none)
  let iterator := method (.get (.prim (.globalRef "Symbol") []) (.str "iterator")) [.ret .this]
  let custom (cleanup : List Stmt) := const "cursor" (.obj [iterator,
    method (.str "next") [.ret (.obj [.init (.str "value") (.num 1)])],
    method (.str "return") cleanup])
  let use (body : Stmt) := Stmt.forOf .const (.name "item") (.var "cursor") body
  let closing := custom [assign 1, .ret (.obj [])]
  check "break observes iterator return" .keep [counter, closing, use .brk, seen] (ps := [.ecmascript])
  check "local iterator beside independent literal" .swap [counter, closing, use .brk, label] (ps := [.ecmascript])
  check "return reaching host" .opaque [custom [.expr (host)], use .brk, label] (ps := [.ecmascript])
  let badClose := custom [assign 1, .throw (.num 7)]
  for (body, expected) in [(Stmt.brk, 7.0), (.throw (.num 9), 9.0)] do
    let caught := Stmt.tryCatch (use body) (some "e")
      (.ite (.binary .strictEq (.var "e") (.num expected)) (.block []) (.throw .undef))
    unless (← lastSummary [counter, badClose, .block [caught,
        .ite (.binary .strictEq (.var "calls") (.num 1)) (.block []) (.throw .undef)]] [.ecmascript])
        matches some (some false) do
      throw (IO.userError "return effects and iterator close exception precedence")
  -- An abrupt pattern closes the inner iterator before the enclosing loop.
  let stream (name : Name) (value : Expr) (cleanup : Stmt) := const name (.obj [iterator,
    method (.str "next") [.ret (.obj [.init (.str "value") value])],
    method (.str "return") [cleanup, .ret (.obj [])]])
  let inner := stream "inner" .undef (assign 1)
  let outer := stream "outer" (.var "inner")
    (.expr (.assign (.var "calls") (.binary .add (.var "calls") (.num 1))))
  let abort := const "abort" (arrow [] [.throw (.num 9)])
  let binding := Stmt.forOf .const (.array [some (.defaultValue (.name "x") (call "abort"))] none)
    (.var "outer") .brk
  let target := Stmt.forOf .const (.name "row") (.var "outer")
    (.expr (.assignArray [some (.member (.var "box") (call "abort"))] (.var "row")))
  for loop in [binding, target] do
    let caught := Stmt.tryCatch loop (some "e")
      (.ite (.binary .strictEq (.var "e") (.num 9)) (.block []) (.throw .undef))
    unless (← lastSummary [counter, box, abort, inner, outer, .block [caught,
        .ite (.binary .strictEq (.var "calls") (.num 2)) (.block []) (.throw .undef)]] [.ecmascript])
        matches some (some false) do
      throw (IO.userError "pattern throw must close both iterators in order")
  let turn (test : Expr) (post := false) :=
    Stmt.loop [] test .undef (.block [assign 1, .brk]) post
  check "false loop test skips the write" .swap [counter, turn (.bool false), seen]
  check "true loop test enters the body" .keep [counter, turn (.bool true), seen]
  check "loop test cannot inspect a host value" .opaque [counter, turn (.host (.embedder "external")), seen]
  check "post-test runs its update before the next turn" .keep
    [counter, .loop [] (.binary .lt (.var "calls") (.num 1)) (.assign (.var "calls") (.num 1)) (.block []) true, seen]
  let getter (last : Stmt) := const "source" (.obj [.getter (.str "v")
    (.mk (.fixed "get v") .method false [] [assign 1, last] none)])
  let getV := Stmt.expr (read "source")
  check "read after a mutating getter" .keep [counter, getter (.ret .undef), getV, seen]
  check "read after a caught getter throw" .keep
    [counter, getter (.throw (.num 2)), .tryCatch getV none (.block []), seen]
  check "getter reaching the host" .opaque [counter, getter (.ret (host)), getV, seen]
  let spread (excluded : List Name) := const "copy" (.obj [.spread (.var "source") excluded])
  let unsafeGetter := getter (.ret (host))
  check "excluded getter is skipped" .swap [counter, unsafeGetter, spread ["v"], label]
  check "included getter reaches the host" .opaque [counter, unsafeGetter, spread [], label]
  check "spread getter writes a captured cell" .keep [counter, getter (.ret .undef), spread [], seen]
  let changing := const "source" (.obj [
    .getter (.str "first") (.mk (.fixed "") .method false []
      [.expr (.assign (.member .this (.str "v")) (.num 7)), .ret .undef] none),
    .init (.str "v") (.num 1)])
  unless (← lastSummary [changing, spread [], .ite (.binary .strictEq (read "copy") (.num 7))
      (.block []) (.throw .undef)]) matches some (some false) do
    throw (IO.userError "spread must read the later value after the first getter")
  let define (body : List Stmt) := Expr.prim .defineProperty [.var "box", .str "v",
    .obj [.proto (.obj [.getter (.str "enumerable") (.mk (.fixed "get enumerable") .method false [] body none)]),
      .init (.str "value") (.num 0)]]
  let changed := define [.expr (.assign (.member .this (.str "value")) (.num 7)), .ret (.bool true)]
  unless (← lastSummary [box, .ite (.binary .strictEq (.get changed (.str "v")) (.num 7))
      (.block []) (.throw .undef)]) matches some (some false) do
    throw (IO.userError "inherited getter must change the receiver before the value field is read")
  let lateChange := Expr.prim .defineProperty [.var "box", .str "v", .obj [
    .init (.str "value") (.num 3), .getter (.str "writable") (.mk (.fixed "") .method false []
      [.expr (.assign (.member .this (.str "value")) (.num 7)), .ret (.bool true)] none)]]
  unless (← lastSummary [box, .ite (.binary .strictEq (.get lateChange (.str "v")) (.num 3))
      (.block []) (.throw .undef)]) matches some (some false) do
    throw (IO.userError "the writable getter must not change the value already read")
  check "descriptor getter throws after a write" .keep
    [counter, box, .tryCatch (.expr (define [assign 1, .throw .undef])) none (.block []), seen]
  check "descriptor getter reaching the host" .opaque [box, .expr (define [.ret (host)]), label]
  let defineMany (properties : List PropDef) := Stmt.expr (.call (.var "define") [.var "box", .obj properties])
  let saved := const "define" (.get (.prim (.globalRef "Object") []) (.str "defineProperties"))
  let accessors := defineMany [.init (.str "v") (.obj [
    .init (.str "get") (arrow [] [assign 1, .ret (.num 7)]), .init (.str "set") (arrow ["x"] [assign 1])])]
  check "saved defineProperties installs accessors" .swap [counter, box, saved, accessors, label] (ps := [.ecmascript])
  check "unresolved defineProperties" .opaque [counter, box, saved, accessors, label]
  check "installed getter writes a captured cell" .keep
    [counter, box, saved, accessors, .expr (read "box"), seen] (ps := [.ecmascript])
  check "installed own setter writes a captured cell" .keep [counter, box, saved, accessors, put 2, seen] (ps := [.ecmascript])
  let inheritedRead := const "box" (.obj [.proto (.obj [.getter (.str "v")
    (.mk (.fixed "get v") .method false [] [assign 1, .ret (.get .this (.str "own"))] none)]),
    .init (.str "own") (.num 7)])
  unless (← lastSummary [counter, inheritedRead, .ite (.binary .strictEq (read "box") (.num 7))
      (.block []) (.throw .undef)]) matches some (some false) do
    throw (IO.userError "inherited getter must see the receiver's own property")
  check "inherited getter writes a captured cell" .keep [counter, inheritedRead, .expr (read "box"), seen]
  let setV (body : List Stmt) := PropDef.setter (.str "v") (.mk (.fixed "set v") .method false ["x"] body none)
  let setter (body : List Stmt) := const "box" (.obj [.proto (.obj [setV body]), .init (.str "own") (.num 0)])
  let capture := Stmt.expr (.assign (.var "calls") (.var "x"))
  let store := [capture, Stmt.expr (.assign (.member .this (.str "own")) (.var "x")), Stmt.ret (.num 99)]
  let localSetter := setter store
  check "inherited setter beside a literal" .swap [counter, localSetter, put 2, label]
  check "inherited setter writes a captured cell" .keep [counter, localSetter, put 2, seen]
  check "inherited setter writes its receiver" .keep
    [counter, localSetter, put 2, const "seen" (.get (.var "box") (.str "own"))]
  let expect (e v : Expr) := Stmt.ite (.binary .strictEq e v) (.block []) (.throw .undef)
  unless (← lastSummary [counter, localSetter, .block [
      expect (.assign (.member (.var "box") (.str "v")) (.num 2)) (.num 2),
      expect (.get (.var "box") (.str "own")) (.num 2), expect (.var "calls") (.num 2),
      expect (read "box") .undef, put 3, expect (.var "calls") (.num 3)]]) matches some (some false) do
    throw (IO.userError "assignment must return the RHS and leave the inherited setter visible")
  check "inherited setter writes before throwing" .keep
    [counter, setter [capture, .throw (.num 7)], .tryCatch (put 2) none (.block []), seen]
  unless (← lastSummary [counter, inheritedRead, put 2]) matches some (some true) do
    throw (IO.userError "inherited getter-only assignment must throw")
  let getV := PropDef.getter (.str "v") (.mk (.fixed "get v") .method false [] [.throw .undef] none)
  let ownSetter := const "box" (.obj [getV, setV store, .init (.str "own") (.num 0)])
  check "own setter beside a literal" .swap [counter, ownSetter, put 2, label]
  check "own setter writes its receiver" .keep
    [counter, ownSetter, put 2, const "seen" (.get (.var "box") (.str "own"))]
  unless (← lastSummary [counter, ownSetter, .block [
      expect (.assign (.member (.var "box") (.str "v")) (.num 2)) (.num 2),
      expect (.get (.var "box") (.str "own")) (.num 2), put 3, expect (.var "calls") (.num 3)]])
      matches some (some false) do
    throw (IO.userError "own assignment must skip the getter, return the RHS and preserve the setter")
  let throwingSetter := const "box" (.obj [setV [capture, .throw (.num 7)]])
  unless (← lastSummary [counter, throwingSetter, put 2]) matches some (some true) do
    throw (IO.userError "own setter throw must propagate")
  check "own setter writes before throwing" .keep
    [counter, throwingSetter, .tryCatch (put 2) none (.block []), seen]
  let shadow := const "box" (.obj [.proto (.obj [setV store]), getV])
  unless (← lastSummary [counter, shadow, put 2]) matches some (some true) do
    throw (IO.userError "own getter must block the inherited setter")
  check "own setter reaching the host" .opaque [const "box" (.obj [setV [.expr (host)]]), put 2, label]
  let parent := const "parent" (record 1)
  let receiver := const "box" (.obj [.proto (.var "parent")])
  check "shadowing leaves the prototype value alone" .swap
    [parent, receiver, put 2, const "seen" (read "parent")]
  check "shadowing changes reads through aliases" .keep
    [parent, receiver, const "alias" (.var "box"), put 2, const "seen" (read "alias")]
  unless (← lastSummary [parent, receiver, .block [put 2, expect (read "box") (.num 2),
      expect (read "parent") (.num 1), .expr (.delete (.var "box") (.str "v")),
      expect (read "box") (.num 1)]]) matches some (some false) do
    throw (IO.userError "deleting the shadow must reveal the original prototype value")
  let numeric := PropDef.setter (.str "0") (.mk (.fixed "set 0") .method false ["x"] store none)
  let writeIndex := Expr.assign (.member (.var "box") (.str "0")) (.num 2)
  for (kind, prop) in [("own", numeric), ("inherited", PropDef.proto (.obj [numeric]))] do
    let receiver := const "box" (.obj [prop, .init (.str "own") (.num 0)])
    check s!"{kind} numeric setter writes a captured cell" .keep [counter, receiver, .expr writeIndex, seen]
    unless (← lastSummary [counter, receiver, .block [expect writeIndex (.num 2),
        expect (.get (.var "box") (.str "own")) (.num 2), expect (.var "calls") (.num 2)]])
        matches some (some false) do
      throw (IO.userError s!"{kind} numeric setter must receive the original receiver and RHS")
  check "fresh numeric property" .swap [box, .expr writeIndex, label]
  let numericWrite := Stmt.expr (.assign (.member (.var "box") (.num 0)) (.num 3))
  let first := Expr.get (.var "box") (.str "0")
  check "number and string address the same property" .keep [box, numericWrite, const "seen" first]
  unless (← lastSummary [box, .block [numericWrite, expect first (.num 3),
      .expr (.assign (.member (.var "box") (.str "-0")) (.num 4)), expect first (.num 3),
      expect (.get (.var "box") (.str "-0")) (.num 4)]]) matches some (some false) do
    throw (IO.userError "ordinary numeric keys must preserve spelling and numeric conversion")
  let arrayBox := const "box" (.arr [.num 1])
  let length := Expr.get (.var "box") (.str "length")
  let grow := Stmt.expr (.assign (.member (.var "box") (.num 3)) (.num 7))
  check "sparse write changes length" .keep [arrayBox, grow, const "size" length]
  unless (← lastSummary [arrayBox, .block [numericWrite, expect first (.num 3), grow,
      expect length (.num 4), expect (.get (.var "box") (.str "3")) (.num 7),
      expect (.get (.var "box") (.str "1")) .undef,
      .expr (.assign (.member (.var "box") (.num 1)) (.num 5)),
      expect (.get (.var "box") (.str "1")) (.num 5), expect length (.num 4)]]) matches some (some false) do
    throw (IO.userError "indexed writes must update elements, grow sparsely and preserve length when filling holes")
  check "explicit array length remains unsupported" .opaque
    [arrayBox, .expr (.assign (.member (.var "box") (.str "length")) (.num 0)), label]
  let prevent := Stmt.expr (.callMethod (.prim (.globalRef "Object") []) (.str "preventExtensions") [.var "box"])
  for (kind, receiver) in [("own", ownSetter), ("inherited", localSetter)] do
    check s!"non-extensible receiver: {kind} setter writes a captured cell" .keep
      [counter, receiver, prevent, put 2, seen] (ps := [.ecmascript])
    unless (← lastSummary [counter, receiver, prevent, .block [put 2,
        expect (.get (.var "box") (.str "own")) (.num 2), expect (.var "calls") (.num 2)]] [.ecmascript])
        matches some (some false) do
      throw (IO.userError s!"{kind} setter must update the non-extensible receiver")
  check "inherited setter writes before throwing on a non-extensible receiver" .keep
    [counter, setter [capture, .throw (.num 7)], prevent, .tryCatch (put 2) none (.block []), seen] (ps := [.ecmascript])
  let empty := const "box" (.obj [.proto (.obj [])])
  let readOnly := Stmt.expr (.prim .defineProperty [.var "parent", .str "v",
    .obj [.init (.str "writable") (.bool false)]])
  for (kind, prefixStmts) in [("non-extensible", [empty, prevent]),
      ("non-extensible shadow", [parent, receiver, prevent]),
      ("closed getter", [counter, inheritedRead, prevent]),
      ("own read-only", [parent, readOnly, const "box" (.var "parent")]),
      ("inherited read-only", [parent, readOnly, receiver])] do
    unless (← lastSummary (prefixStmts ++ [put 2]) [.ecmascript]) matches some (some true) do
      throw (IO.userError s!"{kind} assignment must throw")
  let rhs := Stmt.expr (.assign (.member (.var "box") (.str "v")) (.assign (.var "calls") (.num 2)))
  let caught := Stmt.tryCatch rhs none (.block [])
  check "read-only rejection keeps RHS effects" .keep
    [counter, parent, readOnly, receiver, caught, seen] (ps := [.ecmascript])
  unless (← lastSummary [counter, parent, readOnly, receiver, .block [caught,
      expect (read "box") (.num 1), expect (.var "calls") (.num 2)]] [.ecmascript]) matches some (some false) do
    throw (IO.userError "catch must see the RHS write without a new own property")
  check "fresh write after prototype miss" .swap [const "box" (.obj [.proto (.obj [])]), put 2, label]
  let inherited := const "box" (.obj [.proto (.obj [.setter (.str "v")
    (.mk (.fixed "set v") .method false ["x"] [.expr (host)] none)])])
  let data := PropDef.init (.str "v") (.obj [.init (.str "value") (.num 3)])
  check "primitive definition bypasses inherited setter" .swap
    [inherited, .expr (.prim .defineProperties [.var "box", .obj [data]]), label]
  check "definition bypasses inherited setter" .swap [inherited, saved, defineMany [data], label] (ps := [.ecmascript])
  check "assignment can reach inherited setter" .opaque [inherited, put 2, label]
  -- A non-enumerable value would fail descriptor conversion if read.
  let hidden := Expr.prim .defineProperty [.obj [], .str "hidden", .obj [.init (.str "value") (.num 0)]]
  check "skip non-enumerable descriptor" .swap
    [box, .expr (.prim .defineProperties [.var "box", hidden]), label]
  let removeLater := PropDef.getter (.str "first") (.mk (.fixed "") .method false []
    [.expr (.delete .this (.str "later")), .ret (.obj [])] none)
  check "earlier getter deletes a snapshotted key" .swap
    [box, saved, defineMany [removeLater, .init (.str "later") (.num 0)], label] (ps := [.ecmascript])
  check "present invalid descriptor" .opaque
    [box, saved, defineMany [.init (.str "later") (.num 0)], label] (ps := [.ecmascript])
  let late := defineMany [data, .getter (.str "later") (.mk (.fixed "") .method false []
    [assign 1, .throw .undef] none)]
  check "later conversion throws before definitions" .keep
    [counter, box, saved, .tryCatch late none (.block []), seen] (ps := [.ecmascript])
  check "late conversion reaches host" .opaque [box, saved, defineMany [data,
    .getter (.str "later") (.mk (.fixed "") .method false [] [.ret (host)] none)], label] (ps := [.ecmascript])
  let twoWrites := defineMany [.init (.str "first") (.obj []),
    .init (.str "v") (.obj [.init (.str "value") (.num 4)])]
  check "two definitions on a configurable target" .swap [box, saved, twoWrites, label] (ps := [.ecmascript])
  check "second definition rejects after the first write" .opaque
    [const "box" (.obj []), saved, defineMany [data], twoWrites, label] (ps := [.ecmascript])
  let makeInstance (name : Name) := const "instance" (.new (.var name) [])
  check "static block" .swap [counter, base [block [assign 1]], label]
  check "static block writes a captured binding" .keep [counter, base [block [assign 1]], seen]
  check "local class" .swap [base [], makeInstance "Base", label]
  let derived (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func) := none) :=
    const "Child" (.derived (.fixed "Child") false (.var "Base") members ctor)
  let field (init : Expr) := ClassMember.field false (.str "v") init
  let access (name : Name) := const "value" (.get (.new (.var name) []) (.str "v"))
  let write := Expr.assign (.var "calls") (.num 1)
  check "local constructor writes" .keep [counter, base [] [assign 1], makeInstance "Base", seen]
  check "instance field precedes constructor" .swap [base [field (.num 0)]
    [.expr (.assign (.member .this (.str "v")) (.num 1))], access "Base", label]
  check "instance field reads a captured binding" .keep [counter, base [field (.var "calls")], makeInstance "Base", assign 1]
  check "static block constructs" .swap [base [field (.num 1)], derived [block [.expr (.new (.var "Base") [])]], label]
  check "static block reaches host" .opaque [base [block [.expr (host)]], label]
  check "implicit super" .swap [base [field (.num 1)], derived [], access "Child", label]
  check "parent writes" .keep [counter, base [] [assign 1], derived [], makeInstance "Child", seen]
  check "derived field writes" .keep [counter, base [], derived [field write], makeInstance "Child", seen]
  check "derived fields on replacement receiver" .keep [box, base [] [.ret (.var "box")],
    derived [field (.num 2)], makeInstance "Child", const "picked" (read "box")]
  let childBody (ss : List Stmt) := Func.mk (.fixed "Child") .classCtor false [] ss
  let child := derived [field (.num 1)] (some ([], .explicit [write], childBody [.ret .this]))
  check "explicit super then fields" .swap [counter, base [], child, access "Child", label]
  check "super argument writes" .keep [counter, base [], child, makeInstance "Child", seen]
  check "derived primitive return" .opaque [base [], derived [] (some ([], .explicit [], childBody [.ret (.num 1)])),
    makeInstance "Child", label]
  check "super forwards the new target" .swap [base [] [.ret (.var newTargetName)],
    derived [.field true (.str "v") (.num 1)], access "Child", label]
  let choose := derived [] (some ([.decl .let_ "arm" (.bool true)],
    .conditional "arm" (.explicit []) (.explicit [host]), childBody []))
  check "only chosen super arguments run" .swap [base [], choose, makeInstance "Child", label]
  let throwing ← lastSummary [base [] [.throw (.num 1)], derived [], makeInstance "Child"]
  unless throwing matches some (some true) do throw (IO.userError "expected a throw from the parent constructor")
  check "field reaches host" .opaque [base [field (host)], makeInstance "Base", label]
  check "completed reads" .swap [start, box, .expr (.var "box"), .expr (.var "box")]
  -- The two footprints meet, but both orders leave the same state.
  check "two writes of one value" .swap [start, counter, assign 1, assign 1]
  check "two calls that write one value" .swap [start, counter, count, const "a" (call "count"), const "b" (call "count")]
  check "overwritten value" .swap [start, counter, assign 1, assign 2, assign 1] (window := 3)
  check "three allocations" .swap [start, box, const "other" (record 2), label] (window := 3)
  -- The two orders end differently.
  check "two writes of one binding" .keep [start, counter, assign 1, assign 2]
  check "two writes of one property" .keep [start, box, put 2, put 3]
  check "property read by its neighbor" .keep [start, box, put 2, const "seen" (read "box")]
  check "property of an object handed to the host" .keep [box, const "start" (host [.var "box"]), put 2, label]
  check "last value differs" .keep [start, counter, assign 1, assign 2, assign 3] (window := 3)
  -- Reading an uninitialized binding throws an error object of the realm.
  check "binding read by its neighbor" .opaque [start, const "a" (.num 1), const "b" (.var "a")]
  check "write captured by a call" .keep [start, counter, count, const "a" (call "count"),
    const "seen" (.var "calls")]
  -- The host may keep and change what it can reach.
  check "object handed to the host" .keep [box, const "start" (host [.var "box"]), const "picked" (read "box"), label]
  check "closure handed to the host" .keep [counter,
    const "start" (host [arrow [] [assign 1]]), const "seen" (.var "calls"), label]
  -- The reply is unknown, so the binding that holds it stays uninitialized here.
  check "reply of the host" .opaque [start, const "seen" (.var "start"), label]
  -- A second host call can reach only what the statements so far have exposed.
  let again (args : List Expr := []) := const "again" (host args)
  let picked := const "picked" (read "box")
  let slot := Stmt.decl .let_ "slot" (.num 0)
  let open_ := const "start" (host [arrow [] [.expr (.assign (.var "slot") (.num 1)), .ret (.var "slot")]])
  let store (x : Name) := Stmt.expr (.assign (.var "slot") (.var x))
  check "object private to two host calls" .swap [start, box, again, picked, label]
  check "function private to two host calls" .swap [start, twice, again, const "a" (call "twice" [.num 2]), label]
  check "object handed to the second host call" .keep [start, box, again [.var "box"], picked, label]
  check "object captured by the second host call" .keep [start, box, again [arrow [] [.ret (.var "box")]], picked, label]
  check "object stored within reach of the host" .keep [box, slot, open_, store "box", again, picked, label]
  check "object beside a stored one" .swap [box, slot, open_, const "other" (record 2), store "other", again, picked, label]
  check "object reached through a stored one" .keep
    [box, slot, open_, const "outer" (.obj [.init (.str "inner") (.var "box")]), store "outer", again, picked, label]
  check "object beside an unknown value" .swap
    [box, slot, open_, const "copy" (.var "slot"), again [arrow [] [.ret (.var "copy")]], picked, label]
  -- `typeof` reads its operand, and an object to see whether it is callable.
  let typeOf (e : Expr) := const "kind" (.unary .typeof e)
  check "typeof a primitive" .swap [start, counter, typeOf (.var "calls"), label]
  check "typeof an object" .swap [start, box, typeOf (.var "box"), label]
  check "typeof a function" .swap [start, twice, typeOf (.var "twice"), label]
  check "typeof a computed value" .swap [start, box, typeOf (.seq (.num 1) (.var "box")), label]
  check "typeof an undeclared name" .swap [start, typeOf (.var "missing"), label]
  check "typeof an uninitialized binding" .opaque [start, typeOf (.var "later"), const "later" (.num 1)]
  check "typeof an object the host received" .keep [box, const "start" (host [.var "box"]), typeOf (.var "box"), label]
  check "typeof a value the host wrote" .opaque [counter,
    const "start" (host [arrow [] [assign 1]]), const "copy" (.var "calls"), typeOf (.var "copy"), label]
  check "typeof a reassigned binding" .keep [start, counter, typeOf (.var "calls"), .expr (.assign (.var "calls") (.str "none"))]
  -- An update reads and writes one reference.
  let update (t : Target) (inc := true) (pre := false) := Expr.update t inc pre
  let field_ := Target.member (.var "box") (.str "v")
  for (name, e) in [("postfix increment", update (.var "calls")), ("prefix decrement", update (.var "calls") false true),
      ("property increment", update field_), ("prefix property increment", update field_ true true)] do
    check name .swap [start, counter, box, const "seen" e, label]
    check s!"two of {name}" .keep [start, counter, box, const "seen" e, const "again" e]
  check "bigint increment" .swap [start, .decl .let_ "big" (.prim (.bigint 7) []), const "seen" (update (.var "big")), label]
  check "increment of a string" .swap [start, .decl .let_ "text" (.str "7"), const "seen" (update (.var "text")), label]
  check "increment beside a read" .keep [start, counter, .expr (update (.var "calls")), const "seen" (.var "calls")]
  check "increment of an object" .opaque [start, box, .decl .let_ "held" (.var "box"), const "seen" (update (.var "held")), label]
  check "increment of a const" .opaque [start, twice, const "one" (.num 1), const "seen" (update (.var "one")), label]
  check "increment of a value the host wrote" .keep [counter,
    const "start" (host [arrow [] [assign 1]]), const "seen" (update (.var "calls")), label]
  -- Neither statement may be the host call, since it can throw or stop.
  check "across the host call" .opaque [start, label]
  check "two host calls" .opaque [start, const "again" (host)]
  -- A throw stops the second statement of either order.
  check "throwing neighbor" .keep [start, .throw (.num 1), label]
  let fail := const "fail" (arrow [] [.throw (.num 1)])
  let writeArray := const "result" (.assignArray [none, some (.var "calls")] (.arr [.num 1, .num 2]))
  check "array assignment" .swap [counter, writeArray, label]
  check "array assignment changes a following read" .keep [counter, writeArray, const "picked" (.var "calls")]
  check "empty assignment closes" .swap [.expr (.assignArray [] (.arr [])), label]
  check "array assignment after exhaustion" .swap [box, .expr (.assignArray [some field_] (.arr [])), label]
  let badKey := Target.member (.var "box") (call "fail")
  unless (← lastSummary [box, fail, .expr (.assignArray [some badKey] (.arr [.num 1]))]) matches some (some true) do
    throw (IO.userError "expected a target throw to propagate through iterator close")
  let abrupt := BindingPattern.defaultValue (.name "value") (call "fail")
  let interrupted := Stmt.bind .const (.array [some abrupt] none) (.arr [.undef, .num 2])
  unless (← lastSummary [fail, interrupted]) matches some (some true) do
    throw (IO.userError "expected the throwing default to propagate through iterator close")
  -- Although nullish destructuring would throw without reading memory, the
  -- checker declines it. The same empty pattern accepts a non-nullish value.
  let destructure := fun v => Stmt.bind .const (.object []) v
  unless (← lastSummary [destructure (.num 1)]) matches some (some false) do
    throw (IO.userError "expected the empty object pattern to accept a number")
  unless (← lastSummary [destructure .null]) matches some none do
    throw (IO.userError "summarized nullish object destructuring")
  let recover := Stmt.tryCatch (.tryFinally (.throw .undef) (.throw (.num 2))) (some "e")
    (.ite (.binary .strictEq (.var "e") (.num 2)) (.expr .undef) (.throw .undef))
  unless (← lastSummary [recover]) matches some (some false) do
    throw (IO.userError "expected the catch parameter to receive the finalizer's throw")
  let threw ← lastSummary [box, .throw (read "box")]
  unless threw matches some (some true) do throw (IO.userError "expected a summary that throws")
  let opaqueCall ← lastSummary [start]
  unless opaqueCall matches some none do throw (IO.userError "summarized a host call")
  -- The host can write a hoisted binding, but not uninitialize it. A copy of its
  -- unknown value only passes the value on.
  let shared := Stmt.decl .var "shared" (.num 1)
  let other := Stmt.decl .var "other" (.num 2)
  let leak := const "start" (host [arrow [] [.expr (.assign (.var "shared") (.num 3)),
    .expr (.assign (.var "other") (.num 4))]])
  let after (rows : List Stmt) := [shared, other, leak] ++ rows
  let field (x : Name) : PropDef := .init (.str "v") (.var x)
  let copy := const "copy" (.var "shared")
  for (name, peer) in [("literal", label), ("another copy", const "peer" (.var "shared")),
      ("record", const "peer" (.obj [field "shared", .init (.str "v") (.var "other")])),
      ("array", const "peer" (.arr [.var "shared", .num 1, .var "other"])),
      ("sparse array", const "peer" (.prim (.sparseArray [1]) [.var "shared", .undef, .var "other"])),
      ("write", .expr (.assign (.var "other") (.var "shared")))] do
    check s!"unknown value beside a {name}" .swap (after [copy, peer])
    check s!"{name} beside an unknown value" .swap (after [peer, copy])
  check "chained copies" .swap (after [copy, const "again" (.var "copy"), label])
  check "stored in a record" .swap (after [const "kept" (.obj [field "shared"]), const "again" (read "kept"), label])
  check "two copies overwritten" .swap (after [.expr (.assign (.var "other") (.var "shared")),
    .expr (.assign (.var "other") (.var "shared"))])
  check "call that copies" .swap (after [const "f" (arrow [] [
    .expr (.assign (.var "other") (.var "shared"))]), const "done" (call "f"), label])
  check "two hundred fields" .swap (after [const "many" (.obj ((List.range 200).map fun i =>
    .init (.str s!"key{i}") (.var "shared"))), label])
  check "two thousand elements" .swap (after [const "many" (.arr (List.replicate 2000 (.var "shared"))), label])
  -- The binding is written between, or the copy it reads has not run.
  check "source overwritten" .keep (after [copy, .expr (.assign (.var "shared") (.num 5))])
  check "source overwritten by an unknown value" .keep (after [copy, .expr (.assign (.var "shared") (.var "other"))])
  check "different unknown values" .keep (after [.expr (.assign (.var "other") (.var "shared")),
    .expr (.assign (.var "shared") (.var "other"))])
  check "copy of its neighbor" .opaque (after [copy, const "again" (.var "copy")])
  check "uninitialized source" .opaque [start, copy, const "shared" (.num 1)]
  check "source the host call initializes" .opaque [start, const "seen" (.obj [field "start"]), label]
  -- A const established before an opaque row was not initialized at the link.
  check "const within reach of the host" .keep [const "note" (.num 1),
    const "start" (host [arrow [] [.ret (.var "note")]]), const "seen" (.var "note"), label]
  -- These rows look at the unknown value.
  for (name, look, stale) in [("branch", Expr.cond (.var "shared") (.num 1) (.num 2), Verdict.keep), ("call", call "shared", .opaque),
      ("operator", .binary .add (.var "shared") (.num 1), .keep), ("negation", .unary .not (.var "shared"), .keep),
      ("property", read "shared", .opaque), ("argument", .call (arrow ["x"] [.ret (.num 1)]) [.var "shared"], .keep)] do
    check s!"{name} on an unknown value" stale (after [const "seen" look, label])
    check s!"{name} on a copied value" .opaque (after [copy, const "seen" (match look with
      | .call f _ => .call f [.var "copy"]
      | .cond _ a b => .cond (.var "copy") a b
      | .binary op _ b => .binary op (.var "copy") b
      | .unary op _ => .unary op (.var "copy")
      | .get _ k => .get (.var "copy") k
      | e => e), label])
  -- The unknown value may be the object that the other row changes.
  check "unknown pointer to a changed object" .opaque [box, shared, const "start" (host [arrow [] [
    .expr (.assign (.var "shared") (.var "box"))]]), put 2, const "seen" (read "shared")]
  check "pointer to a moved allocation" .keep (after [.expr (.assign (.var "shared") (.obj [])), copy])
  check "pointers to two allocations" .keep (after [.expr (.assign (.var "shared") (.obj [])),
    .expr (.assign (.var "shared") (.obj []))])
  -- A promised answer counts only while the host is still in its first state.
  let min := HostRef.property (.intrinsic .«%Math%») "min"
  let promises := [HostPromise.ecmascript, .importMetaAbsent "env"]
  let answers (ps : List HostPromise) (before : List Stmt) (needs : List Footprint.Point) := do
    let (ready, units) ← linkUnits before
    let k := (Footprint.Known.start ps ready).extend units
    return if k.covers needs then some (k.uses needs) else none
  let native := Footprint.Point.answer (.read min (.identity (.intrinsic .«%Math.min%»)))
  let env := Footprint.Point.answer (.read (.importMeta "env") .undef)
  for (name, ps, before, needs, expected) in [
      ("no promise", [], [box], [native], none),
      ("promised answers", promises, [box], [native, env], some true),
      ("no answer needed", promises, [box], [], some false),
      ("another answer", promises, [box], [.answer (.read min .undef)], none),
      ("after a local call", promises, [count, counter, const "a" (call "count")], [native], some true),
      ("after a host call", promises, [start], [native], none),
      ("after a host call without promises", promises, [start], [], some false)] do
    let got ← answers ps before needs
    unless got == expected do throw (IO.userError s!"{name}: {repr got} instead of {repr expected}")
  -- GetValue on a promised global and [[Get]] on the object it names.
  let global (x : String) := Expr.prim (.globalRef x) []
  let savedArray := const "savedArray" (global "Array")
  let replaceArray := Stmt.expr (.assign (.member (.host (.embedder "globalThis")) (.str "Array")) (.num 12345))
  let freshArray := const "freshArray" (global "Array")
  check "a saved constructor starts with the promised value" .swap [savedArray, label] (ps := promises)
  check "a fresh read cannot move ahead of replacement" .opaque [savedArray, replaceArray, freshArray] (ps := promises)
  check "replacement does not prevent independent local moves" .swap
    [savedArray, replaceArray, const "independent" (.num 7), label] (ps := promises)
  let member (x k : String) := Expr.get (global x) (.str k)
  let native := member "Math" "min"
  for (name, look) in [("global", global "Math"), ("constant", member "Math" "PI"), ("method", native),
      ("constructor", member "Array" "isArray"), ("prototype", member "Object" "prototype"),
      ("well-known symbol", member "Symbol" "iterator"), ("local call", .call (arrow [] [.ret native]) [])] do
    check s!"promised {name}" .swap [const "seen" look, label] (ps := promises)
    check s!"{name} without the promise" .opaque [const "seen" look, label]
    check s!"{name} after a host call" .opaque [start, const "seen" look, label] (ps := promises)
  -- `typeof` of a global that the host does not have.
  let kind := const "kind" (.prim (.globalTypeof "process") [])
  let absent := [HostPromise.typeofUndefined "process"]
  check "typeof of an absent global" .swap [kind, label] (ps := absent)
  check "typeof of an unknown global" .opaque [kind, label] (ps := [HostPromise.typeofUndefined "other"])
  for (name, answered, ps) in [("Math", true, promises), ("Symbol", true, promises), ("document", false, promises),
      ("document", true, HostPromise.windowStartup :: promises), ("fetch", true, HostPromise.windowStartup :: promises)] do
    check s!"typeof {name}" (if answered then .swap else .opaque) [const "kind" (.prim (.globalTypeof name) []), label]
      (ps := ps)
  check "typeof of an absent global after a host call" .opaque [start, kind, label] (ps := absent)
  let fallback (x : Expr) := const "chosen" (.logical .or x (host []))
  for (owner, key) in [("Object", "hasOwn"), ("Array", "isArray")] do
    let choose := fallback (member owner key)
    check s!"{owner}.{key} skips fallback" .swap [choose, label] (ps := [.ecmascript])
    check s!"{owner}.{key} without a promise" .opaque [choose, label]
    check s!"{owner}.{key} after host effects" .opaque [start, choose, label] (ps := [.ecmascript])
    let write := Stmt.expr (.assign (.member (global owner) (.str key)) (.bool false))
    check s!"{owner}.{key} after overwrite" .opaque [write, choose, label] (ps := [.ecmascript])
    let both := const "both" (.logical .and (member owner key) (host []))
    check s!"{owner}.{key} evaluates right operand of &&" .opaque [both, label] (ps := [.ecmascript])
  check "opaque host function" .opaque [fallback (.host (.embedder "external")), label]
  check "HTMLDDA" .opaque [fallback (.host (.embedder "document.all")), label]
  let realm := const "realm" (global "Math")
  check "promised read through an alias" .swap [realm, const "seen" (.get (.var "realm") (.str "min")), label]
    (ps := promises)
  check "unlisted member" .opaque [const "seen" (member "Math" "unlisted"), label] (ps := promises)
  check "constant without a promise" .swap [const "seen" (.get (.host (.intrinsic .«%Math%»)) (.str "PI")), label]
  -- [[Call]] on an intrinsic that the evaluator answers itself.
  let members := promises ++ [.observations "more-members" { refs := [
    (.property IntrinsicName.symbol "keyFor", .identity IntrinsicName.symbolKeyFor),
    (.property IntrinsicName.object "freeze", .identity Object.freezeHandle)] }]
  let invoke (x k : String) (args : List Expr) := Expr.callMethod (global x) (.str k) args
  let tag := invoke "Symbol" "for" [.str "node"]
  for (name, look) in [("registry", tag), ("registry key", invoke "Symbol" "keyFor" [tag]),
      ("fresh symbol", .call (global "Symbol") [.str "note"]), ("symbol without a description", .call (global "Symbol") []),
      ("conversion", .call (global "String") [.num 1]), ("array length", .call (global "Array") [.num 3]),
      ("array elements", .call (global "Array") [.num 1, .num 2]), ("array test", invoke "Array" "isArray" [.arr []]),
      ("array test of a number", invoke "Array" "isArray" [.num 1]),
      ("expression", .call (global "RegExp") [.str "a+", .str "g"]),
      ("null prototype", invoke "Object" "create" [.null]), ("own prototype", invoke "Object" "create" [.obj []]),
      ("frozen record", invoke "Object" "freeze" [record 1]), ("frozen number", invoke "Object" "freeze" [.num 1]),
      ("sealed record", invoke "Object" "seal" [record 1]), ("frozen test", invoke "Object" "isFrozen" [record 1]),
      ("extensible test", invoke "Object" "isExtensible" [record 1]),
      ("closed record", invoke "Object" "preventExtensions" [record 1]),
      ("local call", .call (arrow [] [.ret tag]) [])] do
    check s!"called {name}" .swap [const "seen" look, label] (ps := members)
    check s!"called {name} without the promise" .opaque [const "seen" look, label]
    check s!"called {name} after a host call" .opaque [start, const "seen" look, label] (ps := members)
  check "call through an alias" .swap [const "make" (member "Symbol" "for"), const "seen" (call "make" [.str "node"]), label]
    (ps := members)
  check "two fresh symbols" .swap [const "a" (.call (global "Symbol") []), const "b" (.call (global "Symbol") [])]
    (ps := members)
  let freeze := const "done" (invoke "Object" "freeze" [.var "box"])
  check "freezing beside a write" .keep [box, const "unused" (.num 1), freeze, put 2] (ps := members)
  check "freezing beside a read" .keep [box, freeze, const "seen" (invoke "Object" "isFrozen" [.var "box"])]
    (ps := members)
  -- These conversions run program code, throw an error object of the members or ask the host.
  for (name, look) in [("object key", invoke "Symbol" "for" [.obj []]), ("invalid length", .call (global "Array") [.num (-1)]),
      ("frozen intrinsic", invoke "Object" "freeze" [global "Math"]), ("array test of an intrinsic", invoke "Array" "isArray" [global "Math"]),
      ("frozen prototype", invoke "Object" "freeze" [member "Object" "prototype"]),
      ("primitive prototype", invoke "Object" "create" [.num 1]), ("random number", invoke "Math" "random" [])] do
    check s!"refused {name}" .opaque [const "seen" look, label] (ps := members)
  -- [[Construct]] on an intrinsic that the evaluator answers itself.
  let make (x : String) (args : List Expr := []) := Expr.new (global x) args
  for (name, look) in [("map", make "Map"), ("set", make "Set"), ("weak map", make "WeakMap"), ("weak set", make "WeakSet"),
      ("map of nothing", make "Map" [.undef]), ("set of nothing", make "Set" [.null]), ("array", make "Array" [.num 3]),
      ("expression", make "RegExp" [.str "a+", .str "g"]), ("local result", .call (arrow [] [.ret (make "Map")]) [])] do
    check s!"constructed {name}" .swap [const "seen" look, label] (ps := members)
    check s!"constructed {name} without the promise" .opaque [const "seen" look, label]
    check s!"constructed {name} after a host call" .opaque [start, const "seen" look, label] (ps := members)
  check "constructor through an alias" .swap [const "Kind" (global "Map"), const "seen" (.new (.var "Kind") []), label]
    (ps := members)
  check "two maps" .swap [const "a" (make "Map"), const "b" (make "Map")] (ps := members)
  check "argument writes" .keep [counter, const "seen" (make "Array" [.assign (.var "calls") (.num 1)]),
    const "read" (.var "calls")] (ps := members)
  for (name, arg, expected) in [("negative zero", Expr.num (-0.0), Verdict.swap),
      ("maximum length", .num 4294967295, .swap), ("string element", .str "2", .swap),
      ("fractional length", .num 2.5, .opaque), ("length overflow", .num 4294967296, .opaque)] do
    check s!"Array: {name}" expected [const "seen" (.call (global "Array") [arg]), label] (ps := members)
    check s!"new Array: {name}" expected [const "seen" (make "Array" [arg]), label] (ps := members)
  -- A collection reads its iterable, and the host makes a date.
  for (name, look) in [("set of an array", make "Set" [.arr [.num 1]]), ("map of an array", make "Map" [.arr []]),
      ("invalid length", make "Array" [.num (-1)]), ("date", make "Date"), ("object", make "Object"),
      ("host function", .new (.host (.embedder "external")) []), ("number", .new (.num 1) [])] do
    check s!"refused {name} construction" .opaque [const "seen" look, label] (ps := members)
  -- However the program replaces the method, no later read may use the promise.
  let replace (target : Expr) (key : Expr := .str "min") := Expr.assign (.member target key) (.num 1)
  for (name, write) in [("direct write", [Stmt.expr (replace (global "Math"))]),
      ("write through an alias", [realm, .expr (replace (.var "realm"))]),
      ("computed key", [.expr (replace (global "Math") (.binary .add (.str "m") (.str "in")))]),
      ("write in a local call", [.expr (.call (arrow [] [.expr (replace (global "Math"))]) [])]),
      ("write in a callback", [.expr (host [arrow [] [.expr (replace (global "Math"))]])]),
      ("deletion", [.expr (.delete (global "Math") (.str "min"))])] do
    check s!"read after a {name}" .opaque (write ++ [const "seen" native, label]) (ps := promises)
    check s!"read beside a {name}" .opaque (write ++ [const "seen" native]) (ps := promises)
