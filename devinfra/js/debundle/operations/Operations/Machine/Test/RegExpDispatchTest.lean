module

import Operations.Machine.Compose
import Operations.Machine.Test.RegExpExchange

open EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.MachineRegExp

private inductive Route where
  | direct | factory | directReader | factoryReader | miss
  deriving BEq, Repr

private def check (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (script : List Nat) (expected : Route) : IO Unit := do
  let plan := Thunk.mk fun _ => some script
  let previous : Route :=
    if (directSwap? ps s us vs plan).isSome then .direct
    else if (factorySwap? ps s us vs plan).isSome then .factory
    else if (directReader? ps s us vs plan).isSome then .directReader
    else if (factoryReader? ps s us vs plan).isSome then .factoryReader
    else .miss
  unless previous == expected do throw (IO.userError s!"unexpected audit {repr previous}")
  -- The common comparison can prove both directions, even where the
  -- individual construction lemma was oriented or required a reader.
  if expected != .miss then
    for (a,b) in [(us,vs),(vs,us)] do
      unless (Compose.compareFor? ps (fun _ hw => hw) s a b).isSome do
        throw (IO.userError s!"missing composed {repr expected} for {a.map (·.id)}")
      if (Compose.compare? s a b).isSome then throw (IO.userError "missing constructor promise")

public def main : IO Unit := do
  let reader := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "item")])
  let p := Program.single [
    .funDecl (RegExpFactory.factory (.fixed "build") false "s" none),
    .decl .var "box" (.obj [.init (.str "read") reader]),
    .decl .var "aux" (.call (.var "build") [.str "x"]),
    .decl .var "other" (.new (.prim (.globalRef "RegExp") []) [.str "y"]),
    .decl .var "item" (.regexp ⟨"tag", ""⟩),
    .decl .var "tail" (.num 1)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing link")
  let [hoisted,box,call,ctor,lit,tail] := unitsOf linked | throw (IO.userError "missing rows")
  let some decl := MachinePrefix.ordinary? false s hoisted | throw (IO.userError "missing hoisted function")
  unless decl.threshold == 2 && (MachineRegExp.row? [] s hoisted).isNone do
    throw (IO.userError "unexpected function declaration rule")
  let ps := [HostPromise.ecmascript]
  let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "RegExp"] ps
  let fresh := Program.single [
    .decl .const "item" (.regexp ⟨"tag", ""⟩),
    .decl .const "aux" (.new (.prim (.globalRef "RegExp") []) [.str "x"])]
  let .ok linkedFresh start := link fresh (initialState World.probe fresh.regions [])
    | throw (IO.userError "missing lexical link")
  let [left,right] := unitsOf linkedFresh | throw (IO.userError "missing lexical rows")
  check ps start [left,right] [right,left] [0] .direct
  check filtered start [left,right] [right,left] [0] .miss
  let .ok () initialized := Machine.runUnits 4 [left] start | throw (IO.userError "unreached lexical write")
  let marker : LinkedUnit := (left.id, .decl .const "item" (.num 7), left.env)
  check ps start [right,marker] [marker,right] [0] .direct
  check filtered start [right,marker] [marker,right] [0] .miss
  check ps initialized [right,marker] [marker,right] [0] .miss
  check ps initialized [left,right] [right,left] [0] .miss
  check ps s [lit,ctor] [ctor,lit] [0] .direct
  check ps s [lit,call] [call,lit] [0] .miss
  for (row, pair, triple) in [(ctor, Route.direct, Route.directReader), (call, .factory, .factoryReader)] do
    check ps s [row,lit] [lit,row] [0] pair
    check ps s [box,row,lit] [lit,box,row] [1,0] triple
    check ps s [box,lit,row] [row,box,lit] [1,0] .miss
    check ps s [box,row,lit] [lit,box,row] [0,1] .miss
    check filtered s [box,row,lit] [lit,box,row] [1,0] .miss
    check ps s [box,row,lit] [lit,box,tail] [1,0] .miss
    check ps s [tail,row,lit] [lit,tail,row] [1,0] .miss
  let record : LinkedUnit := (lit.id, .decl .var "item" (.obj [.init (.str "tag") (.num 1)]), lit.env)
  for peer in [tail,record] do
    check ps s [call,peer] [peer,call] [0] .factory
    check ps s [box,call,peer] [peer,box,call] [1,0] .factoryReader
    check filtered s [box,call,peer] [peer,box,call] [1,0] .miss
    check ps s [box,call,peer] [peer,box,call] [0,1] .miss
  check ps s [box,tail,lit] [lit,box,tail] [1,0] .miss
