module

import EsmSplit.CoreJS.Machine
import Operations.Discover
import Operations.MachineReadArgument
import EsmSplit.CoreJS.ClassAliasWindow
import EsmSplit.CoreJS.ReadArgumentFrame
import EsmSplit.CoreJS.UndefinedCall


open CoreJS EsmSplit.Approaches.Operations EsmSplit.ModuleFiles

/-- A world that distinguishes the capture, the intervening opaque declarations, and
a later call to the captured value. An absent key must never call that value. -/
private def world (stop : Option Nat) : World where
  σ := List String
  init := []
  step := fun fn _ _ s => (.unknown s!"unexpected host call {fn}", s)
  hostRef := fun
    | .binding "Object", s => some (.identity "%Object%", s)
    | .property "%Object%" "defineProperty", s => some (.identity "capturedFunction", "capture" :: s)
    | _, _ => none
  talk := fun
    | .run id 0 _ _ _ false, s =>
      (if stop == some id then .throw (.prim (.str "shim")) else .done (.prim .undef), toString id :: s)
    | .host "capturedFunction" _ [.handle _, .prim (.str key), .handle _] false, s =>
      if key == "boundsCache" then (.throw (.prim (.str "descriptor")), "define" :: s)
      else (.unknown "wrong descriptor key", s)
    | _, s => (.unknown "unexpected conversation", s)

/-- Use the method actually installed on the receiver when the field writer
can first call it, including its captured environment. -/
private def checkLookupGuard (field : LinkedUnit) (s : State w) (expected : Bool) : IO Unit := do
  let .expr (.call _ (.var receiver :: _)) := field.stmt | throw (IO.userError "missing field receiver")
  let .ok (.obj c) _ := readVar field.env receiver s | throw (IO.userError "missing initialized cache class")
  let some cls := s.objAt c | throw (IO.userError "missing class object")
  let some (.data (.obj m) ..) := cls.props.lookup (.str "read") |
    throw (IO.userError "missing static read method")
  let some (.closure f closed _) := (s.objAt m).bind (·.code) | throw (IO.userError "missing method closure")
  unless f.free.contains "unwrap" do throw (IO.userError "missing unwrap capture")
  match UndefinedCall.methodGuard? f.body with
  | none => if expected then throw (IO.userError "lookup call lost its guard")
  | some g =>
    unless expected && g.callee == "lookup" && g.arguments == f.params do
      throw (IO.userError "unexpected lookup guard or arguments")
    let .ok .undef _ := readVar closed g.callee s | throw (IO.userError "lookup helper already initialized")
    let .throw (.error .type "not a function") _ := Machine.call 64 (.obj m) (.obj c) [.obj c, .str "item"] s |
      throw (IO.userError "callback did not throw at the lookup call")

/-- Link the field fixture and evaluate its prefix before inspecting the field
callback or the alias copied across it. -/
private def checkField (program : Program) (mode : String) : IO Unit := do
  let .ok modules ready := (link program) (initialState World.probe program.regions []) |
    throw (IO.userError "failed to link field fixture")
  let units := unitsOf modules
  let some pos := units.findIdx? (fun u => u.stmt matches .expr (.call (.var _) (.var _ :: _))) |
    throw (IO.userError "missing field position")
  let some field := units[pos]? | throw (IO.userError "missing field environment")
  let .ok () s := runUnits 256 (units.take pos) (LinkedBehavior.linkState (world none) [] ready) |
    throw (IO.userError "receiver did not initialize")
  if mode == "lookup-guard" || mode == "lookup-getter" then
    checkLookupGuard field s (mode == "lookup-guard")
    return
  let expected := mode == "class-alias" || mode == "alias"
  let some alias := units[pos + 1]? | throw (IO.userError "missing alias")
  let pre := LinkedBehavior.PreparedUnit.ofUnits (units.take pos)
  let crossed := LinkedBehavior.PreparedUnit.ofUnits [field]
  let certified := (LinkedBehavior.classAliasWindow? ready (Thunk.mk fun _ => none) pre crossed alias).isSome
  unless certified == expected do
    throw (IO.userError s!"expected the all-world alias window to be {expected}, got {certified}")
  let accepted := (checkCallAliasAt? s field alias).isSome
  unless accepted == expected do
    throw (IO.userError s!"expected the reached call's outer-cell frame to be {expected}, got {accepted}")
  let .ok () reached := Machine.runUnits 256 (units.take pos) (LinkedBehavior.linkState (world none) [] ready) |
    throw (IO.userError "machine receiver did not initialize")
  let .decl kind name (.var y) := alias.stmt | throw (IO.userError "expected a plain alias")
  let .expr (.call (.var fn) (.var x :: tail)) := field.stmt | throw (IO.userError "expected a field call")
  let some a := argumentAlias? (alias.id + 1) alias.env name y | throw (IO.userError "nonlocal alias")
  -- The machine checks the reached reads and the tail grammar. The
  -- remaining frame is an explicit premise of the successful swap.
  match MachineReadArgument.check { reached with region := field.id + 1 }
      (alias.id + 1) a.source field.env fn x tail with
  | some site =>
    unless expected do throw (IO.userError "accepted a write to the outer binding")
    have _cross := MachineReadArgument.alias_commute (s := reached) (j := field.id) kind a site
    pure ()
  | none =>
    if expected then throw (IO.userError "rejected a safe field alias")

public def main (args : List String) : IO Unit := do
  let [dir, runtime, mode] := args | throw (IO.userError "expected directory, runtime filename and test case")
  let root : System.FilePath := ⟨dir⟩
  let parsed ← loadModule (root / "entry.mjs")
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program parsed.writtenImports)
  let input ← discover entry (← IO.ofExcept entry.dependencies) root true [] []
  let graph ← IO.ofExcept (GraphState.init [] entry.name input)
  if ["lookup-guard", "lookup-getter", "class-alias", "alias", "alias-callback", "alias-tail"].contains mode then
    checkField graph.before mode
    return
  let some provider := graph.before.find runtime | throw (IO.userError "missing runtime module")
  if mode == "near-miss" then
    unless provider.body matches [(_, .opaque _ _ _ _ .world)] do
      throw (IO.userError "expected an opaque provider when the writer calls its value argument")
    return
  let [(_, .decl _ "define" _), (_, .decl _ "writeField" (.func _)),
       (shim, .opaque _ [("shim", _)] [] ["initialize"] .world),
       (factory, .opaque _ [("factory", _)] [] [] .world),
       (forwarder, .opaque _ [("forward", _)] [] ["define"] .world),
       (_, .decl _ "publicField" (.func _))] := provider.body |
    throw (IO.userError "expected two concrete field-helper arrows and the shim's own world action")
  unless provider.exports.lookup "field" == some "publicField" do throw (IO.userError "wrong field-helper export")
  let stop := if mode == "shim" then some shim else none
  let [dep] := provider.imports | throw (IO.userError "expected the runtime's single provider")
  let some imported := graph.before.find dep.source | throw (IO.userError s!"missing {dep.source}")
  let [(id, _)] := imported.body | throw (IO.userError "expected one opaque dependency")
  let events := [toString id, "capture", toString shim]
  let rest := [toString factory, toString forwarder]
  match Machine.runProgram (world stop) [] 256 graph.before with
  | .ok () s =>
    unless mode == "absent" && s.world.state.reverse == events ++ rest do
      throw (IO.userError s!"unexpected success: {s.world.state.reverse}")
  | .throw (.str reason) s =>
    let expected := match mode with
      | "shim" => events
      | "present" => events ++ rest ++ ["define"]
      | _ => events ++ rest
    let correct := (mode == "shim" && reason == "shim") || (mode == "present" && reason == "descriptor") ||
      (mode == "different-value" && reason == "wrong field or result")
    unless correct && s.world.state.reverse == expected do
      throw (IO.userError s!"unexpected throw {reason} after {s.world.state.reverse}")
  | .unknown why _ => throw (IO.userError s!"unmodeled: {why}")
  | _ => throw (IO.userError "unexpected evaluator result")
