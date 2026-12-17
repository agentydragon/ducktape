module

import Operations.Move
import Operations.LegacyHolds
import Operations.MachineExportRead
import Operations.MachineDirectCall
import Operations.HostBranch
import Operations.Graph
import Operations.GraphTrace
import Operations.DeploymentStartup
import EsmSplit.CoreJS.DirectCallSchedule
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.IntrinsicInitializer
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.PrivateCall
import EsmSplit.CoreJS.PrivateChain
import EsmSplit.CoreJS.StateMatch
import EsmSplit.ESTreeUnits
import NativeJs.Input


namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

private def source (body : List CoreJS.Stmt) : Program :=
  { entry := "entry.mjs"
    modules :=
      [{ name := "entry.mjs"
         imports := []
         body := (List.range body.length).zip body
         exports := [("result", "result")] }] }

/-- The graph state of an import-free `entry.mjs`. -/
private def graphSource (text : String) (promises : List HostPromise := []) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init promises "entry.mjs" input)

private def moveIn (state : GraphState) (request : MoveOperation) : Except String GraphState :=
  (state.apply (.move request) []).mapError (·.reason)

private def extract (target : String) (units : List Nat) (importOrder : List String := []) :
    MoveOperation :=
  { source := "entry.mjs", target, units, importOrder := .exact importOrder }

private def checkModule (program : Program) (name : String) (units : List Nat)
    (imports : List Import) : IO Unit := do
  let some m := program.find name | throw (IO.userError s!"missing module {name}")
  unless m.body.map Prod.fst == units do
    throw (IO.userError s!"wrong source units in {name}")
  unless decide (m.imports = imports) do
    throw (IO.userError s!"wrong ordered binding imports in {name}")

private def resultCell (output : Program) : IO Addr := do
  let some [("result", cell)] := exports World.probe output
    | throw (IO.userError "the operation changed the public export")
  let .ok () state := Machine.runProgram World.probe [] 100 output
    | throw (IO.userError "the moved bundle did not complete normally")
  let .ok (.num value) _ := readCell cell state
    | throw (IO.userError "the moved bundle did not publish a number")
  unless value == 7 do
    throw (IO.userError "the moved bundle changed its result")
  return cell

private def checkResult (baseline output : Program) : IO Unit := do
  unless exports World.probe baseline == some [("result", ← resultCell output)] do
    throw (IO.userError "the operation changed the public live cell")

private def reject (state : GraphState) (request : MoveOperation) (reason : String) : IO Unit := do
  match moveIn state request with
  | .error actual =>
    unless actual.startsWith reason do
      throw (IO.userError s!"expected refusal starting with '{reason}', got '{actual}'")
  | .ok _ => throw (IO.userError s!"accepted invalid operation {repr request}")

private def testChain : IO Unit := do
  let input ← graphSource "const a = 7; const b = a; export const result = b;"
  let baseline := input.installed
  let first := extract "a.mjs" [0]
  let second := extract "b.mjs" [1] ["a.mjs"]
  let movedA ← IO.ofExcept (moveIn input first)
  checkModule movedA.layout.installed "a.mjs" [0] []
  checkModule movedA.layout.installed "entry.mjs" [1, 2] [⟨"a.mjs", [("a", "a")]⟩]
  checkResult baseline movedA.layout.installed
  let movedB ← IO.ofExcept (moveIn movedA second)
  checkModule movedB.layout.installed "a.mjs" [0] []
  checkModule movedB.layout.installed "b.mjs" [1] [⟨"a.mjs", [("a", "a")]⟩]
  checkModule movedB.layout.installed "entry.mjs" [2] [⟨"b.mjs", [("b", "b")]⟩]
  unless movedB.layout.installed.evalOrder == ["a.mjs", "b.mjs", "entry.mjs"] do
    throw (IO.userError "wrong module evaluation order")
  checkResult baseline movedB.layout.installed
  let .ordered saved := movedB.layout.proof | throw (IO.userError "the ordered moves discarded their link proof")
  have _exports : SameExports movedB.installed movedB.layout.installed := saved.links.sameExports
  -- Only the entry export changes. Both cells contain 7 and every executable
  -- unit still captures the same addresses.
  let wrong := { movedB.layout.installed with modules := movedB.layout.installed.modules.map fun m =>
    if m.name == movedB.layout.installed.entry then { m with exports := [("result", "b")] } else m }
  if (← resultCell wrong) == (← resultCell movedB.layout.installed) then
    throw (IO.userError "the edit did not retarget the live cell")
  for swaps in [false, true] do
    let .error refusal := checkMoveSchedule [] baseline wrong swaps
      | throw (IO.userError "accepted an export of the wrong live cell")
    unless refusal.reason.startsWith "entry exports do not resolve to the same live cells" do
      throw (IO.userError s!"wrong reason for refusing the retargeted export: {refusal.reason}")
  reject movedA { first with target := "stale.mjs" } "source unit 0 belongs to `a.mjs`"
  reject movedA { second with source := "missing.mjs" } "the operation source `missing.mjs`"
  reject movedA { second with units := [1, 1] } "the operation selects a unit more than once"
  reject movedA { second with units := [] } "the operation must select at least one unit"
  reject movedA { second with units := [7] } "unknown source unit 7"
  reject movedA { second with target := "a.mjs" } "the operation target `a.mjs`"
  for order in [[], ["entry.mjs"], ["a.mjs", "a.mjs"], ["a.mjs", "unused.mjs"]] do
    reject movedA { second with importOrder := .exact order } "dependency import order"

private def testRequestedOrder : IO Unit := do
  let input ← graphSource "const a = 7; const x = 8; const b = a; const y = x; export const result = b;"
  let baseline := input.installed
  let movedA ← IO.ofExcept (moveIn input (extract "a.mjs" [0]))
  let movedX ← IO.ofExcept (moveIn movedA (extract "x.mjs" [1]))
  let movedPair ← IO.ofExcept (moveIn movedX (extract "pair.mjs" [3, 2] ["x.mjs", "a.mjs"]))
  checkModule movedPair.layout.installed "pair.mjs" [2, 3] [⟨"x.mjs", [("x", "x")]⟩, ⟨"a.mjs", [("a", "a")]⟩]
  unless movedPair.layout.installed.evalOrder == ["x.mjs", "a.mjs", "pair.mjs", "entry.mjs"] do
    throw (IO.userError "the requested dependency order did not drive evaluation")
  checkResult baseline movedPair.layout.installed
  if movedPair.layout.proof matches .ordered _ then
    throw (IO.userError "an initializer exchange claimed ordered links")

private def mapRead (getter : Bool) (ref : HostRef) (s : Nat) : Option (HostValue × Nat) :=
    if ref == .binding "Map" then
      if s == 0 then some (.identity "%Map%", s)
      else if getter then some (.identity "%Map%", s + 1)
      else some (.identity "replacement", s)
    else none

/-- The crossed statement either replaces Map or installs an effectful getter
which still returns Map. The binding is native on entry in both cases. -/
private def mutableMap (getter : Bool) : World where
  σ := Nat
  init := 0
  step := fun _ _ _ s => (.unknown "unexpected host call", s)
  talk := fun
    | .run .., _ => (.done (.prim .undef), 1)
    | _, s => (.unknown "unexpected conversation", s)
  hostRef := mapRead getter

private def testCollectionSites : IO Unit := do
  let p := source [.decl .const "result" CollectionKind.map.newExpr, .opaque 1 [] [] [] .world]
  for getter in [false, true] do
    let w := mutableMap getter
    let native? := fun (k : CollectionKind) (s : Nat) =>
      if h : mapRead getter (.binding k.global) s = some (.identity k.identity, s) then
        some (PLift.up h) else none
    let .ok linked ready := CoreJS.link p (initialState w p.regions [])
      | throw (IO.userError "link failed")
    let units := unitsOf linked
    let replay := fun us => replayUnits 32 (CollectionKind.checkSite native?) 0 us ready #[]
    match replay units with
    | .ok ⟨.normal 2 _, #[(0, 0, "Map")], _⟩ => pure ()
    | _ => throw (IO.userError "native Map at the first site should pass")
    match replay units.reverse with
    | .error "unit 0: cannot discharge the native Map lookup at this site" => pure ()
    | _ => throw (IO.userError "moving the lookup after the mutation should fail")

/-- An ordered check can compare two schedules containing the same opaque
provider. Neither that tag nor the installed layout certifies its lowering. -/
private def testOrderedStandIn : IO Unit := do
  let entry := "entry.mjs"
  let dep := "dependency.mjs"
  let main ← IO.ofExcept (NativeJs.resolveSource
    "import { total } from './dependency.mjs'; const scale = 3; export const result = total * scale;")
  let file ← IO.ofExcept (GraphModule.fromAST entry main.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let parsed ← IO.ofExcept (NativeJs.resolveSource "const parts = [, ...[2]]; export const total = 3 * parts[1];")
  let provider ← IO.ofExcept (GraphModule.fromAST dep parsed.program)
  let .error why := input.push provider | throw (IO.userError "lowered an unsupported array hole")
  unless why == "dependency.mjs: statement 0: unsupported array hole" do throw (IO.userError why)
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList)
  let (preview, _) ← IO.ofExcept (input.pushStandIn dep summary)
  match initialized : GraphState.init [] entry preview with
  | .error why => throw (IO.userError why)
  | .ok state =>
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match run : applyKeepGoing step (state, #[]) [.move (extract "scale.mjs" [1])] with
    | (_, refusal :: _) => throw (IO.userError (toString refusal))
    | ((next, _), []) =>
      let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
        | throw (IO.userError "the placement did not retain ordered evidence")
      have _layout := GraphState.applyKeepGoing_checkedLayout initialized run ordered World.probe []
      for p in [state.installed, next.layout.installed] do
        let some m := p.find dep | throw (IO.userError "lost the dependency")
        let [(_, .opaque _ _ _ _ .world)] := m.body | throw (IO.userError "expected a whole-module stand-in")
      let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
      let .error reason := next.checkDeploymentStartup deployment
        | throw (IO.userError "certified startup with a stand-in")
      unless reason == "deployment startup requires a fully lowered graph" do throw (IO.userError reason)

/-- Reversing two side-effect-only imports changes startup order even when the
linked cells, individual statements and public interface still agree. -/
private def testReversedStartupImports : IO Unit := do
  let startup (name : String) (id : Nat) : CoreJS.Module :=
    ⟨name, [], [(id, .opaque id [] [] [] .world)], []⟩
  let graph (a b : String) : Program :=
    ⟨"entry.mjs", [⟨"entry.mjs", [⟨a, []⟩, ⟨b, []⟩], [], []⟩,
      startup "first.mjs" 0, startup "second.mjs" 1]⟩
  let before := graph "first.mjs" "second.mjs"
  let after := graph "second.mjs" "first.mjs"
  -- Each order by itself has a valid link, captures and startup schedule.
  for program in [before, after] do
    let same ← IO.ofExcept (checkProbePair program program)
    let _ ← IO.ofExcept (checkLinkedMove [] same (allowInitializerSwap := true))
  let pair ← IO.ofExcept (checkProbePair before after)
  if (checkLinkedMove [] pair (allowInitializerSwap := true)).isOk then
    throw (IO.userError "accepted reversed startup effects across two original modules")

/-- `Symbol.for` of a string literal is the registry's symbol, which no unit's state decides, so under
`unreplaced-Symbol` either registration of one key can run ahead of a logging prologue. -/
private def testRegistryAhead : IO Unit := do
  let register := StableIntrinsic.unreplacedSymbol.registryExpr "app.element"
  let units : List (Nat × CoreJS.Stmt) :=
    [(0, .expr (.prim .log [.str "prologue"])), (1, .decl .const "a" register), (2, .decl .const "b" register)]
  let exported := [("a", "a"), ("b", "b")]
  let before : Program := ⟨"entry.mjs", [⟨"entry.mjs", [], units, exported⟩]⟩
  for (unit, name) in [(1, "a"), (2, "b")] do
    let target := s!"{name}.mjs"
    let after : Program :=
      ⟨"entry.mjs",
        [⟨"entry.mjs", [⟨target, [(name, name)]⟩], units.filter (·.1 != unit), exported⟩,
          ⟨target, [], units.filter (·.1 == unit), [(name, name)]⟩]⟩
    let pair ← IO.ofExcept (checkProbePair before after)
    match checkLinkedMove [] pair (allowInitializerSwap := true) with
    | .ok _ => throw (IO.userError s!"accepted registration {unit} ahead without a premise")
    | .error why =>
      unless (why.splitOn "may throw ahead").length > 1 do
        throw (IO.userError s!"unexpected refusal of registration {unit}: {why}")
    match checkLinkedMove [.intrinsic .unreplacedSymbol] pair (allowInitializerSwap := true) with
    | .ok _ => pure ()
    | .error why => throw (IO.userError s!"refused registration {unit} ahead of the prologue: {why}")

private abbrev branchWorld (present : Bool) (second : Option Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ trace => (.unknown "unexpected host call", trace)
  talk := fun _ trace => (.unknown "unexpected host conversation", trace)
  hostRef := fun
    | .binding "window", trace => some (.identity "window", trace ++ ["window"])
    | _, _ => none
  hostInObject := (· == "window")
  hostIn := fun
    | "window", "x", trace => some (present, trace ++ ["x"])
    | "window", "y", trace => second.map fun reply => (reply, trace ++ ["y"])
    | _, _, _ => none

/-- Moving the guard preserves the schedule. Moving the continuation instead
exposes a second host observation even when the guard throws. -/
private def testHostBranch : IO Unit := do
  let before := HostBranch.original
  let kept := HostBranch.splitGuard
  let names := HostBranch.names
  let early : Program := ⟨"entry.mjs", [
    ⟨"entry.mjs", [⟨"result.mjs", names⟩], [(0, HostBranch.guardStmt)], names⟩,
    ⟨"result.mjs", [], [(1, HostBranch.result)], names⟩]⟩
  let pair ← IO.ofExcept (checkProbePair before kept)
  let checked ← IO.ofExcept (checkLinkedMove [] pair (allowInitializerSwap := true))
  unless checked.proof.strength == .allOutcomes do
    throw (IO.userError "expected all-outcomes equality for the order-preserving split")
  for p in [before, kept] do
    let some [("result", cell)] := exports World.probe p | throw (IO.userError "missing result")
    for fuel in (List.range 14) ++ [32] do
      for reply in [false, true] do
        match Machine.runProgram (branchWorld false (some reply)) [] fuel p with
        | .fuel => unless fuel < 12 do throw (IO.userError "guard exhausted at its return threshold")
        | .ok () normal =>
          unless fuel >= 12 && normal.region == 0 && normal.world.state == ["window", "x", "window", "y"] &&
              normal.cellAt cell == some ⟨some (.bool reply), false⟩ do
            throw (IO.userError "wrong budget, probe order or export after absent x")
        | _ => throw (IO.userError "absent x must reach the continuation")
      match Machine.runProgram (branchWorld true none) [] fuel p with
      | .fuel => unless fuel < 13 do throw (IO.userError "guard exhausted at its throw threshold")
      | .throw (.str "present") abrupt =>
        unless fuel >= 13 && abrupt.region == 1 && abrupt.world.state == ["window", "x"] &&
            abrupt.cellAt cell == some ⟨none, false⟩ do
          throw (IO.userError "wrong budget or continuation after the throw")
      | _ => throw (IO.userError "present x must throw without an answer for y")
      match Machine.runProgram (branchWorld false none) [] fuel p with
      | .fuel => unless fuel < 12 do throw (IO.userError "missing host answer mistaken for exhaustion")
      | .unknown (.model "unsupported host in y in window") stopped =>
        unless fuel >= 12 && stopped.region == 2 && stopped.world.state == ["window", "x", "window"] &&
            stopped.cellAt cell == some ⟨none, false⟩ do
          throw (IO.userError "lost the state just before the unanswered probe")
      | _ => throw (IO.userError "an unanswered probe must stop the declaration")
  let changed ← IO.ofExcept (checkProbePair before early)
  match checkLinkedMove [] changed (allowInitializerSwap := true) with
  | .ok _ => throw (IO.userError "accepted the second probe ahead of the guard")
  | .error why =>
    unless why.contains "unit 1 may throw ahead" do
      throw (IO.userError s!"unexpected refusal: {why}")
  let some [("result", cell)] := exports World.probe early | throw (IO.userError "missing reordered result")
  let .throw (.str "present") bad := Machine.runProgram (branchWorld true (some true)) [] 32 early
    | throw (IO.userError "the reordered program lost the throw")
  unless bad.world.state == ["window", "y", "window", "x"] && bad.cellAt cell == some ⟨some (.bool true), false⟩ do
    throw (IO.userError "expected the reordered initializer to run before the throw")

private def placementEntry (rows : List (Nat × CoreJS.Stmt)) : Program :=
  ⟨"entry.mjs", [⟨"entry.mjs", [], rows, []⟩]⟩

private def checkClassPlacement (members : String) (cost : Nat) : IO Unit := do
  let graph ← graphSource ("class retained {" ++ members ++ "} const moved = 'marker'; export { moved };")
  let moved ← IO.ofExcept (moveIn graph (extract "moved.mjs" [1]))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  let some ⟨proof⟩ := layout.checkedFor? | throw (IO.userError "lost class proof")
  let .isTrue empty := (inferInstance : Decidable (moved.promises.isEmpty = true))
    | throw (IO.userError "class required a host promise")
  have admitted : HostPromise.Worlds moved.promises World.probe := by
    simp [HostPromise.Worlds, List.isEmpty_iff.mp empty]
  for fuel in [:cost+1] do
    have _same := proof.before World.probe admitted [] fuel
    match beforeJobs World.probe [] fuel moved.layout.installed with
    | .fuel => unless fuel < cost do throw (IO.userError "class exhausted at its threshold")
    | .ok () _ => unless fuel == cost do throw (IO.userError "class completed early")
    | _ => throw (IO.userError "unexpected class outcome")
  let [cls, _] := unitsOf original.link.linked | throw (IO.userError "missing class")
  if !members.isEmpty then
    let some binding := cls.env.vars.lookup "retained" | throw (IO.userError "missing class binding")
    let .ok () final := beforeJobs World.probe [] cost moved.installed | throw (IO.userError "class stopped")
    let some (.obj c) := (final.cellAt binding).bind Binding.value | throw (IO.userError "missing constructor")
    let some ctor := final.objAt c | throw (IO.userError "missing constructor object")
    let some (.data (.num n) true true true) := ctor.props.lookup (PropertyKey.str "limit") | throw (IO.userError "missing field")
    unless n == 3 do throw (IO.userError "wrong static initializer value")
    let some (.data (.obj addr) ..) := ctor.props.lookup (PropertyKey.str "prototype") | throw (IO.userError "missing prototype")
    let some proto := final.objAt addr | throw (IO.userError "missing prototype object")
    let some (.accessor (.obj _) .undef false true) := proto.props.lookup (PropertyKey.str "size")
      | throw (IO.userError "wrong getter descriptor")
    let some (.data (.obj _) true false true) := proto.props.lookup (PropertyKey.str "run")
      | throw (IO.userError "wrong method descriptor")
  let ready := original.link.ready
  let missing := {ready with heap := ready.heap.extract 0 (cls.id+1)}
  if (MachineDeclaration.baseClass? missing cls).isSome then
    throw (IO.userError "accepted a missing class allocation region")

private def testClassPlacement : IO Unit := do
  checkClassPlacement "" 6
  let methods := " get size() { return 1; } run() { return 'run'; }"
  checkClassPlacement ("static limit = 3;" ++ methods) 18
  let changed ← graphSource ("class retained { static limit = moved;" ++ methods ++
    " } const moved = 'marker'; export { moved };")
  let linked ← IO.ofExcept changed.originalLink
  let [effect, _] := unitsOf linked.link.linked | throw (IO.userError "missing static initializer")
  if (MachineDeclaration.baseClass? linked.link.ready effect).isSome then
    throw (IO.userError "accepted a static read as a literal")
  if (moveIn changed (extract "moved.mjs" [1])).isOk then
    throw (IO.userError "moved a write ahead of a static read in the TDZ")

private def testInitializerPlacement : IO Unit := do
  let seed : Nat × CoreJS.Stmt := (0, .decl .const "seed" (.num 7))
  let moved : Nat × CoreJS.Stmt := (1, .decl .const "moved" (.num 9))
  let result := fun rhs => (2, CoreJS.Stmt.decl .const "result" rhs)
  let source := fun rhs => placementEntry [seed, moved, result rhs]
  let target := fun rhs => placementEntry [seed, result rhs, moved]
  -- Keep the cut fixed. Independently change the value read by the
  -- alias or the untouched suffix after the displaced declarations.
  let last := fun n => (3, CoreJS.Stmt.decl .const "last" (.num n))
  let original := placementEntry [seed, moved, result (.var "seed"), last 1]
  for (n, tail) in [(7, 1), (8, 1), (7, 2)] do
    let candidate := placementEntry [(0, .decl .const "seed" (.num n)), result (.var "seed"), moved, last tail]
    let pair ← IO.ofExcept (checkProbePair original candidate)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let boundary : Thunk (Option (PLift (MachineFamily.Boundary pair))) := Thunk.mk fun _ => do
      let ⟨empty, _, exported⟩ ← (checkLinkBoundary pair rows).toOption
      return ⟨exported, empty⟩
    let joint := JointDecision.lexical? work boundary
    unless joint.isSome == (n == 7 && tail == 1) do throw (IO.userError "wrong lexical exchange")
    if let some placed := joint then
      for fuel in [0, 1, 2, 3, 4] do
        have _before := placed.saved.checked.before World.probe trivial [] fuel
        have _same := placed.runs World.probe trivial [] fuel
        match runUnits fuel rows.after.units (linkState World.probe [] pair.before.ready) with
        | .fuel => unless fuel < 2 do throw (IO.userError "alias exhausted at two")
        | .ok () _ => unless fuel ≥ 2 do throw (IO.userError "alias completed too early")
        | _ => throw (IO.userError "unexpected alias outcome")
  for (rhs, fuel) in [(CoreJS.Expr.var "seed", 4), (.obj [], 6), (.arr [], 6),
      (.arr [.num 1, .num 2], 14)] do
    let pair ← IO.ofExcept (checkProbePair (source rhs) (target rhs))
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral .allOutcomes _ (.machine proof) := checked.proof
      | throw (IO.userError "initializer exchange did not retain a machine schedule")
    let some (_, env) := pair.after.linked.head? | throw (IO.userError "missing entry")
    let some dest := env.vars.lookup "result" | throw (IO.userError "missing result")
    let ready := pair.after.ready
    let cells := ready.cells.modify dest.region (fun row => row.extract 0 dest.index)
    if (MachinePrefix.prefixBudget? {ready with cells} (unitsOf pair.after.linked)).isSome then
      throw (IO.userError "accepted a missing destination cell")
    have _same := proof.before World.probe [] fuel
    let .fuel := beforeJobs World.probe [] (fuel - 1) (target rhs)
      | throw (IO.userError "initializer completed below its threshold")
    let .ok () final := beforeJobs World.probe [] fuel (target rhs)
      | throw (IO.userError "initializer did not complete at its threshold")
    match rhs with
    | .obj _ | .arr _ =>
      let some (.obj addr) := (final.cellAt dest).bind Binding.value
        | throw (IO.userError "missing allocated object")
      unless (final.objAt addr).isSome do throw (IO.userError "dangling object")
    | _ =>
      unless (final.cellAt dest).bind Binding.value == some (.num 7) do
        throw (IO.userError "wrong alias value")
  -- Keep the binding and remove only the allocation region. The machine
  -- exhausts before allocation, then stops as soon as it attempts it.
  let linked ← IO.ofExcept (checkLink (target (.obj [])))
  let [_, object, _] := unitsOf linked.linked | throw (IO.userError "missing object row")
  let missing := {linked.ready with heap := linked.ready.heap.extract 0 (object.id+1)}
  if (MachineDeclaration.literalObject? missing object).isSome then
    throw (IO.userError "accepted an absent allocation region")
  let .fuel := Machine.runUnits 1 [object] missing | throw (IO.userError "allocated too early")
  let .unknown (.model "model: no such region") _ := Machine.runUnits 2 [object] missing
    | throw (IO.userError "misclassified a missing region as exhaustion")
  for rhs in [CoreJS.Expr.var "moved", .arr [.var "moved", .num 2], .obj [.init (.str "x") (.var "moved")]] do
    let pair ← IO.ofExcept (checkProbePair (source rhs) (target rhs))
    if (checkLinkedMove [] pair true).isOk then
      throw (IO.userError "moved a read before its initializer")
  let changed ← IO.ofExcept (checkProbePair (source (.obj [])) (target (.obj [.init (.str "x") (.num 7)])))
  if (MachineFamily.checkPair (MachineFamily.prepare changed (OrderedMachine.scheduleRows changed)) []).isOk then
    throw (IO.userError "accepted a changed object")

private def testConstantPlacement : IO Unit := do
  let marker : Nat × CoreJS.Stmt := (1, .decl .const "marker" (.str "moved"))
  let call : Nat × CoreJS.Stmt := (2, .decl .const "result" (.call (.var "make") []))
  let program := fun rhs (rows : List (Nat × CoreJS.Stmt)) =>
    placementEntry ((0, .funDecl (.mk (.fixed "make") .normal false [] [.ret rhs] none)) :: rows)
  for (left, right) in [([call, marker], [marker, call]), ([marker, call], [call, marker])] do
    let source := program (.num 1) left
    let target := program (.num 1) right
    let pair ← IO.ofExcept (checkProbePair source target)
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral .allOutcomes _ (.machine proof) := checked.proof
      | throw (IO.userError "constant call did not retain an all-fuel machine proof")
    let some (_, env) := pair.after.linked.head? | throw (IO.userError "missing entry")
    let some result := env.vars.lookup "result" | throw (IO.userError "missing call result")
    for fuel in [0, 1, 4, 12] do
      have _ := proof.before World.probe [] fuel
      let .fuel := beforeJobs World.probe [] fuel target | throw (IO.userError "constant call returned early")
    let .ok () final := beforeJobs World.probe [] 13 target | throw (IO.userError "constant call failed at its bound")
    unless (final.cellAt result).bind Binding.value == some (.num 1) do
      throw (IO.userError "wrong constant result")
    let changed ← IO.ofExcept (checkProbePair (program (.var "marker") left) (program (.var "marker") right))
    if let .ok accepted := checkLinkedMove [] changed true then
      if accepted.proof.strength == .allOutcomes then
        throw (IO.userError "accepted a callee reading the displaced binding")

private def testSavedCallPlacement : IO Unit := do
  let function : Nat × CoreJS.Stmt := (0, .funDecl (.mk (.fixed "make") .normal false [] [.ret (.num 1)] none))
  let save : Nat × CoreJS.Stmt := (1, .decl .const "alias" (.var "make"))
  let marker : Nat × CoreJS.Stmt := (2, .decl .const "marker" (.str "moved"))
  let call : Nat × CoreJS.Stmt := (3, .decl .const "result" (.call (.var "alias") []))
  for (left, right) in [([call, marker], [marker, call]), ([marker, call], [call, marker])] do
    let source := placementEntry ([function, save] ++ left)
    let target := placementEntry ([function, save] ++ right)
    let pair ← IO.ofExcept (checkProbePair source target)
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral .allOutcomes _ (.machine _) := checked.proof
      | throw (IO.userError "saved call fell back to a bounded startup check")
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let some (saved, ⟨exchange⟩) := ConstantCallPlacement.check? work (Thunk.mk fun _ => some ⟨exported, empty⟩)
      | throw (IO.userError "copied callee and marker not certified")
    have _ := saved.extendRuns (fun w _ => exchange.runs w) World.probe trivial []
    let some (_, env) := pair.after.linked.head? | throw (IO.userError "missing entry")
    let some supplier := env.vars.lookup "make" | throw (IO.userError "missing supplier")
    let some alias := env.vars.lookup "alias" | throw (IO.userError "missing alias")
    let some result := env.vars.lookup "result" | throw (IO.userError "missing result")
    let .fuel := beforeJobs World.probe [] 12 target | throw (IO.userError "saved call completed early")
    let .ok () final := beforeJobs World.probe [] 13 target | throw (IO.userError "saved call failed")
    let some (.obj fn) := (final.cellAt supplier).bind Binding.value | throw (IO.userError "lost closure")
    unless (final.cellAt alias).bind Binding.value == some (.obj fn) &&
        (final.cellAt result).bind Binding.value == some (.num 1) do
      throw (IO.userError "saved closure identity or call result changed")

    -- Capturing a different callable is observable: one order hits the TDZ,
    -- the other reads the literal that just initialized marker.
    let reader : Nat × CoreJS.Stmt := (0, .funDecl (.mk (.fixed "make") .normal false [] [.ret (.var "marker")] none))
    let changed ← IO.ofExcept (checkProbePair (placementEntry ([reader, save] ++ left))
      (placementEntry ([reader, save] ++ right)))
    if let .ok accepted := checkLinkedMove [] changed true then
      if accepted.proof.strength == .allOutcomes then
        throw (IO.userError "certified a saved callee which reads the displaced binding")

private def testWriteBeforeCallPlacement : IO Unit := do
  let marker := "const moved = 'marker';"
  let call := "const retained = make();"
  for (rows, units) in [(call ++ marker, [1,2,4]), (marker ++ call, [0,1,2,4])] do
    let text := "function make(){ return 1; } let count=0; count=2;" ++ rows ++ "export { count, retained, moved };"
    let graph ← graphSource text
    let moved ← IO.ofExcept (moveIn graph (extract "moved.mjs" units))
    let .behavioral .allOutcomes _ (.machine proof) := moved.layout.proof
      | throw (IO.userError "lost the checked call placement after a separate assignment")
    let p := moved.layout.installed
    let link ← IO.ofExcept (checkLink p)
    let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
    let some count := cells.lookup "count" | throw (IO.userError "missing count export")
    let some result := cells.lookup "retained" | throw (IO.userError "missing call export")
    let .fuel := beforeJobs World.probe [] 12 p | throw (IO.userError "call completed early")
    let .ok () final := beforeJobs World.probe [] 13 p | throw (IO.userError "call after assignment failed")
    unless (final.cellAt count).bind Binding.value == some (.num 2) &&
        (final.cellAt result).bind Binding.value == some (.num 1) do
      throw (IO.userError "assignment or function result lost in placement")
    let [init, write, _, _] := OrderedMachine.active link | throw (IO.userError "wrong active prefix")
    let .ok () first := Machine.runUnits 4 [init] link.ready | throw (IO.userError "count not initialized")
    let .fuel := Machine.runUnits 7 [write] first | throw (IO.userError "assignment returned early")
    let .ok () second := Machine.runUnits 8 [write] first | throw (IO.userError "assignment failed at its bound")
    unless (second.cellAt count).bind Binding.value == some (.num 2) do
      throw (IO.userError "assignment wrote the wrong cell")
    have _ := proof.before World.probe [] 13
  let changed ← graphSource ("function make(){ return 1; } make=()=>moved;" ++ call ++ marker ++ "export { moved, retained };")
  if let .ok moved := moveIn changed (extract "moved.mjs" [3]) then
    if moved.layout.proof.strength == .allOutcomes then
      throw (IO.userError "reused a callee before its replacement")

  -- This prefix passes the literal-assignment check. Dispatch must inspect
  -- its post-state: treating the original hoisted closure as live masks the throw.
  let fn : Nat × CoreJS.Stmt := (0, .funDecl (.mk (.fixed "make") .normal false [] [.ret (.num 1)] none))
  let replace : Nat × CoreJS.Stmt := (1, .expr (.assign (.var "make") (.num 0)))
  let invoke : Nat × CoreJS.Stmt := (2, .decl .const "result" (.call (.var "make") []))
  let mark : Nat × CoreJS.Stmt := (3, .decl .const "marker" (.str "moved"))
  let pair ← IO.ofExcept (checkProbePair (placementEntry [fn, replace, invoke, mark])
    (placementEntry [fn, replace, mark, invoke]))
  let rows := OrderedMachine.scheduleRows pair
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  if (ConstantCallPlacement.check? (MachineFamily.prepare pair rows)
      (Thunk.mk fun _ => some ⟨exported, empty⟩)).isSome then
    throw (IO.userError "reused the hoisted closure after assigning a number to its binding")
  for (link, first) in [(pair.before.linked, false), (pair.after.linked, true)] do
    let some (_, env) := link.head? | throw (IO.userError "missing module environment")
    let some dst := env.vars.lookup "marker" | throw (IO.userError "missing marker")
    let some supplier := env.vars.lookup "make" | throw (IO.userError "missing supplier")
    let .throw _ stopped := Machine.runUnits 32 (unitsOf link) pair.before.ready
      | throw (IO.userError "calling the numeric replacement did not throw")
    unless (stopped.cellAt supplier).bind Binding.value == some (.num 0) &&
        (stopped.cellAt dst).bind Binding.value == (if first then some (.str "moved") else none) do
      throw (IO.userError "lost the state at the failed call")

/-- The dense fallback also accepts these installed graphs. Check that the
actual rows, not just the hand-built units, reach the joint decision. -/
private def checkInstalledCopy {p q : Program} (pair : CheckedProbePair p q)
    (rows : OrderedMachine.ScheduleRows pair) (plan : Option (List Nat)) : IO Unit := do
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let work := MachineFamily.prepare pair rows
  unless (DenseDecision.joint? [.nativeArrayIteration] work plan ⟨exported, empty⟩).isSome do
    throw (IO.userError "installed dense copy missed the joint placement")

private def testSpreadPlacement : IO Unit := do
  -- ArrayAccumulation copies a live producer. The generic pivot also
  -- accepts this layout, so check the direct rule on the installed pair.
  let native := [HostPromise.nativeArrayIteration]
  let request := extract "early.mjs" [0, 2]
  let graph ← graphSource
    "const xs = [\"a\"]; const marker = 7; const copy = [...xs]; export { copy, marker };" native
  let moved ← IO.ofExcept (moveIn graph request)
  let pair ← IO.ofExcept (checkProbePair graph.installed moved.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let plan := Thunk.mk fun _ => ExactProjectedSwap.scriptFor rows.before.units rows.after.units
  let initial := StateMatch.probe pair.before.ready pair.after.ready
  unless (checkDensePlacement? native pair rows initial plan).isSome do
    throw (IO.userError "missed the direct dense marker exchange")
  checkInstalledCopy pair rows plan.get
  if (checkDensePlacement? [] pair rows initial plan).isSome then
    throw (IO.userError "used native iteration without its promise")
  let .behavioral .allOutcomes _ (.machine _) := moved.layout.proof
    | throw (IO.userError "discarded the native marker exchange")
  let changed ← graphSource
    "const xs = [\"a\"]; xs[0] = \"b\"; const copy = [...xs]; export { copy };" native
  if (moveIn changed request).isOk then
    throw (IO.userError "moved a spread before its producer's write")
  -- ArrayAccumulation still allocates when the expression result is discarded.
  let text := "const empty = []; [\"retained\"]; const copy = [...empty]; export { copy };"
  let request := extract "early.mjs" [0, 2]
  let graph ← graphSource text [.nativeArrayIteration]
  let moved ← IO.ofExcept (moveIn graph request)
  for (src, dst) in [(graph.installed, moved.layout.installed), (moved.layout.installed, graph.installed)] do
    let pair ← IO.ofExcept (checkProbePair src dst)
    let rows := OrderedMachine.scheduleRows pair
    let plan := Thunk.mk fun _ => ExactProjectedSwap.scriptFor rows.before.units rows.after.units
    let initial := StateMatch.probe pair.before.ready pair.after.ready
    unless (checkDensePlacement? native pair rows initial plan).isSome do
      throw (IO.userError "missed the discarded array exchange")
    checkInstalledCopy pair rows plan.get
    if (checkDensePlacement? native pair rows initial (Thunk.mk fun _ => some [0])).isSome then
      throw (IO.userError "accepted a script moving the table instead of its copy")
    -- The same installed exchange finishes at different bounds in the two
    -- interpreters. Check the last exhaustion and first completion in both orders.
    let .fuel := CoreJS.runProgram World.probe [] 3 dst | throw (IO.userError "copy completed at depth 3")
    let .ok () _ := CoreJS.runProgram World.probe [] 4 dst | throw (IO.userError "copy exhausted at depth 4")
    let .fuel := beforeJobs World.probe [] 9 dst | throw (IO.userError "copy completed at 9 machine ticks")
    let .ok () _ := beforeJobs World.probe [] 10 dst | throw (IO.userError "copy exhausted at 10 machine ticks")
  let .behavioral .allOutcomes _ (.machine checkpoint) := moved.layout.proof
    | throw (IO.userError "missing installed spread checkpoint")
  have _exports : SameExports moved.installed moved.layout.installed := checkpoint.sameExports
  for fuel in [0, 1] do
    have _same := checkpoint.before World.probe [] fuel
    let .fuel := beforeJobs World.probe [] fuel moved.layout.installed
      | throw (IO.userError "spread completed before its first allocation")
  if (moveIn (← graphSource text) request).isOk then
    throw (IO.userError "moved an installed spread without native iteration")
  let table : Nat × CoreJS.Stmt := (0, .decl .const "table" (.arr []))
  let keep : Nat × CoreJS.Stmt := (1, .expr (.arr [.str "retained"]))
  let copy : Nat × CoreJS.Stmt := (2, .decl .const "copy" (.arr [.spreadArg (.var "table")]))
  -- Even a discarded array can read the copy in its temporal dead zone.
  let read := (1, CoreJS.Stmt.expr (.arr [.var "copy"]))
  let unsafeRead ← IO.ofExcept (checkProbePair (placementEntry [table, read, copy])
    (placementEntry [table, copy, read]))
  let unsafeRows := OrderedMachine.scheduleRows unsafeRead
  let unsafePlan := Thunk.mk fun _ => ExactProjectedSwap.scriptFor unsafeRows.before.units unsafeRows.after.units
  if (checkDensePlacement? native unsafeRead unsafeRows
      (StateMatch.probe unsafeRead.before.ready unsafeRead.after.ready) unsafePlan).isSome then
    throw (IO.userError "discarded array read the copy before initialization")
  let pair ← IO.ofExcept (checkProbePair (placementEntry [table, keep, copy]) (placementEntry [table, copy, keep]))
  let checked ← IO.ofExcept (checkLinkedMove [.nativeArrayIteration] pair true)
  let .behavioral .allOutcomes _ (.machine _) := checked.proof
    | throw (IO.userError "lost the exact spread checkpoint during placement")
  if let .ok other := checkLinkedMove [] pair true then
    if other.proof.strength == .allOutcomes then
      throw (IO.userError "certified a spread exchange without native iteration")
  let publish := fun body name => Program.mk "entry.mjs" [⟨"entry.mjs", [], body, [("copy", name)]⟩]
  let wrong ← IO.ofExcept (checkProbePair (publish [table, keep, copy] "copy") (publish [table, copy, keep] "table"))
  if (checkLinkedMove [.nativeArrayIteration] wrong true).isOk then
    throw (IO.userError "accepted the producer's cell instead of the spread copy")

private def checkObjectPlacement (props : String) (expected : Float) : IO Unit := do
  let graph ← graphSource ("const retained = {" ++ props ++ "}; const moved = 'marker'; export { moved };")
  let moved ← IO.ofExcept (moveIn graph (extract "moved.mjs" [1]))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  let some ⟨proof⟩ := layout.checkedFor? | throw (IO.userError "lost object placement proof")
  let .isTrue empty := (inferInstance : Decidable (moved.promises.isEmpty = true))
    | throw (IO.userError "object placement required a host promise")
  have admitted : HostPromise.Worlds moved.promises World.probe := by
    simp [HostPromise.Worlds, List.isEmpty_iff.mp empty]
  for fuel in [:24] do
    have _same := proof.before World.probe admitted [] fuel
    let .fuel := beforeJobs World.probe [] fuel moved.layout.installed
      | throw (IO.userError "object completed before all three properties")
  let .ok () final := beforeJobs World.probe [] 24 moved.layout.installed
    | throw (IO.userError "object exhausted at its threshold")
  let [row, _] := unitsOf original.link.linked | throw (IO.userError "missing object row")
  let some dest := row.env.vars.lookup "retained" | throw (IO.userError "missing binding")
  let some (.obj a) := (final.cellAt dest).bind Binding.value | throw (IO.userError "missing object")
  let some o := final.objAt a | throw (IO.userError "dangling object")
  unless o.props.lookup (PropertyKey.str "x") == some (.data (.num expected) true true true) &&
      o.props.lookup (PropertyKey.str "flag") == some (.data (.bool true) true true true) do
    throw (IO.userError "object writes lost their value, order or descriptor")
  let missing := {original.link.ready with heap := original.link.ready.heap.extract 0 (row.id+1)}
  if (MachineObject.check? missing row).isSome then
    throw (IO.userError "accepted properties with no allocation region")

private def testObjectPlacement : IO Unit := do
  checkObjectPlacement "x: 1, flag: true, x: 2" 2
  checkObjectPlacement "x: 2, flag: true, x: 1" 1
  let graph ← graphSource "const retained = {x: moved}; const moved = 'marker'; export { moved };"
  let linked ← IO.ofExcept graph.originalLink
  let [effect, _] := unitsOf linked.link.linked | throw (IO.userError "missing object initializer")
  if (MachineObject.check? linked.link.ready effect).isSome then
    throw (IO.userError "accepted a property read as a literal")
  if (moveIn graph (extract "moved.mjs" [1])).isOk then
    throw (IO.userError "moved a write ahead of an object read in the TDZ")

/-- The early-initializer reader captures the live cell, not the value of item
at function creation. Only the reader row is part of this ordinary prefix. -/
private def testReaderObject : IO Unit := do
  let graph ← graphSource ("var box = {read: () => item}; var aux = new RegExp('x');" ++
    " var item = /tag/; export {box, aux, item};")
  let linked ← IO.ofExcept graph.originalLink
  let reader :: _ := unitsOf linked.link.linked | throw (IO.userError "missing reader")
  let ready := linked.link.ready
  let some plan := MachinePrefix.prefixBudget? ready [reader] false
    | throw (IO.userError "lost the reader object budget")
  unless plan.threshold == 12 do throw (IO.userError "wrong reader threshold")
  for n in [:12] do
    let .fuel := Machine.runUnits n [reader] ready | throw (IO.userError "reader completed early")
  let .ok () final := Machine.runUnits 12 [reader] ready | throw (IO.userError "reader exhausted")
  let some box := reader.env.vars.lookup "box" | throw (IO.userError "missing box")
  let some item := reader.env.vars.lookup "item" | throw (IO.userError "missing item")
  for s in [plan.next, final] do
    let some (.obj a) := (s.cellAt box).bind Binding.value | throw (IO.userError "unbound box")
    let some o := s.objAt a | throw (IO.userError "missing object")
    let some (.data (.obj fn) true true true) := o.props.lookup (PropertyKey.str "read")
      | throw (IO.userError "missing reader property")
    let some (.closure _ closed []) := (s.objAt fn).bind Obj.code
      | throw (IO.userError "reader is not a closure")
    unless closed.vars.lookup "item" == some item do throw (IO.userError "lost captured cell")
  let cells := ready.cells.modify box.region (·.modify box.index fun b => { b with mutable := false })
  if (MachineObject.check? {ready with cells} reader).isSome then
    throw (IO.userError "accepted a var write to an immutable destination")

private def testRegExpPlacement : IO Unit := do
  let graph ← graphSource "const retained = /a/; const moved = \"marker\"; export { moved };"
  let moved ← IO.ofExcept (moveIn graph (extract "moved.mjs" [1]))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  let some ⟨proof⟩ := layout.checkedFor?
    | throw (IO.userError "lost the machine proof for a regexp literal")
  let .isTrue empty := (inferInstance : Decidable (moved.promises.isEmpty = true))
    | throw (IO.userError "regexp literal required a host promise")
  have admitted : HostPromise.Worlds moved.promises World.probe := by
    simp [HostPromise.Worlds, List.isEmpty_iff.mp empty]
  for fuel in [0, 1, 2, 3, 4] do
    have _same := proof.before World.probe admitted [] fuel
    match beforeJobs World.probe [] fuel moved.layout.installed with
    | .fuel => unless fuel < 4 do throw (IO.userError "regexp allocation exhausted at four ticks")
    | .ok () _ => unless fuel == 4 do throw (IO.userError "regexp allocation completed early")
    | _ => throw (IO.userError "unexpected regexp outcome")
  let [regex, _] := unitsOf original.link.linked | throw (IO.userError "missing regexp row")
  let ready := original.link.ready
  let missing := {ready with heap := ready.heap.extract 0 (regex.id+1)}
  if (MachineDeclaration.literalObject? missing regex).isSome then
    throw (IO.userError "certified regexp allocation without its region")

private def testDiscardedArrayPrefix : IO Unit := do
  -- The exchange follows the allocation. Neither declaration uses its result.
  let graph ← graphSource "[1]; const a = 2; const b = 3; export { a, b };"
  let moved ← IO.ofExcept (moveIn graph (extract "early.mjs" [0, 2]))
  let .behavioral .allOutcomes _ (.machine checkpoint) := moved.layout.proof
    | throw (IO.userError "lost the machine proof after a discarded literal array")
  for fuel in [0, 1, 9] do
    have _same := checkpoint.before World.probe [] fuel
    let .fuel := beforeJobs World.probe [] fuel moved.layout.installed
      | throw (IO.userError "discarded array completed below its allocation threshold")
  let .ok () _ := beforeJobs World.probe [] 10 moved.layout.installed
    | throw (IO.userError "discarded array did not complete at its allocation threshold")
  -- Discarding the result of a spread still invokes the iterator.
  let spread ← graphSource "const xs = [\"x\"]; [...xs];"
  let linked ← IO.ofExcept (checkLink spread.installed)
  let rows := unitsOf linked.linked
  unless (MachinePrefix.prefixBudget? linked.ready rows true).isSome do
    throw (IO.userError "missing native discarded spread budget")
  if (MachinePrefix.prefixBudget? linked.ready rows false).isSome then
    throw (IO.userError "accepted a discarded spread without native iteration")

/-- Advancing an allocation across a discarded number uses the real linked
machine budget, even though the evaluator's generic pivot reports less. -/
private def testAllocationPivot : IO Unit := do
  let move := extract "early.mjs" [1]
  let graph ← graphSource "7; const box = {}; export { box };"
  let moved ← IO.ofExcept (moveIn graph move)
  let .behavioral level _ (.machine machine) := moved.layout.proof
    | throw (IO.userError "allocation pivot did not retain its machine proof")
  if level == .allOutcomes then
    throw (IO.userError "changed the evaluator strength of the pivot")
  let d := moved.startupDisplay
  for fuel in [0, 1, 3, 4, 5, 6] do
    have _same := machine.before World.probe d fuel
    match beforeJobs World.probe d fuel moved.layout.installed with
    | .fuel => unless fuel < 6 do throw (IO.userError "allocation exhausted at six ticks")
    | .ok () _ => unless fuel == 6 do throw (IO.userError "allocation finished too early")
    | _ => throw (IO.userError "unexpected allocation outcome")
  let deployment : WindowDeployment := {window := {}, startup := {}, checkStartup := true, json := .null}
  let startup ← IO.ofExcept (moved.checkDeploymentStartup deployment)
  unless (SyntaxMatch.programEq startup.candidate moved.layout.installed).isSome do
    throw (IO.userError "deployment checked a different allocation layout")
  let stop ← graphSource "throw 7; const box = {};"
  let shifted ← IO.ofExcept (moveIn stop move)
  if shifted.layout.proof matches .behavioral _ _ (.machine _) then
    throw (IO.userError "certified different heaps at a throw")

/-- A throw hides the extra private initialization only if it cannot
observe that binding. Neither outcome permits an exact placement. -/
private def testPrivatePivot : IO Unit := do
  let init : Nat × CoreJS.Stmt := (1, .decl .const "hidden" (.bool true))
  let schedules := fun (value : CoreJS.Expr) =>
    let stop : Nat × CoreJS.Stmt := (0, .throw value)
    (placementEntry [stop, init], placementEntry [init, stop])
  let (before, after) := schedules (.str "interrupted")
  let pair ← IO.ofExcept (checkProbePair before after)
  let checked ← IO.ofExcept (checkLinkedMove [] pair true)
  unless checked.proof.strength != .allOutcomes && checked.allOutcomesFailure.isSome do
    throw (IO.userError "a weak pivot erased the exact exchange refusal")
  if checked.proof matches .behavioral _ _ (.machine _) then
    throw (IO.userError "retained an exact checkpoint for a private write across a throw")
  let some (_, env) := pair.before.linked.head? | throw (IO.userError "missing entry")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private cell")
  let .throw (.str "interrupted") a := Machine.runProgram World.probe [] 32 before
    | throw (IO.userError "source failed to throw")
  let .throw (.str "interrupted") b := Machine.runProgram World.probe [] 32 after
    | throw (IO.userError "candidate failed to throw")
  unless a.cellAt hidden == some ⟨none, false⟩ && b.cellAt hidden == some ⟨some (.bool true), false⟩ do
    throw (IO.userError "expected the private cell to differ at the throw")
  let (read, early) := schedules (.var "hidden")
  let observed ← IO.ofExcept (checkProbePair read early)
  if (checkLinkedMove [] observed true).isOk then
    throw (IO.userError "accepted a pivot changing a TDZ error into a Boolean throw")

private def testChangedCachedBindings : IO Unit := do
  let before := source [.decl .const "stale" (.num 1)]
  let after := source [.decl .const "result" (.num 7)]
  let checked ← IO.ofExcept (checkLinkCached after (BindingCache.ofProgram before))
  let [(_, env)] := checked.linked | throw (IO.userError "expected one linked module")
  unless (env.vars.lookup "result").isSome && (env.vars.lookup "stale").isNone do
    throw (IO.userError "candidate link used the cached declarations for different syntax")

private def testDirectCallContinuation : IO Unit := do
  let exported := [("live", "live")]
  let hostNames := [("host", "host"), ("callback", "callback")]
  let pre : List (Nat × CoreJS.Stmt) :=
    [(0, .decl .let_ "live" (.bool false)),
     (1, .funDecl (.mk (.fixed "callback") .normal false []
       [.expr (.assign (.var "live") (.bool true)), .ret (.var "live")])),
     (2, .funDecl (.opaque (.fixed "host") .normal false 1 2 0 [] (.refused "test host")))]
  let tail (afterCall : Expr) : List (Nat × CoreJS.Stmt) :=
    [(3, .decl .const "reply" (.call (.var "host") [.var "callback"])), (4, .throw afterCall)]
  let before : Program := ⟨"entry", [⟨"entry", [], pre ++ tail (.var "reply"), exported⟩]⟩
  let split (afterCall : Expr) : Program := ⟨"entry", [
    ⟨"provider", [], pre, exported ++ hostNames⟩,
    ⟨"entry", [⟨"provider", exported ++ hostNames⟩], tail afterCall, exported⟩]⟩
  let kept := split (.var "reply")
  let changed := split (.bool false)
  let pair ← IO.ofExcept (checkProbePair before kept)
  let checked ← IO.ofExcept (checkLinkedMove [] pair)
  have _openCalls := checked.orderedLinks.directCalls
  -- The callback is still a bound name, but resolves to the host's cell.
  let retargeted : Program := { kept with modules := kept.modules.map fun m =>
    if m.name != "entry" then m else
      { m with imports := [⟨"provider", exported ++ [("host", "host"), ("host", "callback")]⟩] } }
  let changedCapture ← IO.ofExcept (checkProbePair before retargeted)
  if (checkLinkedMove [] changedCapture).isOk then
    throw (IO.userError "accepted the callback resolved to a different live cell")
  let mismatch ← IO.ofExcept (checkProbePair before changed)
  if (checkLinkedMove [] mismatch).isOk then
    throw (IO.userError "accepted a changed use of the host reply")
  -- The machine also spends ticks entering the callback and running its body.
  let n := 85
  let reenter (fuel : Nat) : Call World.probe := fun f receiver args => do
    let (.obj _, .undef, [callback]) := (f, receiver, args) | unknown "unexpected call"
    Machine.call fuel callback .undef []
  for (p, expected) in [(before, true), (kept, true), (changed, false)] do
    let .unknown (.model "deferred function host: test host") _ := Machine.runProgram World.probe [] (n + 15) p
      | throw (IO.userError "expected the machine to stop at host")
    let linked ← IO.ofExcept (checkLink p)
    let ⟨site, reached⟩ ← IO.ofExcept (MachineDirectCall.locate linked n 1)
    have _program := reached.program
    let atCall := site.atCall
    let .throw .null immediate := site.resume (.throw .null atCall)
      | throw (IO.userError "the suffix ran after an immediate throw")
    let result := reenter (MachineSites.Kind.dispatch .lexical n) site.callee .undef [site.argument] atCall
    let (reply, written) ← match result with
      | .ok v s => pure (v, s)
      | .fuel => throw (IO.userError "the callback exhausted its machine budget")
      | _ => throw (IO.userError "the callback did not return its write")
    let .throw .null abrupt := site.resume (.throw .null written)
      | throw (IO.userError "an abrupt reply reached the suffix")
    let .throw (.bool thrown) resumed := site.resume (.ok reply written)
      | throw (IO.userError "a reentrant reply did not reach the suffix")
    unless thrown == expected do throw (IO.userError "wrong suffix value after reentry")
    unless immediate.cellAt site.result == some ⟨none, false⟩ &&
        abrupt.cellAt site.result == some ⟨none, false⟩ &&
        resumed.cellAt site.result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "only a returned reply should initialize the result")
    let some [("live", cell)] := exports World.probe p | throw (IO.userError "missing live export")
    let .ok (.bool false) _ := readCell cell atCall | throw (IO.userError "callback ran before dispatch")
    let .ok (.bool false) _ := readCell cell immediate | throw (IO.userError "immediate throw ran the callback")
    let .ok (.bool true) _ := readCell cell abrupt | throw (IO.userError "throw lost the live write")
    let .ok (.bool true) _ := readCell cell resumed | throw (IO.userError "resumption lost the live write")

section

open CoreJS.HoistedFunctionLink

private structure ReachedRegistration (p : Program) where
  site : TerminalCall
  rest : List LinkedUnit
  state : State World.probe
  hidden : Addr
  hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 rest) state

private def reachRegistration (p : Program) : IO (ReachedRegistration p) := do
  let linked ← IO.ofExcept (checkLink p)
  if root : linked.ready.region = 0 then
    match units : executableUnits linked with
    | first :: registration :: rest =>
      have start : AfterPrefix p [] callFn 96 (first :: registration :: rest) linked.ready := by
        rw [← units]
        exact .start linked root
      match init : directInitializer? linked.ready first with
      | none => throw (IO.userError "missing private initializer")
      | some setup =>
        match reply : setup.pending.invoke (callFn 98) { linked.ready with region := setup.id + 1 } with
        | .ok () next =>
          match found : directInitializer? next registration with
          | none => throw (IO.userError "missing registration")
          | some site =>
            have hit := (start.resume init reply).reaches found
            return ⟨site, rest, { next with region := site.id + 1 }, setup.result, hit⟩
        | _ => throw (IO.userError "private initializer stopped")
    | _ => throw (IO.userError "expected two initializers")
  else throw (IO.userError "link did not finish at root")

private def privateProgram (choose : String) (expose abrupt : Bool) (suffix : String) : IO GraphState :=
  graphSource <| "function off() { return false; } function on() { return true; } " ++
    "function read() { return " ++ (if expose then "hidden" else "7") ++ "; } " ++
    "function register(fn) { " ++ (if abrupt then "throw" else "return") ++ " fn(); } " ++
    "const hidden = " ++ choose ++ "; export const result = register(read);" ++ suffix

private def testNumericChain : IO Unit := do
  let program := fun flag arg => graphSource <|
    "function id(x) { return x; } const hidden = " ++ flag ++
    "; export const result = id(" ++ arg ++ "); throw result;"
  let p := (← program "false" "2").installed
  for (arg, expected) in [("1 + 1", Val.num 2), ("1 + 2", Val.num 3)] do
    let input ← program "true" arg
    let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [0]))
    let links ← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair input.installed moved.layout.installed)))
    let pair ← IO.ofExcept (checkProbePair p input.installed)
    match PrivatePrefix.check pair.before pair.after .numeric with
    | some e =>
      unless expected == .num 2 do throw (IO.userError "accepted changed numeric input")
      let actual ← IO.ofExcept (checkProbePair p moved.layout.installed)
      let some checked := PrivateChain.check e actual World.probe []
        | throw (IO.userError "rejected isolated numeric chain")
      have _runs := checked.exports links.orderedLinks 95
      pure ()
    | none =>
      if expected == .num 2 then throw (IO.userError "missed equal numeric inputs")
    for (actual, value) in [(p, Val.num 2), (moved.layout.installed, expected)] do
      let some [("result", cell)] := exports World.probe actual | throw (IO.userError "missing result")
      let .throw v final := Machine.runProgram World.probe [] 100 actual | throw (IO.userError "lost suffix")
      unless v == value && final.cellAt cell == some ⟨some value, false⟩ do
        throw (IO.userError "wrong moved numeric result")

private def testPrivateChain (expose abrupt throwSuffix : Bool) : IO Unit := do
  let suffix := if throwSuffix then "throw result;" else "const seen = result;"
  let p := (← privateProgram "false" expose abrupt suffix).installed
  let input ← privateProgram "true" expose abrupt suffix
  let pair ← IO.ofExcept (checkProbePair p input.installed)
  let some e := PrivatePrefix.check pair.before pair.after
    | throw (IO.userError "failed to derive the one-cell prefix")
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let links ← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair input.installed moved.layout.installed)))
  let actual ← IO.ofExcept (checkProbePair p moved.layout.installed)
  if let some checked := PrivateChain.check e actual World.probe [] then
    if expose then throw (IO.userError "accepted a capturing callback")
    have _runs := checked.exports links.orderedLinks 96
    pure ()
  else unless expose do throw (IO.userError "rejected an isolated callback")
  for (program, flag) in [(p, false), (moved.layout.installed, true)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing export")
    unless cell == e.cut.site.result do throw (IO.userError "wrong result address")
    let expected := if expose then Val.bool flag else .num 7
    let final ← match abrupt || throwSuffix, Machine.runProgram World.probe [] 100 program with
      | false, .ok () s => pure s
      | true, .throw v s =>
        unless v == expected do throw (IO.userError "wrong thrown value")
        pure s
      | _, _ => throw (IO.userError "unexpected private chain outcome")
    let result := if abrupt then none else some expected
    unless final.cellAt cell == some ⟨result, false⟩ &&
        final.cellAt e.cell == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong public or private result")

private def testPrivateAlias : IO Unit := do
  let alias := "export { hidden as leaked };"
  let p := (← privateProgram "false" false false alias).installed
  let input ← privateProgram "true" false false alias
  let pair ← IO.ofExcept (checkProbePair p input.installed)
  let some e := PrivatePrefix.check pair.before pair.after | throw (IO.userError "missing prefix")
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let actual ← IO.ofExcept (checkProbePair p moved.layout.installed)
  unless PrivateChain.eligible e World.probe [] [] do throw (IO.userError "expected result-only guard to pass")
  if (PrivateChain.check e actual World.probe []).isSome then
    throw (IO.userError "accepted alias for private cell")
  for (program, flag) in [(p, false), (moved.layout.installed, true)] do
    let some names := exports World.probe program | throw (IO.userError "missing exports")
    let some leaked := names.lookup "leaked" | throw (IO.userError "missing alias")
    let some result := names.lookup "result" | throw (IO.userError "missing public result")
    let .ok () final := Machine.runProgram World.probe [] 100 program | throw (IO.userError "alias case stopped")
    unless final.cellAt result == some ⟨some (.num 7), false⟩ do
      throw (IO.userError "the isolated callback changed its public result")
    unless leaked == e.cell && final.cellAt leaked == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "alias did not expose the difference")

open SyntaxMatch in
private def sameRest : MatchEq (List LinkedUnit) :=
  listEq fun (i, st, env) (j, other, captured) => do
    let ⟨id⟩ ← scalarEq i j
    let ⟨stmt⟩ ← stmtEq st other
    let ⟨bindings⟩ ← scalarEq env captured
    return ⟨id ▸ stmt ▸ bindings ▸ rfl⟩

private def testPrivateCall (expose abrupt : Bool) (suffix : String := "") : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix).installed
  let input ← privateProgram "on(read)" expose abrupt suffix
  let q := input.installed
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let links := (← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair q moved.layout.installed)))).orderedLinks
  let l ← reachRegistration p
  let r ← reachRegistration q
  unless l.rest.isEmpty == suffix.isEmpty do throw (IO.userError "lost executable suffix")
  let some ⟨changed⟩ := StateMatch.probe r.state (l.state.assign l.hidden (.bool true))
    | throw (IO.userError "expected exactly one private cell difference")
  let .ok (.bool false) _ := readCell l.hidden l.state | throw (IO.userError "missing private value")
  let roots := [some l.site.result]
  if ok : PrivateCall.isolated l.state l.hidden roots l.site.pending then
    if expose then throw (IO.userError "accepted a callback capturing the private cell")
    let some ⟨rest⟩ := sameRest r.rest l.rest | throw (IO.userError "changed suffix")
    if same : r.site.id = l.site.id ∧ r.site.callee = l.site.callee ∧
        r.site.argument = l.site.argument ∧ r.site.result = l.site.result then
      have right : Reaches moved.layout.installed [] callFn 98 l.site.id (l.site.withRest callFn 96 l.rest)
          (l.state.assign l.hidden (.bool true)) := by
        simpa only [TerminalCall.withRest, TerminalCall.pending, same.1, same.2.1,
            same.2.2.1, same.2.2.2, rest, changed] using links.openCall r.hit
      if allowed : l.rest.all (PrivateFrame.permits l.hidden.region) then
        if suffix == "throw hidden;" then throw (IO.userError "accepted a private read in the suffix")
        have _runs := PrivateCall.nonterminal l.hit right ok allowed
        match empty : l.rest with
        | [] =>
          have last : l.site.withRest (w := World.probe) callFn 96 l.rest = l.site.pending := by
            simp [empty, TerminalCall.withRest, DirectCallSchedule.run, TerminalCall.pending]
          have _both := PrivateCall.terminal (site := l.site) (last ▸ l.hit) (last ▸ right) ok
          pure ()
        | _ :: _ => pure ()
      else unless suffix == "throw hidden;" do throw (IO.userError "rejected public suffix")
    else throw (IO.userError "changed dispatch")
  else unless expose do throw (IO.userError "rejected an inaccessible cell")
  -- Re-run the private initializer on each actual layout before register(read).
  let pair ← IO.ofExcept (checkProbePair p moved.layout.installed)
  let ⟨before, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 1)
  let ⟨after, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after 85 1)
  have _programs := And.intro left.program right.program
  let some _ := StateMatch.probe after.atCall (before.atCall.assign l.hidden (.bool true))
    | throw (IO.userError "the machine changed more than the private cell")
  for (program, flag, site) in [(p, false, before), (moved.layout.installed, true, after)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
    unless cell == l.site.result && site.result == cell && site.callee == l.site.callee &&
        site.argument == l.site.argument do throw (IO.userError "changed registration or public root")
    unless site.atCall.cellAt l.hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong private value at registration")
    let expected := if expose then Val.bool flag else .num 7
    match abrupt, Machine.runProgram World.probe [] 100 program with
    | false, .ok () s =>
      if suffix.startsWith "throw" then throw (IO.userError "skipped throwing suffix")
      unless (s.cellAt cell).bind Binding.value == some expected do throw (IO.userError "wrong result")
    | false, .throw v s =>
      let thrown := if suffix == "throw hidden;" then Val.bool flag else expected
      unless suffix.startsWith "throw" && v == thrown && (s.cellAt cell).bind Binding.value == some expected do
        throw (IO.userError "wrong suffix value or missing initialization")
    | true, .throw v s =>
      unless v == expected && s.cellAt cell == some ⟨none, false⟩ do
        throw (IO.userError "wrong thrown value or result initialized")
    | _, _ => throw (IO.userError "unexpected registration outcome")

end

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def testMovedOpenCall : IO Unit := do
  let text := "function make(x) { return x; } const arg = 7; export const result = make(arg); throw result;"
  let state ← graphSource text
  match accepted : state.apply (.move (extract "worker.mjs" [0])) [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "lost ordered evidence")
    have _links := GraphState.apply_orderedLinks accepted ordered
    checkModule moved.layout.installed "worker.mjs" [0] []
    let pair ← IO.ofExcept (checkProbePair state.installed moved.layout.installed)
    let ⟨sourceSite, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 1)
    let ⟨movedSite, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after 85 1)
    let ⟨shared⟩ ← IO.ofExcept (MachineDirectCall.compareCuts sourceSite movedSite right)
    have _programs := And.intro left.program right.program
    have _runs := And.intro left.before shared.before
    for (program, site) in [(state.installed, sourceSite), (moved.layout.installed, movedSite)] do
      let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
      unless site.argument == .num 7 && site.result == cell && site.rest.length == 1 do
        throw (IO.userError "expected make(arg) to initialize result before the throw")
      let .throw (.num 7) actual := Machine.runProgram World.probe [] 100 program
        | throw (IO.userError "the suffix did not throw the real reply")
      let .throw (.num 11) resumed := site.resume (.ok (.num 11) site.atCall)
        | throw (IO.userError "the suffix did not throw the substituted reply")
      let .throw .null stopped := site.resume (.throw .null site.atCall)
        | throw (IO.userError "the suffix ran after a thrown reply")
      unless actual.cellAt cell == some ⟨some (.num 7), false⟩ &&
          resumed.cellAt cell == some ⟨some (.num 11), false⟩ &&
          stopped.cellAt cell == some ⟨none, false⟩ do
        throw (IO.userError "only a returned reply should initialize the exported result")

/-- Move the functions, then the first of two identical calls. A handler
that observes the first result cell distinguishes the opposite order. -/
private def testMovedPrefix : IO Unit := do
  let text := "function pass(x) { return x; } function seed() { return 7; } " ++
    "const first = pass(seed); const result = pass(seed); export { first, result };"
  let state ← IO.ofExcept (moveIn (← graphSource text) (extract "functions.mjs" [0, 1]))
  let move (id : Nat) := extract "call.mjs" [id] ["functions.mjs"]
  let .error refusal := state.apply (.move (move 3)) []
    | throw (IO.userError "accepted the second call ahead of the first")
  let some failure := refusal.scheduleFailure | throw (IO.userError refusal.reason)
  unless failure.movedUnits.map (·.id) == [3] && failure.crossedUnits.map (·.id) == [2] do
    throw (IO.userError s!"wrong call order witness: {repr failure}")
  match accepted : state.apply (.move (move 2)) [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "the first call lost ordered links")
    unless (moved.layout.installed.find "call.mjs").map (fun m => m.body.map Prod.fst) == some [2] do
      throw (IO.userError "the first call did not move")
    have _links := GraphState.apply_orderedLinks accepted ordered
    let pair ← IO.ofExcept (checkProbePair state.installed moved.layout.installed)
    let ⟨first, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 0)
    let ⟨movedFirst, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after 85 0)
    let ⟨shared⟩ ← IO.ofExcept (MachineDirectCall.compareCuts first movedFirst right)
    have _runs := And.intro left.before shared.before
    let some sourceCells := exports World.probe state.installed | throw (IO.userError "missing source exports")
    let some result := sourceCells.lookup "result" | throw (IO.userError "missing source result")
    for (program, call) in [(state.installed, first), (moved.layout.installed, movedFirst)] do
      let some cells := exports World.probe program | throw (IO.userError "missing exports")
      unless cells.lookup "result" == some result do throw (IO.userError "the second result changed cells")
      unless cells.lookup "first" == some call.result && call.rest.length == 1 do
        throw (IO.userError "expected the first call followed by the second")
      let .throw .null stopped := call.resume (.throw .null call.atCall)
        | throw (IO.userError "lost the first throw")
      unless stopped.cellAt call.result == some ⟨none, false⟩ && stopped.cellAt result == some ⟨none, false⟩ do
        throw (IO.userError "a throwing first call initialized an export")
      let reply := fun (s : State World.probe) =>
        if ((s.cellAt call.result).bind Binding.value).isSome then Val.num 22 else Val.num 11
      let after := call.after (reply call.atCall) call.atCall
      let second ← IO.ofExcept (MachineSites.locate 85 0 call.rest after .lexical)
      have _next := second.run
      let site := second.cut
      unless site.result == result && site.atCall.cellAt call.result == some ⟨some (.num 11), false⟩ &&
          site.atCall.cellAt result == some ⟨none, false⟩ do
        throw (IO.userError "the second call did not see the first reply")
      let .ok () final := site.resume (.ok (reply site.atCall) site.atCall)
        | throw (IO.userError "the calls did not complete")
      unless final.cellAt call.result == some ⟨some (.num 11), false⟩ &&
          final.cellAt result == some ⟨some (.num 22), false⟩ do
        throw (IO.userError "dispatch observed the wrong live cells")

/-- The entry re-exports a library binding under a different name. A call
back into the moved function updates it even when dispatch then throws. -/
private def testExportReads (abrupt : Bool) : IO Unit := do
  let add (input : GraphInput) (name text : String) : Except String GraphInput := do
    let parsed ← NativeJs.resolveSource text
    input.push (← GraphModule.fromAST name parsed.program)
  let entry := "entry.mjs"
  let library := "library.mjs"
  let body := if abrupt then "fn(); throw null;" else "return fn();"
  let input ← IO.ofExcept (add {} entry
    ("import { live, twin, bump } from './library.mjs'; export { live as seen, twin }; " ++
     "function invoke(fn) { " ++ body ++ " } export const result = invoke(bump);"))
  let input ← IO.ofExcept (add input library
    "export let live = 0; export const twin = 1; export function bump() { live += 1; return live; }")
  match initialized : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let op := Operation.move ⟨library, "worker.mjs", [0, 2], .exact []⟩
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match run : applyKeepGoing step (graph, #[]) [op] with
    | ((next, _), []) =>
      let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
        | throw (IO.userError "lost ordered evidence for the callback")
      let probe ← IO.ofExcept (checkLink graph.installed)
      let lib ← IO.ofExcept (EntryExports.resolve library probe.linked)
      let some live := lib.lookup "live" | throw (IO.userError "missing live binding")
      let some twin := lib.lookup "twin" | throw (IO.userError "missing twin")
      let output := next.layout.installed
      have _layout := GraphState.applyKeepGoing_checkedLayout initialized run ordered World.probe []
      match resolved : EntryExports.resolve graph.installed.entry probe.linked with
      | .error why => throw (IO.userError why)
      | .ok cells =>
        let .isTrue alias := (inferInstance : Decidable (("seen", live) ∈ cells))
          | throw (IO.userError "the entry did not re-export the live binding")
        let pair ← IO.ofExcept (checkProbePair graph.installed output)
        -- After live and twin, suspend invoke(bump) at the same 64-tick bound as the full run.
        let n := 49
        let ⟨sourceSite, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before n 2)
        let ⟨movedSite, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after n 2)
        let ⟨shared⟩ ← IO.ofExcept (MachineDirectCall.compareCuts sourceSite movedSite right)
        have checked := GraphState.applyKeepGoing_machineExportRead run ordered
          (probe := probe) resolved alias (left.before.trans shared.before.symm)
        let observed : { obs // (∃ published, exports World.probe output = some published ∧ ("seen", live) ∈ published) ∧
            machineExitRead live (Machine.runProgram World.probe [] 64 output) = obs } :=
          ⟨machineExitRead live (Machine.runProgram World.probe [] 64 graph.installed), checked⟩
        match abrupt, observed.val with
        | false, some (.ok (), .ok (.num 1) _) | true, some (.error .null, .ok (.num 1) _) => pure ()
        | _, _ => throw (IO.userError "the machine did not transfer the live read at the callback exit")
        for (program, site) in [(graph.installed, sourceSite), (output, movedSite)] do
          let some names := exports World.probe program | throw (IO.userError "missing entry exports")
          unless names.lookup "seen" == some live && names.lookup "result" == some site.result do
            throw (IO.userError "changed the live or result binding")
          let .ok (.num 0) _ := readCell live site.atCall | throw (IO.userError "the callback already ran")
          let fuel := MachineSites.Kind.dispatch .lexical n
          let .ok reply written := Machine.call fuel site.argument .undef [] site.atCall
            | throw (IO.userError "the callback did not return")
          let .ok () returned := site.resume (.ok reply written) | throw (IO.userError "lost callback return")
          let .throw .null stopped := site.resume (.throw .null written)
            | throw (IO.userError "lost callback throw")
          unless returned.cellAt site.result == some ⟨some (.num 1), false⟩ &&
              stopped.cellAt site.result == some ⟨none, false⟩ do
            throw (IO.userError "only the returned reply should initialize result")
          for final in [returned, stopped] do
            let .ok (.num 1) _ := readCell live final | throw (IO.userError "lost callback write")
        let wrong := { output with modules := output.modules.map fun md =>
          if md.name != entry then md else
            { md with exports := md.exports.map fun (name, loc) => (name, if name == "seen" then "twin" else loc) } }
        -- Run the actual initializer too. The wrong alias reads 1 even though
        -- only the live cell was incremented before the return or throw.
        for (p, addr) in [(graph.installed, live), (output, live), (wrong, twin)] do
          let some names := exports World.probe p | throw (IO.userError "missing entry exports")
          unless live != twin && names.lookup "seen" == some addr do throw (IO.userError "wrong alias")
          let final ← match abrupt, Machine.runProgram World.probe [] 64 p with
            | false, .ok () s | true, .throw .null s => pure s
            | _, _ => throw (IO.userError "wrong initializer outcome")
          let .ok (.num 1) _ := readCell live final | throw (IO.userError "missing machine write")
          let .ok (.num 1) _ := readCell addr final | throw (IO.userError "expected equal values")
        let .error why := checkMoveSchedule [] graph.installed wrong true
          | throw (IO.userError "accepted the unchanged twin in place of the live binding")
        unless why.reason.startsWith "entry exports do not resolve to the same live cells" do
          throw (IO.userError why.reason)
    | (_, refusal :: _) => throw (IO.userError (toString refusal))

/-- A literal var seed followed by its lexical read survives the real graph
move checker, which saves the all-fuel machine schedule. Changing the seed in
only one schedule is refused. -/
private def testVarSeedMachineMove : IO Unit := do
  let input ← graphSource
    "var seed = 7; const alias = seed; const marker = 2; export const result = alias;"
  let moved ← IO.ofExcept (moveIn input (extract "marker.mjs" [2]))
  let .behavioral .allOutcomes _ (.machine checkpoint) := moved.layout.proof
    | throw (IO.userError "the production move did not save a machine schedule for the var seed")
  for fuel in [0, 1, 3, 4, 8, 12] do
    have _same := checkpoint.before World.probe [] fuel
  for p in [input.installed, moved.layout.installed] do
    let some [("result", cell)] := exports World.probe p
      | throw (IO.userError "the var seed move changed its exported result")
    let .ok () final := Machine.runProgram World.probe [] 64 p
      | throw (IO.userError "the var seed move did not complete")
    let .ok (.num 7) _ := readCell cell final
      | throw (IO.userError "the var seed move changed the alias value")

  let program (seedValue : Float) (exchange : Bool) : Program := Id.run do
    let seed := (0, .decl .var "seed" (.num seedValue))
    let alias := (1, .decl .const "alias" (.var "seed"))
    let marker := (2, .decl .const "marker" (.num 2))
    let result := (3, .decl .const "result" (.var "alias"))
    let rows := if exchange then [seed, marker, alias, result] else [seed, alias, marker, result]
    return ⟨"entry.mjs", [⟨"entry.mjs", [], rows, [("result", "result")]⟩]⟩
  let before := program 7 false
  let changed := program 8 true
  let pair ← IO.ofExcept (checkProbePair before changed)
  if (checkLinkedMove [] pair true).isOk then
    throw (IO.userError "accepted a moved alias after changing the var seed value")

def test : IO Unit := do
  testExportReads false
  testExportReads true
  testMovedPrefix
  testMovedOpenCall
  testHostBranch
  testClassPlacement
  testInitializerPlacement
  testConstantPlacement
  testSavedCallPlacement
  testWriteBeforeCallPlacement
  testVarSeedMachineMove
  testDiscardedArrayPrefix
  testSpreadPlacement
  testRegExpPlacement
  testObjectPlacement
  testReaderObject
  testPrivatePivot
  testAllocationPivot
  testDirectCallContinuation
  testPrivateCall false false
  testPrivateCall false true
  testPrivateCall true false
  testPrivateCall false false "const seen = result;"
  testPrivateCall false false "throw result;"
  testPrivateCall false true "throw null;"
  testPrivateCall false false "throw hidden;"
  testPrivateChain false false false
  testPrivateChain false true false
  testPrivateChain false false true
  testPrivateChain true false false
  testPrivateChain true true false
  testNumericChain
  testPrivateAlias
  testCollectionSites
  testChangedCachedBindings
  testRegistryAhead
  testReversedStartupImports
  testChain
  testRequestedOrder
  testOrderedStandIn
  reject (← graphSource "const a = b; const b = 7; export const result = a;") (extract "b.mjs" [1]) "move changes executable source order"

end EsmSplit.Approaches.Operations

public def main : IO Unit :=
  EsmSplit.Approaches.Operations.test
