module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.SetConstructorFrame
import ModelMachineExpr
import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.SetForEach

public section

open CoreJS

-- Recursive depth cannot be substituted for machine transitions in a
-- PrefixProjection certificate, even for a single constant argument.
example (env : Env) (s : State w) :
    evalArgs 2 env [.str "x"] s = .ok [.str "x"] s ∧
    Machine.run 2 (.args env [.str "x"], []) s = .fuel ∧
    Machine.run 5 (.args env [.str "x"], []) s = .fuel ∧
    Machine.run 6 (.args env [.str "x"], []) s = .ok (.vals [.str "x"]) s :=
  ⟨rfl, rfl, rfl, rfl⟩

-- Await suspends before either the later argument or the constructor runs.
-- Both frames are needed to resume this exact expression.
example (env : Env) (s : State w) (later : Expr) :
    Machine.run 20 (.args env [.prim .awaitValue [.str "x"], later], [.newArgs (.host "%Set%")]) s =
      .ok (.paused (.str "x") [.argHead env false [later], .newArgs (.host "%Set%")]) s := by rfl

example (base : State w) (env : Env) (k : List Machine.Frame)
    (values : ∀ v, Machine.KeepsConfig base (.ret (.val v), k))
    (raised : ∀ err, Machine.KeepsConfig base (.raise err, k)) :
    Machine.KeepsConfig base (.args env [.str "x"], .newArgs (.host "%Set%") :: k) :=
  Machine.setArgs_keeps (Machine.KeepsArgs.cons rfl (Machine.KeepsOperand.string _) Machine.KeepsArgs.nil)
    k values raised

private def newSet (args : List Val) : M World.probe Val :=
  Machine.construct 30 (.host "%Set%") (.host "%Set%") args

private def has (set key : Val) : M World.probe Bool := do
  let method ← getProp (Machine.call 30) set (.str "has")
  return (← Machine.call 30 method set [key]) == .bool true

private def size (set : Val) (expected : Nat) : M World.probe Bool := do
  return (← getProp (Machine.call 30) set (.str "size")) == .num (Float.ofNat expected)

private def scenario : M World.probe (List Bool) := do
  let input ← Machine.construct 30 (.host "%Array%") (.host "%Array%")
    [.str "iframe", .str "embeddable", .str "image"]
  let editor ← newSet [input]
  setProp (Machine.call 30) input (.str "0") (.str "changed")
  let nan := Val.num (0.0 / 0.0)
  let negativeZero := Val.num (Float.ofBits 0x8000000000000000)
  let items ← Machine.construct 30 (.host "%Array%") (.host "%Array%")
    [nan, nan, negativeZero, .num 0, .bool false,
    .str "0", .undef, .null]
  let mixed ← newSet [items]
  let unit := fun n => Val.str (JSString.ofUnits [n])
  let letters ← newSet [.str (JSString.ofUnits (JSString.encode "A😀😀" ++ [0xd800, 65, 0xdc00]))]
  let blank ← newSet [.str ""]
  let empty ← newSet []
  let prototype ← prim (Machine.call 30) .getPrototypeOf [empty]
  let lookalike ← prim (Machine.call 30) .create [prototype]
  let branded ← attempt (has lookalike (.str "image"))
  let badReceiver := match branded with
    | .error (.error .type _) => true
    | _ => false
  let objects ← newSet []
  let key ← prim (Machine.call 30) .create [prototype]
  let twin ← prim (Machine.call 30) .create [prototype]
  let adder ← getProp (Machine.call 30) objects (.str "add")
  let first ← Machine.call 30 adder objects [key]
  let missed ← has objects twin
  setProp (Machine.call 30) key (.str "changed") (.bool true)
  let second ← Machine.call 30 adder objects [key]
  let unchanged ← size objects 1
  let rejected ← attempt (Machine.call 30 adder lookalike [key])
  let badAdd := match rejected with
    | .error (.error .type _) => true
    | _ => false
  let replacement ← getProp (Machine.call 30) objects (.str "has")
  setProp (Machine.call 30) prototype (.str "add") replacement
  let current ← getProp (Machine.call 30) objects (.str "add")
  let replaced ← Machine.call 30 current objects [twin]
  let saved ← Machine.call 30 adder objects [twin]
  let throwing : Obj :=
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "unexpected add lookup")])
        ⟨[], .undef, none⟩ []) }
  let getter ← alloc throwing
  defineOwn (collectionProto .set) (.str "add") { get := some (.obj getter) }
  let nullSet ← newSet [.null]
  let undefinedSet ← newSet [.undef]
  pure [← size blank 0, ← size letters 4, ← has letters (.str "😀"), ← has letters (unit 0xd800),
    ← has letters (unit 0xdc00), !(← has letters (unit 0xd83d)), !(← has letters (unit 0xde00)),
    editor != empty,
    (← prim (Machine.call 30) .getPrototypeOf [editor]) == prototype,
    (← getProp (Machine.call 30) prototype (.str "constructor")) == .host "%Set%",
    ← size editor 3, ← has editor (.str "iframe"), ← has editor (.str "image"),
    !(← has editor (.str "changed")), ← size mixed 6, ← has mixed nan, ← has mixed negativeZero,
    ← has mixed (.num 0), ← has mixed (.bool false), ← has mixed (.str "0"),
    ← has mixed .null, ← has mixed .undef, badReceiver,
    ← size empty 0, ← size nullSet 0, ← size undefinedSet 0,
    first == objects, !missed, second == objects, unchanged, badAdd,
    current == replacement, replaced == .bool false, saved == objects,
    ← has objects key, ← has objects twin, ← size objects 2]

private def setStep (rest : List SetMethods.Pending) (next : SetMethods.Next) :
    Request × List SetMethods.Pending :=
  (next.1, next.2.toList ++ rest)

private def traversalWorld : World where
  σ := List SetMethods.Pending
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive host call", s)
  talk := fun
    | .host "Set.prototype.forEach" receiver args false, s => setStep s (SetMethods.start receiver args)
    | .host "Set.prototype.add" (.handle _) [.host "opaque key"] false, s =>
      (.unknown "the world received an opaque Set.add key", s)
    | .host name _ _ false, s => (.unknown s!"host function {name} is called", s)
    | result, pending :: rest => setStep rest (SetMethods.resume pending result)
    | _, [] => (.unknown "unexpected host result", [])

private def setExpr (args : List Expr) : Expr := .new (.host "%Set%") args

private def add (receiver value : Expr) : Expr := .callMethod receiver (.str "add") [value]

private def forEach (source : Expr) (args : List Expr) : Expr := .callMethod source (.str "forEach") args

private def log (value : Expr) : Stmt := .expr (.prim .log [value])

private def check (condition : Expr) (message : String) : Stmt :=
  .ite condition (.block []) (.throw (.str message))

private def checkTraversal : IO Unit := do
  let values := Expr.var "values"
  let receiver := Expr.var "receiver"
  let inserted := Expr.var "inserted"
  let item := Expr.var "item"
  let duplicate := Expr.var "duplicate"
  let owner := Expr.var "owner"
  let nan := Expr.binary .div (.num 0) (.num 0)
  let negativeZero := Expr.num (Float.ofBits 0x8000000000000000)
  let callback := Expr.func (.mk (.fixed "visit") .normal false ["item", "duplicate", "owner"] [
    check (.binary .strictEq .this receiver) "wrong callback receiver",
    check (.binary .strictEq owner values) "wrong Set argument",
    .ite (.binary .strictEq item item)
      (check (.binary .strictEq duplicate item) "wrong duplicate argument")
      (check (.binary .strictNe duplicate duplicate) "expected duplicate NaN"),
    .ite (.binary .strictEq item (.str "first"))
      (.expr (.callMethod (add owner (.str "during first")) (.str "add") [])) (.block []),
    .ite (.binary .strictEq item (.str "second"))
      (.expr (add (add owner (.str "during second")) (.str "during first"))) (.block []),
    .ite (.binary .strictEq item inserted) (log (.str "inserted")) (log item)])
  let stop := Expr.func (.mk (.fixed "stop") .normal false ["item"] [log item, .throw (.str "callback")])
  let body : List Stmt := [
    .decl .const "values" (setExpr [.arr [.str "first"]]),
    .decl .const "receiver" (.obj []),
    .decl .const "inserted" (.obj []),
    log (.binary .strictEq (add (add (add (add (add values negativeZero) nan) (.str "second")) (.num 0)) nan) values),
    .expr (add (add values inserted) inserted),
    log (forEach values [callback, receiver]),
    log (.get values (.str "size")),
    .tryCatch (.expr (forEach values [stop])) (some "caught") (log (.var "caught")),
    log (forEach (setExpr []) [callback, receiver])]
  match Machine.runProgram traversalWorld [] 1000 (.single body) with
  | .ok _ state => IO.println (String.intercalate "\n" state.out.toList)
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Set traversal did not complete")

private def checkTraversalBoundaries : IO Unit := do
  let state : State traversalWorld := { initialState traversalWorld 1 [] with region := 1 }
  let run (expr : Expr) : Res traversalWorld Val :=
    CoreJS.ModelTest.runValue 100 ⟨[], .undef, none⟩ expr state
  let empty := setExpr []
  let callback := Expr.func (.mk (.fixed "visit") .normal false [] [.ret .undef])
  let other := Expr.obj [.init (.str "forEach") (.get empty (.str "forEach"))]
  for expr in [forEach empty [], forEach empty [.obj []], forEach other [callback]] do
    match run expr with
    | .throw (.error .type _) _ => IO.println "TypeError"
    | _ => throw (IO.userError "Set.forEach accepted an incompatible receiver or callback")
  let deleting := Expr.func (.mk (.fixed "remove") .normal false ["item", "duplicate", "set"]
    [.expr (.callMethod (.var "set") (.str "delete") [.var "item"])])
  let unsupported := [(add empty (.host "opaque key"), UnknownReason.world "the world received an opaque Set.add key"),
    (forEach (setExpr [.arr [.num 1]]) [deleting], .world "host function Set.prototype.delete is called"),
    (forEach empty [.host "opaque callback"], .world "Set.forEach requires a modeled callback")]
  for (expr, expected) in unsupported do
    match run expr with
    | .unknown actual _ =>
      unless actual == expected do throw (IO.userError actual.message)
    | _ => throw (IO.userError "an unmodeled Set operation was accepted")

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok results _ => IO.println (String.intercalate "\n" (results.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Set scenario did not complete")
  let replacedAdd : M World.probe Val := do
    discard (deleteProp (.obj (collectionProto .set)) (.str "add"))
    let array ← Machine.construct 30 (.host "%Array%") (.host "%Array%") [.str "a", .str "b"]
    newSet [array]
  let replacedIterator : M World.probe Val := do
    let array ← Machine.construct 30 (.host "%Array%") (.host "%Array%") [.str "a", .str "b"]
    setProp (Machine.call 30) array (.symbol (.wellKnown .iterator)) .undef
    newSet [array]
  match replacedAdd state, replacedIterator state with
  | .unknown (.model "Set constructor requires the intrinsic Set.prototype.add") _,
    .unknown (.model "expected the intrinsic Array iterator") _ => pure ()
  | _, _ => throw (IO.userError "an overridden add or iterator must stop the constructor")
  -- Keep the original prototype in the *actual* post-constructor heap,
  -- for both allocation and refusal. The frame applies before any host
  -- admission, once the constructor value has been identified.
  let runFramed (s : State World.probe) (guardFails : Bool) : IO Unit := do
    let proto := collectionProto .set
    let some _ := s.objAt proto | throw (IO.userError "missing Set prototype")
    let env : Env := ⟨[], .undef, none⟩
    let es : List Expr := [.arr [.str "a"]]
    let config : Machine.Config := (.args env es, [.newArgs (.host "%Set%")])
    have arg : Machine.KeepsArgs s env es :=
      Machine.KeepsArgs.cons rfl (Machine.KeepsOperand.array
        (Machine.KeepsArgs.cons rfl (Machine.KeepsOperand.string _) Machine.KeepsArgs.nil)) Machine.KeepsArgs.nil
    have frame : (Machine.run 30 config s).Keeps s :=
      Machine.setArgs_keeps arg [] (fun _ n _ h => by cases n <;> first | trivial | exact h)
        (fun _ n _ h => by cases n <;> first | trivial | exact h) 30 s (Extends.refl s)
    match ran : Machine.run 30 config s with
    | .ok (.val (.obj fresh)) t =>
      have preserved : Extends s t := by simpa only [ran, Res.Keeps] using frame
      have _prototype := preserved.objs proto
      if guardFails then throw (IO.userError "accepted replaced adder")
      let some (.set entries) := (t.objAt fresh).map Obj.kind
        | throw (IO.userError "Set did not consume the allocated operand array")
      unless entries == [.prim (.str "a")] && fresh != proto && t.objectCount == s.objectCount + 2 do
        throw (IO.userError "expected the argument array and the Set")
    | .unknown (.model "Set constructor requires the intrinsic Set.prototype.add") t =>
      have preserved : Extends s t := by simpa only [ran, Res.Keeps] using frame
      have _prototype := preserved.objs proto
      unless guardFails && t.objectCount == s.objectCount + 1 do
        throw (IO.userError "adder refusal must retain the operand array")
    | _ => throw (IO.userError "unexpected Set completion")
  runFramed state false
  let .ok _ changed := deleteProp (.obj (collectionProto .set)) (.str "add") state |
    throw (IO.userError "failed to remove adder")
  runFramed changed true
  -- The first operand allocated an array before the second threw. The
  -- later await and the constructor must both be skipped by the unwind.
  let env : Env := ⟨[], .undef, none⟩
  let operands := [Expr.arr [], .var "missing", .prim .awaitValue [.str "unreached"]]
  match Machine.run 64 (.expr env (setExpr operands), []) state with
  | .throw (.error .reference "missing is not defined") t =>
    unless t.objectCount == state.objectCount + 1 do
      throw (IO.userError "operand throw lost the first array or ran the constructor")
  | _ => throw (IO.userError "expected the operand ReferenceError before await")
  -- Even the empty string acquires both methods after reading the adder.
  let methods : List (Addr × PropertyKey) :=
    [(collectionProto .set, .str "add"),
     (SpecRealm.stringPrototype, .symbol (.wellKnown .iterator)),
     (SpecRealm.stringIteratorPrototype, .str "next")]
  for (proto, key) in methods do
    let changed : M World.probe Val := do
      let alias := Val.obj proto
      setProp (Machine.call 30) alias key.val .undef
      newSet [.str ""]
    let getter : M World.probe Val := do
      let trap ← alloc
        { proto := some functionProto, props := [],
          code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "trap")])
            ⟨[], .undef, none⟩ []) }
      defineOwn proto key { get := some (.obj trap) }
      newSet [.str "a"]
    match changed state, getter state with
    | .unknown (.model _) _, .unknown (.model _) _ => pure ()
    | _, _ => throw (IO.userError "string iteration bypassed a changed method or getter")
  checkTraversal
  checkTraversalBoundaries

end
