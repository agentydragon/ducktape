module

import EsmSplit.CoreJS.FactoryScope
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.RecordReceiver

open CoreJS CoreJS.LinkedBehavior CoreJS.PrefixProjection

private def program : Program :=
  ⟨"entry", [⟨"entry", [],
    [(0, .funDecl (.mk (.fixed "make") .normal false ["arg"]
      [.funDecl (.mk (.fixed "read") .normal false [] [.ret (.var "arg")]), .ret (.var "read")])),
     (1, .decl .const "record" (.obj [])),
     (2, .decl .const "saved" (.call (.var "make") [.var "record"])),
     (3, .decl .const "pivot" (.get (.var "record") (.str "x")))], []⟩]⟩

public def main : IO Unit := do
  let link ← IO.ofExcept (checkLink program)
  let units := unitsOf link.linked
  let [(_, env)] := link.linked | throw (IO.userError "missing entry")
  let some receiver := env.vars.lookup "record" | throw (IO.userError "missing record")
  let some saved := env.vars.lookup "saved" | throw (IO.userError "missing destination")
  let incoming := Thunk.mk fun _ => IncomingRegions.prepare? link.ready
  let [hoist, table, call, read] := units | throw (IO.userError "missing linked rows")
  let moved := [hoist, table, read, call]
  let crossings := crossingIds units moved
  unless crossings.size == 2 && crossings.contains call.id && crossings.contains read.id do
    throw (IO.userError "wrong crossed rows")
  if !(receiverFacts link.ready incoming units (crossingIds units units)).isEmpty then
    throw (IO.userError "prepared a receiver for an unchanged row")
  let [direct, watch] := receiverFacts link.ready incoming units crossings | throw (IO.userError "missing receiver facts")
  let some factory := watch.factory | throw (IO.userError "missing linked factory")
  if direct.factory.isSome || direct.cell != receiver then throw (IO.userError "wrong direct access fact")
  unless watch.cell == receiver && watch.allowed 0 && !watch.allowed receiver.region &&
      !watch.allowed saved.region && !watch.allowed factory.addr.region do
    throw (IO.userError "receiver envelope lost an incoming capture or the factory")
  let [early] := receiverFacts link.ready incoming moved crossings
    | throw (IO.userError "a later factory call justified the earlier read")
  if early.factory.isSome then throw (IO.userError "watched factory before its use")
  let readSaved : LinkedUnit := (read.id, .decl .const "pivot" (.get (.var "saved") (.str "x")), read.env)
  let [other] := receiverFacts link.ready incoming [hoist, table, call, readSaved] crossings
    | throw (IO.userError "mistook the call destination for a captured argument")
  unless other.cell == saved && other.factory.isNone do throw (IO.userError "wrong receiver for the read")
  -- An alias puts the cell in a different region from the function object.
  let .ok () aliased := initVar env "saved" (.obj factory.addr) link.ready
    | throw (IO.userError "could not initialize the alias")
  let some ⟨alias, _⟩ := FactoryBinding.atCell? aliased saved
    | throw (IO.userError "missed the same closure through another cell")
  if alias.cell.region == alias.addr.region then throw (IO.userError "alias did not cross regions")
  if FactoryAway (some alias) saved.region then throw (IO.userError "forgot the alias cell")
  if FactoryAway (some alias) factory.addr.region then throw (IO.userError "forgot the factory object")
  unless decide (FactoryAway (some alias) receiver.region) do
    throw (IO.userError "blocked an unrelated allocation")
