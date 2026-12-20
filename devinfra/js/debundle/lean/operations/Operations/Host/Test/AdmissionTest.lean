module

import Operations.Machine.StartupEvidence
import Operations.Reference

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def refuse {α : Type} (result : Except String α) (reason : String) : IO Unit := do
  let .error why := result | throw (IO.userError s!"unexpected admission: {reason}")
  unless why.contains reason do throw (IO.userError s!"expected {reason}, got {why}")

private def checkGuards : IO Unit := do
  let absent := HostPromise.objectPrototypeOwnAbsent "locked"
  let facts : HostPremises := {refs := [(.property "globalThis" "locked", .undef)]}
  let observation := HostPromise.observations "read" facts
  let ps := [observation, absent]
  let program := Program.single [.expr (.num 1)]
  let linked ← IO.ofExcept (checkLink program)
  -- Even a matching key with the id of the global observation is insufficient.
  for guards in [[], HostPromise.globalAbsentRootKeys ps] do
    let base := {World.probe with absentRootKeys := guards}
    refuse (ReferenceRun.of linked ps base).certificate absent.id
    refuse (MachineStartup.produce ps program [] 256 (facts.satisfied_startupWorld base)) absent.id
  let guarded := {World.probe with absentRootKeys := HostPromise.rootGuards ps}
  let observed := facts.satisfied_startupWorld guarded
  refuse (HostPromise.admitObservations observed ps) absent.id
  discard <| IO.ofExcept (MachineStartup.produce ps program [] 256 observed)
  discard <| IO.ofExcept (ReferenceRun.of linked ps guarded).certificate
  -- A guard cannot retroactively make an own descriptor absent.
  let present := HostPromise.objectPrototypeOwnAbsent "toString"
  let invalid := {guarded with absentRootKeys := guarded.absentRootKeys ++ HostPromise.rootGuards [present]}
  refuse (MachineStartup.produce (ps ++ [present]) program [] 256
    (facts.satisfied_startupWorld invalid)) present.id
  refuse (ReferenceRun.of linked (ps ++ [.nativeArrayIteration]) guarded).certificate "native-array-iteration"

/-- The world can write through a handed handle without returning the
address to the program. The guard applies to that same root. -/
private def checkHandoff : IO Unit := do
  let p := HostPromise.objectPrototypeOwnAbsent "locked"
  let base := {World.probe with
    talk := fun
      | .host "edit" _ [.handle root] false, s =>
        (.set (.handle root) (.prim (.str "locked")) (.prim (.num 7)), s)
      | .value reply, s => (.done reply, s)
      | msg, s => World.probe.talk msg s }
  let root := Expr.prim .getPrototypeOf [.obj []]
  let linked ← IO.ofExcept (checkLink (.single [
    .expr (.call (.host "edit") [root]),
    .ite (.binary .strictEq (.get root (.str "locked")) (.num 7))
      (.block []) (.throw (.str "missing host write"))]))
  discard <| IO.ofExcept (ReferenceRun.of linked [] base).certificate
  let guarded := {base with absentRootKeys := HostPromise.rootGuards [p]}
  let run := ReferenceRun.of linked [p] guarded
  let .stopped (.violated id) _ _ := run.ending | throw (IO.userError "handed root bypassed the write guard")
  unless id == p.id do throw (IO.userError s!"unexpected guard {id}")
  refuse run.certificate p.id

/-- The two handles share a writable slot. A read falls back to its
current value unless a stable direct observation has been installed. -/
private def slotKey (owner key : String) : String × String :=
  (if owner == "alias" then "service" else owner, key)

private def writable : World where
  σ := List ((String × String) × HostWrite)
  init := []
  step := fun _ _ _ s => (.unknown "unexpected call", s)
  talk := fun _ s => (.unknown "unexpected dialogue", s)
  hostObject := fun
    | "service" | "alias" => some {identity := "service"}
    | "other" => some {identity := "other"}
    | _ => none
  hostSet := fun owner key value s => some (.ret .undef, (slotKey owner key, value) :: s)
  hostGetValue := fun owner key s =>
    some (((s.lookup (slotKey owner key)).map HostWrite.value).getD (.prim .undef), s)

private def checkWritable : IO Unit := do
  let facts : HostPremises := {refs := [(.property "service" "method", .undef)]}
  let ps := [HostPromise.observations "method read" facts]
  let .ok (.inr (.prim .undef), []) := writable.respond (.read (.property "service" "method")) writable.init
    | throw (IO.userError "expected a represented value before specialization")
  let w := facts.startupWorld writable
  let .ok (.inl .undef, []) := w.respond (.read (.property "service" "method")) w.init
    | throw (IO.userError "expected a direct stable read")
  for (owner, key, blocked) in [("service", "method", true), ("alias", "method", true),
      ("alias", "other", false), ("other", "method", false)] do
    for replacement in [Expr.num 7, .func (.mk (.fixed "") .normal false [] [.ret (.num 7)])] do
      let slot := Expr.str (.text key)
      let target := if owner == "alias" then "service" else owner
      let program := Program.single [
        .decl .const "replacement" replacement,
        .expr (.assign (.member (.host owner) slot) (.var "replacement")),
        .ite (.binary .strictEq (.get (.host target) slot) (.var "replacement"))
          (.block []) (.throw (.str "replacement was lost"))]
      let linked ← IO.ofExcept (checkLink program)
      discard <| IO.ofExcept (ReferenceRun.of linked [] writable).certificate
      let run := ReferenceRun.of linked ps writable
      if blocked then
        let .stopped (.unknown (.model why)) _ _ := run.ending
          | throw (IO.userError s!"accepted write through {owner}.{key}")
        unless why.contains "is written" do throw (IO.userError why)
        refuse run.certificate "written"
      else
        discard <| IO.ofExcept run.certificate

public def main : IO Unit := do
  checkGuards
  checkHandoff
  checkWritable
