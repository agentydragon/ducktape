module

import CoreJS.Machine.Basic

open CoreJS

/-- Invoke a saved intrinsic so method lookup cannot mask a missing
@@replace guard. Change the actual spec object between calls. -/
public def main : IO Unit := do
  let s := initialState World.probe 0 []
  let invoke := Machine.call (W := World.probe) 8 (.host (.intrinsic .«%String.prototype.replace%»))
    (.str "hello") [.str "h", .str "y"]
  let .ok (.str (.text "yello")) _ := invoke s | throw (IO.userError "plain replacement failed")
  let proto := SpecRealm.addrFixed IntrinsicId.«%String.prototype%»
  let key := PropertyKey.symbol (.wellKnown .replace)
  let refuse : (Obj → Obj) → IO Unit := fun update => do
    let .ok () changed := modifyObj proto update s | throw (IO.userError "missing String prototype")
    let .unknown (.model _) _ := invoke changed | throw (IO.userError "ignored altered String prototype")
  refuse fun o => { o with props := (key, .data (.num 1) true false true) :: o.props }
  refuse fun o => { o with props := (key, .accessor (.obj functionToString) .undef false true) :: o.props }
  refuse fun o => { o with proto := some arrayProto }
