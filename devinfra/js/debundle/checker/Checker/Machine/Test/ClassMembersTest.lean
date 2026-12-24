module

import Checker.Machine.Exchange
import Checker.Machine.Prefix
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS Debundle.Checker

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def box (name : Name) (key field : Expr) : Stmt :=
  let f := Func.mk (.fixed "") .normal false [] []
  .decl .let_ "Box" (.cls (.fixed name) true (.mk (.fixed name) .classCtor false [] []) [
    .method false key f, .getter true key f, .setter true key (.mk (.fixed "") .normal false ["v"] []),
    .field false field (.var "peer"), .field true field (.bool true)])

private def checkKeys (env : Env) (s : State World.probe) (key field : PropertyKey) : IO Unit := do
  let .ok (.obj c) _ := readVar env "Box" s | throw (IO.userError "missing Box")
  let some ctor := s.objAt c | throw (IO.userError "missing constructor")
  let some (.data (.obj proto) ..) := ctor.props.lookup (.str "prototype")
    | throw (IO.userError "missing prototype")
  let some methods := s.objAt proto | throw (IO.userError "missing methods")
  let some (.data (.obj _) true false true) := methods.props.lookup key
    | throw (IO.userError "method installed under the wrong key")
  let some (.accessor (.obj _) (.obj _) false true) := ctor.props.lookup key
    | throw (IO.userError "getter and setter did not share a key")
  require (ctor.props.lookup field == some (.data (.bool true) true true true)) "wrong static field"
  let some (.closure _ _ [(saved, .var "peer")]) := ctor.code
    | throw (IO.userError "lost deferred field")
  require (saved == field) "wrong deferred key"

/-- Check publication after a long sequence of prototype updates. The
last key still runs before the class name is initialized. -/
private def wideClass : IO Unit := do
  let f := Func.mk (.fixed "") .method false ["x"] []
  let methods := (List.range 70).map fun i => ClassMember.method false (.str s!"m{i}") f
  let decl := fun ms => Stmt.decl .const "Box" (.cls (.fixed "Box") true
    (.mk (.fixed "Box") .classCtor false [] []) ms)
  let p := Program.single [decl methods]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "wide class link")
  let [row] := unitsOf linked | throw (IO.userError "missing class")
  let some budget := MachineDeclaration.baseClass? ready row | throw (IO.userError "wide class refused")
  let ticks := methods.length * 4 + 6
  require (budget.threshold == ticks) "wrong method budget"
  let .fuel := Machine.runUnits (ticks-1) [row] ready | throw (IO.userError "early class publication")
  let .ok () done := Machine.runUnits ticks [row] ready | throw (IO.userError "late class publication")
  require (StateMatch.probe budget.next done).isSome "class state differs from the machine"
  let bad : LinkedUnit := (row.id, decl (methods ++ [.method false (.var "Box") f]), row.env)
  require (MachineDeclaration.baseClass? ready bad).isNone "read the class name during member installation"
  let .throw (.error .reference _) _ := Machine.runUnits (ticks+4) [bad] ready
    | throw (IO.userError "expected an uninitialized class name")
  pure ()

public def main : IO Unit := do
  wideClass
  let p := Program.single [
    .decl .let_ "key" (.str "read"),
    .decl .const "field" (.str "enabled"),
    .decl .const "peer" (.str "unrelated"),
    box "Box" (.var "key") (.var "field")]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link")
  let [key, field, peer, cls] := unitsOf linked | throw (IO.userError "missing linked units")
  let some a := cls.env.vars.lookup "key" | throw (IO.userError "key binding")
  let some b := cls.env.vars.lookup "field" | throw (IO.userError "field binding")
  let .ok () reached := Machine.runUnits 8 [key, field] ready | throw (IO.userError "prefix")
  let early := [cls, peer]
  let late := [peer, cls]
  require (MachinePrefix.compare? ready (unitsOf linked) [key, field, cls, peer] false).isSome "linked prefix"
  for (methodKey, fieldKey, methodVal, fieldVal) in [
      (PropertyKey.str "read", PropertyKey.str "enabled", Val.str "read", Val.str "enabled"),
      (.symbol (.wellKnown .iterator), .symbol (.registered "enabled"),
        .symbol (.wellKnown .iterator), .symbol (.registered "enabled")),
      (.str "other", .symbol (.fresh a), .str "other", .symbol (.fresh a))] do
    let state := (reached.assign a methodVal).assign b fieldVal
    for (xs, ys) in [(early, late), (late, early)] do
      require (MachinePrefix.compare? state xs ys false).isSome "all-budget comparison"
      require (MachineExchange.checkSchedule? xs ys 18 state).isSome "reached exchange"
      let some budget := MachinePrefix.prefixBudget? state xs false | throw (IO.userError "budget")
      require (budget.threshold == 26) "wrong key budget"
      let .fuel := Machine.runUnits 25 xs state | throw (IO.userError "early completion")
      let .ok () done := Machine.runUnits 26 xs state | throw (IO.userError "late completion")
      checkKeys cls.env done methodKey fieldKey
  for owner in [key, field] do
    require (MachineClassMembers.local? reached 18 owner.id cls).isNone "crossed a key input"
  let write : LinkedUnit := (peer.id, .expr (.assign (.var "key") (.str "other")), peer.env)
  for (rows, expected) in [([write, cls], "other"), ([cls, write], "read")] do
    let some budget := MachinePrefix.prefixBudget? reached rows false | throw (IO.userError "overwrite budget")
    checkKeys cls.env budget.next (.str expected) (.str "enabled")
  require (MachinePrefix.compare? reached [write, cls] [cls, write] false).isNone "stale key after write"
  let reject := fun state row => do
    require (MachineDeclaration.baseClass? state row).isNone "unsafe member budget"
    require (MachineExchange.checkSchedule? [peer, row] [row, peer] 64 state).isNone "unsafe exchange"
  reject ready cls
  for v in [Val.obj objectProto, .host "native", .symbol (.wellKnown .species), .symbol (.registered "read")] do
    reject (reached.assign a v) cls
  for stmt in [box "key" (.var "key") (.var "field"), box "Box" (.var "peer") (.var "field"),
      box "Box" (.get (.prim (.globalRef "Symbol") []) (.str "iterator")) (.var "field"),
      box "Box" (.var "key") (.call (.var "field") [])] do
    reject reached (cls.id, stmt, cls.env)
