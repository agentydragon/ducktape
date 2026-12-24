module

import Checker.Graph
import Checker.Startup.Transfer
import Checker.Machine.Compose
import Checker.Machine.Test.RegExpExchange
import Checker.Machine.Exchange
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def arrayResult {w : World} (u : LinkedUnit) (s : State w) : IO Obj := do
  let .decl .var x _ := u.stmt | throw (IO.userError "missing declaration")
  let .ok (.obj addr) _ := readVar u.env x s | throw (IO.userError "missing array result")
  unless addr == ⟨u.id+1, 0⟩ do throw (IO.userError "array identity followed execution order")
  let some o := s.objAt addr | throw (IO.userError "missing allocated object")
  unless o.array && o.proto == some arrayProto do throw (IO.userError "wrong array prototype")
  return o

private structure Orders where
  program : Program
  probe : CheckedLink program World.probe []
  source : List LinkedUnit
  moved : List LinkedUnit

/-- Link the source and move its last initializer ahead of the one before it. -/
private def orders (source : String) : IO Orders := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let probe ← IO.ofExcept (checkLink graph.installed)
  let us := OrderedMachine.active probe
  let item :: aux :: pre := us.reverse | throw (IO.userError "missing initializer pair")
  return ⟨_, probe, us, pre.reverse ++ [item, aux]⟩

/-- Compare the raw rows, including the stored reader, with and without the
constructor promise. -/
private def check (source : String) (expected : Bool) : IO Unit := do
  let ⟨_, probe, us, moved⟩ ← orders source
  for (xs, ys) in [(us, moved), (moved, us)] do
    unless (Compose.inferRuns? [.ecmascript] probe.ready xs ys).isSome == expected do
      throw (IO.userError s!"wrong constructor exchange (expected {expected}): {source}")
    if (Compose.inferRuns? [] probe.ready xs ys).isSome then
      throw (IO.userError s!"accepted without a constructor contract: {source}")

/-- No proof rule covers an `Array` construction. The machine still has to
distinguish a length from a single element in both orders. -/
private def checkArrays : IO Unit := do
  let ⟨_, probe, us, moved⟩ ← orders "var aux = new Array(2); var item = new Array('2'); export {aux, item};"
  let ready := (probe.forWorld (HostPremises.ecmascript.specialize ECMAScriptStartup.world) []).ready
  let aux :: item :: [] := us | throw (IO.userError "expected two arrays")
  for xs in [us, moved] do
    let .ok () done := Machine.runUnits 256 xs ready | throw (IO.userError "array run failed")
    let holes ← arrayResult aux done
    let single ← arrayResult item done
    unless holes.props.lookup (.str "length") == some (.data (.num 2) true false false) &&
        (holes.props.lookup (.str "0")).isNone && (holes.props.lookup (.str "1")).isNone do
      throw (IO.userError "new Array(2) must leave two holes")
    unless single.props.lookup (.str "length") == some (.data (.num 1) true false false) &&
        single.props.lookup (.str "0") == some (.data (.str "2") true true true) do
      throw (IO.userError "new Array('2') must store one string")

private def checkPlacement (source : String) (index : Nat) (cost : Option Nat)
    (directExchange := false) (readerFactory := false) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let request : MoveOperation :=
    { source := entry.name, target := "item.mjs", units := [index], importOrder := .exact [] }
  let some threshold := cost | do
    if (graph.apply (.move request) []).isOk then
      throw (IO.userError s!"accepted an observable early write: {source}")
    return
  let moved ← IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  if directExchange then
    let rows := OrderedMachine.scheduleRows layout.pair
    let work := MachineFamily.prepare layout.pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary layout.pair rows).mapError (·.reason))
    unless (Compose.checkFor? moved.promises (fun _ hw => hw) work (Thunk.mk fun _ => some ⟨exported, empty⟩)).isSome do
      throw (IO.userError "installed native constructor and literal missed the joint placement")
  let some ⟨proof⟩ := layout.checkedFor? | throw (IO.userError "lost native RegExp placement")
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨admitted⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) moved.promises)
  for fuel in [:threshold+1] do
    have _same := proof.before world admitted [] fuel
    match beforeJobs world [] fuel moved.layout.installed with
    | .fuel => unless fuel < threshold do throw (IO.userError "RegExp exhausted at threshold")
    | .ok () _ => unless fuel == threshold do throw (IO.userError "RegExp completed early")
    | _ => throw (IO.userError "unexpected RegExp outcome")
  let work := MachineFamily.prepare layout.pair (OrderedMachine.scheduleRows layout.pair)
  if readerFactory then
    let [box,call,lit] := work.left | throw (IO.userError "expected three active rows")
    let .decl .var _ (.obj [.init (.str _) (.func _)]) := box.stmt
      | throw (IO.userError "expected the stored reader")
    let .decl .var _ (.call (.var _) [.str _]) := call.stmt
      | throw (IO.userError "expected the factory call")
    let .decl .var _ (.regexp _) := lit.stmt | throw (IO.userError "expected the literal")
    unless (MachineExchange.checkOrdered [lit,box,call] work.right).isOk do
      throw (IO.userError "unexpected reader placement")
    let some ⟨budget, _⟩ := MachineObject.reader? original.link.ready box
      | throw (IO.userError "missing reader evidence")
    let ready := linkState world [] original.link.ready
    let .decl _ _ (.call (.var f) _) := call.stmt | throw (IO.userError "missing callee")
    let .ok fn _ := readVar call.env f original.link.ready | throw (IO.userError "unbound callee")
    -- Even a cell containing the right closure is outside the original
    -- factory rule when it lives in the reader's region.
    let .ok decoy withCell := newCell ⟨some fn, true⟩ {original.link.ready with region := box.id+1}
      | throw (IO.userError "missing reader region")
    let initial := {withCell with region := 0}
    let aliasCall : LinkedUnit := (call.id, call.stmt,
      {call.env with vars := (f, decoy) :: call.env.vars.filter (·.1 != f)})
    let some ⟨readerBudget, _⟩ := MachineObject.reader? initial box
      | throw (IO.userError "lost reader with extra cell")
    let resolve := MachineRegExp.resolveFactory? moved.promises initial
    unless (resolve none (some (lit.id+1)) readerBudget.next aliasCall).isSome do
      throw (IO.userError "expected a live factory at the reached state")
    if (resolve (some (box.id+1)) (some (lit.id+1)) readerBudget.next aliasCall).isSome then
      throw (IO.userError "accepted a callee cell in the reader region")
    for n in [:13] do
      have _machine := budget.run n world trivial []
      match Machine.runUnits n [box] ready with
      | .fuel => unless n < 12 do throw (IO.userError "reader machine exhausted at 12")
      | .ok () _ => unless n == 12 do throw (IO.userError "reader machine finished early")
      | _ => throw (IO.userError "unexpected reader machine result")
    let us := work.rows.before.units
    let vs := work.rows.after.units
    let script := ExchangeScript.scriptFor us vs
    unless script == some [1,0] do throw (IO.userError s!"unexpected reader script: {repr script}")
    let plan := Thunk.mk fun _ => script
    let check := MachineRegExp.factoryReader? moved.promises original.link.ready work.left work.right
    let some ⟨swap⟩ := check plan | throw (IO.userError "missing reader factory exchange")
    if (check (Thunk.mk fun _ => some [0,1])).isSome then
      throw (IO.userError "accepted a reversed exchange script")
    if (MachineRegExp.factoryReader? moved.promises initial [box,aliasCall,lit] [lit,box,aliasCall] plan).isSome then
      throw (IO.userError "accepted a cross-region callee")
    have _factory := swap.machine world admitted []
    for rows in [work.left,work.right] do
      let .fuel := Machine.runUnits 26 rows ready | throw (IO.userError "factory completed early")
      let .ok () _ := Machine.runUnits 27 rows ready | throw (IO.userError "factory failed at 27")
  let compare := fun ps => Compose.compareFor? (worlds := HostPromise.Worlds ps) ps (fun _ hw => hw) original.link.ready work.left work.right
  unless (compare moved.promises).isSome do
    throw (IO.userError "lost the RegExp budget on the actual move")
  if (compare []).isSome then
    throw (IO.userError "accepted a global constructor without a host promise")

public def main : IO Unit := do
  let reader := "var box = {read: () => item}; "
  let factory := "function build(s) { return new RegExp(s); } "
  let direct := "var aux = new RegExp('x'); "
  let invoke := "var aux = build('x'); "
  let marker := "var item = /tag/; export {box, aux, item};"
  let holes := "var aux = new Array(2); "
  let regexp := "var item = new RegExp('tag'); export {aux, item};"
  checkPlacement "var aux = new RegExp('x'); var item = /tag/; export {aux, item};" 1 (some 14) (directExchange := true)
  checkPlacement "const item = /tag/; const aux = new RegExp('x'); export {aux, item};" 1 (some 14) (directExchange := true)
  checkPlacement "let aux = new RegExp('x'); const item = /tag/; export {aux, item};" 1 (some 14) (directExchange := true)
  checkPlacement "var aux = new RegExp('x'); const item = 7; export {aux, item};" 1 (some 14) (directExchange := true)
  checkPlacement "const item = 7; var aux = new RegExp('x'); export {aux, item};" 1 (some 14) (directExchange := true)
  checkPlacement (reader ++ direct ++ marker) 2 (some 14)
  checkPlacement (factory ++ reader ++ "var aux = build(box.read()); " ++ marker) 3 none
  checkPlacement ("function build(s) { box.seen = box.read(); return new RegExp(s); } " ++
    reader ++ invoke ++ marker) 3 none
  checkPlacement (factory ++ reader ++ "build = () => box.read(); " ++ invoke ++ marker) 4 none
  checkPlacement ("function RegExp() { throw box; } " ++ factory ++ reader ++ invoke ++ marker) 4 none
  checkArrays
  check ("var aux = new Array(1.5); " ++ regexp) false
  check ("var aux = new Array(4294967296); " ++ regexp) false
  check ("function Array() { throw 0; } " ++ holes ++ regexp) false
  check (reader ++ "var aux = new Array(box.read()); " ++ marker) false
  check ("var aux = new String('x'); " ++ regexp) false
  check (direct ++ regexp) true
  check (reader ++ direct ++ marker) true
  for value in ["/tag/", "7", "{tag: 1}"] do
    let source := factory ++ reader ++ invoke ++ "var item = " ++ value ++ "; export {box, aux, item};"
    check source true
    checkPlacement source 3 (some 27) (readerFactory := value == "/tag/")
  check (reader ++ "var aux = new RegExp(box.read()); " ++ marker) false
  check (factory ++ reader ++ "build = () => box.read(); " ++ invoke ++ marker) false
  check ("function RegExp() { throw box; } " ++ factory ++ reader ++ invoke ++ marker) false
