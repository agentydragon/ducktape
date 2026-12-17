module

import EsmSplit.CoreJS.FactoryScope
import EsmSplit.CoreJS.LinkWorld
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
  let some ⟨factory, _⟩ := FactoryBinding.forReceiver? link.ready units 3 receiver
    | throw (IO.userError "missed the factory with a hoisted closure")
  let some watch := recordReceiver? link.ready (Thunk.mk fun _ => IncomingRegions.prepare? link.ready) units 3 true
    | throw (IO.userError "missing receiver for the projected read")
  unless watch.cell == receiver && watch.factory.isSome && watch.allowed 0 &&
      !watch.allowed receiver.region && !watch.allowed saved.region && !watch.allowed factory.addr.region do
    throw (IO.userError "receiver envelope lost an incoming capture or the factory")
  if (FactoryBinding.forReceiver? link.ready units 2 receiver).isSome then
    throw (IO.userError "included the pivot in its own prefix")
  if (FactoryBinding.forReceiver? link.ready units 3 saved).isSome then
    throw (IO.userError "treated the destination as a captured argument")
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
