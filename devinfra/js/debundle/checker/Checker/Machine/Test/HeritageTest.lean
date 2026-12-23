module

import Checker.Machine.Exchange
import Checker.Machine.Prefix

open CoreJS Debundle.Checker

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def members (input : Name) : List ClassMember := [
  .method false (.str "read") (.mk (.fixed "read") .normal false [] [.ret (.var "peer")]),
  .field false (.str "later") (.var "peer"),
  .field true (.str "enabled") (.unary .not (.var input))]

private def child (name parent input : Name) : Stmt :=
  .decl .const "Child" (.derived (.fixed name) true (.var parent) (members input) none)

private def keyedChild (name : Name) : Stmt :=
  .decl .const "Child" (.derived (.fixed name) true (.var "Alias") [
    .method false (.var "key") (.mk (.fixed "") .normal false [] []),
    .field true (.var "key") (.num 7)] none)

private def checkComputed : IO Unit := do
  let p := Program.single [
    .decl .const "Base" (.cls (.fixed "Base") true (.mk (.fixed "Base") .classCtor false [] []) []),
    .decl .const "Alias" (.var "Base"),
    .decl .let_ "source" (.str "tag"),
    .decl .const "key" (.var "source"),
    .decl .const "peer" (.bool true),
    keyedChild "Child"]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "key link")
  let [base, alias, source, key, peer, cls] := unitsOf linked | throw (IO.userError "key declarations")
  let pre := [base, alias, source]
  let .ok () beforeKey := Machine.runUnits 8 pre ready | throw (IO.userError "alias prefix")
  require (MachineDeclaration.derivedClass? beforeKey cls).isNone "accepted a key in the TDZ"
  require (MachineExchange.checkSchedule? [key, cls] [cls, key] 8 beforeKey).isNone "crossed key declaration"
  let .ok () reached := Machine.runUnits 8 [key] beforeKey | throw (IO.userError "key initialization")
  for owner in [base, alias, key] do
    require (MachineHeritage.reduce? owner.id reached 8 cls).isNone "unstable parent or key"
  require (MachineHeritage.reduce? source.id reached 8 cls).isSome "copied key still depends on its source"
  let shadow : LinkedUnit := (cls.id, keyedChild "key", cls.env)
  require (MachineDeclaration.derivedClass? reached shadow).isNone "class name did not shadow outer key"
  require (MachineHeritage.reduce? peer.id reached 8 shadow).isNone "shadowed key was considered live"
  let some cell := cls.env.vars.lookup "key" | throw (IO.userError "key cell")
  for (value, expected) in [(Val.str "tag", PropertyKey.str "tag"),
      (.symbol (.wellKnown .iterator), .symbol (.wellKnown .iterator))] do
    let state := reached.assign cell value
    let rows := [peer, cls]
    require (MachineExchange.checkSchedule? rows rows.reverse 8 state).isSome "computed heritage exchange"
    require (MachinePrefix.compare? state rows rows.reverse false).isSome "computed heritage budget"
    let .fuel := Machine.runUnits 15 rows state | throw (IO.userError "derived class completed early")
    let .ok () done := Machine.runUnits 16 rows state | throw (IO.userError "derived class cutoff")
    let .ok (.obj c) _ := readVar cls.env "Child" done | throw (IO.userError "computed child")
    let some obj := done.objAt c | throw (IO.userError "computed constructor")
    require (obj.props.lookup expected == some (.data (.num 7) true true true)) "computed field"
    let some (.data (.obj proto) ..) := obj.props.lookup (.str "prototype") | throw (IO.userError "prototype")
    let some methods := done.objAt proto | throw (IO.userError "computed prototype")
    require (methods.props.lookup expected).isSome "computed method"

public def main : IO Unit := do
  checkComputed
  let p := Program.single [
    .decl .const "Base" (.cls (.fixed "Base") true (.mk (.fixed "Base") .classCtor false [] []) []),
    .decl .const "flag" (.bool false),
    .decl .const "peer" (.bool true),
    child "Child" "Base" "flag"]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link")
  let [base, flag, peer, cls] := unitsOf linked | throw (IO.userError "linked declarations")
  let before := unitsOf linked
  let after := [base, flag, cls, peer]
  for (us, vs) in [(before, after), (after, before)] do
    require (MachineExchange.checkSchedule? us vs 64 ready).isSome "independent declaration"
    require (MachinePrefix.compare? ready us vs false).isSome "all-budget exchange"
    let some budget := MachinePrefix.prefixBudget? ready us false | throw (IO.userError "missing prefix budget")
    require (budget.threshold == 22) "wrong heritage budget"
    let .fuel := Machine.runUnits 21 us ready | throw (IO.userError "early completion")
    let .ok () done := Machine.runUnits 22 us ready | throw (IO.userError "class execution")
    let .ok (.obj a) _ := readVar cls.env "Base" done | throw (IO.userError "base")
    let .ok (.obj c) _ := readVar cls.env "Child" done | throw (IO.userError "child")
    let some o := done.objAt c | throw (IO.userError "constructor")
    require (o.proto == some a) "wrong constructor parent"
    require (o.props.lookup (.str "enabled") == some (.data (.bool true) true true true)) "static read"
    let some (.data (.obj proto) ..) := o.props.lookup (.str "prototype")
      | throw (IO.userError "prototype")
    let some methods := done.objAt proto | throw (IO.userError "methods")
    let some parent := done.objAt a | throw (IO.userError "base constructor")
    let some (.data (.obj expected) ..) := parent.props.lookup (.str "prototype")
      | throw (IO.userError "parent prototype")
    require (methods.proto == some expected && (methods.props.lookup (.str "read")).isSome)
      "wrong instance prototype"
  require (MachineExchange.checkSchedule? [flag, base, cls] [flag, cls, base] 64 ready).isNone "crossed base"
  let .ok () reached := Machine.runUnits 72 [base, flag] ready | throw (IO.userError "prefix")
  for bad in [child "Base" "Base" "flag", child "Child" "Base" "peer"] do
    let row : LinkedUnit := (cls.id, bad, cls.env)
    require (MachinePrefix.compare? reached [peer, row] [row, peer] false).isNone "unsafe prefix"
    require (MachineExchange.checkSchedule? [peer, row] [row, peer] 64 reached).isNone "unsafe crossing"
  let .ok (.obj a) _ := readVar cls.env "Base" reached | throw (IO.userError "parent")
  let .ok () changed := modifyObj a (fun o => {o with props := [
    ("prototype", .accessor .undef .undef false false)]}) reached | throw (IO.userError "accessor")
  require (MachineHeritage.reduce? peer.id changed 64 cls).isNone "prototype getter"
  let alias : LinkedUnit := (peer.id, .decl .const "peer" (.var "Base"), peer.env)
  let .ok () aliased := Machine.runUnits 8 [base, alias] ready | throw (IO.userError "alias")
  let viaAlias : LinkedUnit := (cls.id,
    .decl .const "Child" (.derived (.fixed "Child") true (.var "peer") [] none), cls.env)
  require (MachineExchange.checkSchedule? [flag, viaAlias] [viaAlias, flag] 0 aliased).isSome
    "stable alias at the eight-tick cutoff"
  for owner in [base, alias] do
    require (MachineHeritage.reduce? owner.id aliased 64 viaAlias).isNone "unstable parent cell or object"
