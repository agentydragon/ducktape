module

import Operations.Move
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
  let .ok () state := runProgram World.probe [] 16 output
    | throw (IO.userError "the moved bundle did not complete normally")
  let .ok (.num value) _ := readCell cell state
    | throw (IO.userError "the moved bundle did not publish a number")
  unless value == 7 do
    throw (IO.userError "the moved bundle changed its result")
  return cell

private def checkResult (baseline output : Program) : IO Unit := do
  unless exports World.probe baseline == some [("result", ← resultCell output)] do
    throw (IO.userError "the operation changed the public live cell")

private def reject (state : ProvenCoreJS) (request : MoveOperation) (reason : String) : IO Unit := do
  match applyChecked state request with
  | .error actual =>
    unless actual.startsWith reason do
      throw (IO.userError s!"expected refusal starting with '{reason}', got '{actual}'")
  | .ok _ => throw (IO.userError s!"accepted invalid operation {repr request}")

private def testChain : IO Unit := do
  let baseline := source [.decl .const "a" (.num 7), .decl .const "b" (.var "a"),
    .decl .const "result" (.var "b")]
  let first := extract "a.mjs" [0]
  let second := extract "b.mjs" [1] ["a.mjs"]
  let movedA ← IO.ofExcept (applyChecked (initial [] baseline) first)
  checkModule movedA.program "a.mjs" [0] []
  checkModule movedA.program "entry.mjs" [1, 2] [⟨"a.mjs", [("a", "a")]⟩]
  checkResult baseline movedA.program
  let movedB ← IO.ofExcept (applyChecked movedA second)
  checkModule movedB.program "a.mjs" [0] []
  checkModule movedB.program "b.mjs" [1] [⟨"a.mjs", [("a", "a")]⟩]
  checkModule movedB.program "entry.mjs" [2] [⟨"b.mjs", [("b", "b")]⟩]
  unless movedB.program.evalOrder == ["a.mjs", "b.mjs", "entry.mjs"] do
    throw (IO.userError "wrong module evaluation order")
  checkResult baseline movedB.program
  let .ordered links := movedB.proof | throw (IO.userError "the ordered moves discarded their link proof")
  have _exports : SameExports movedB.baseline movedB.program := links.sameExports
  -- Only the entry export changes. Both cells contain 7 and every executable
  -- unit still captures the same addresses.
  let wrong := { movedB.program with modules := movedB.program.modules.map fun m =>
    if m.name == movedB.program.entry then { m with exports := [("result", "b")] } else m }
  if (← resultCell wrong) == (← resultCell movedB.program) then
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
  let baseline := source [.decl .const "a" (.num 7), .decl .const "x" (.num 8),
    .decl .const "b" (.var "a"), .decl .const "y" (.var "x"),
    .decl .const "result" (.var "b")]
  let movedA ← IO.ofExcept (applyChecked (initial [] baseline) (extract "a.mjs" [0]))
  let movedX ← IO.ofExcept (applyChecked movedA (extract "x.mjs" [1]))
  let movedPair ← IO.ofExcept (applyChecked movedX (extract "pair.mjs" [3, 2] ["x.mjs", "a.mjs"]))
  checkModule movedPair.program "pair.mjs" [2, 3] [⟨"x.mjs", [("x", "x")]⟩, ⟨"a.mjs", [("a", "a")]⟩]
  unless movedPair.program.evalOrder == ["x.mjs", "a.mjs", "pair.mjs", "entry.mjs"] do
    throw (IO.userError "the requested dependency order did not drive evaluation")
  checkResult baseline movedPair.program
  if movedPair.proof matches .ordered _ then
    throw (IO.userError "an initializer exchange claimed ordered links")

private def opaqueWorld (shouldThrow : Bool) : World where
  σ := Nat
  init := 0
  step := fun _ _ _ state => (.unknown "unexpected host call", state)
  talk := fun told state =>
    match told, state with
    | .run 1 0 (.prim .undef) (.prim .undef) [] false, 0 => (.readVar 0, 1)
    | .value (.prim (.bool true)), 1 =>
      (if shouldThrow then .throw (.prim (.str "opaque failure")) else .done (.prim .undef), 2)
    | _, _ => (.unknown "unexpected opaque conversation", state)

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
    let replay := fun us => replayUnits 32 (CollectionKind.replayStep 28 native?) 0 us ready #[]
    match replay units with
    | .ok ⟨.normal 2 _, #[(0, 0, "Map")], _⟩ => pure ()
    | _ => throw (IO.userError "native Map at the first site should pass")
    match replay units.reverse with
    | .error "unit 0: cannot discharge the native Map lookup at this site" => pure ()
    | _ => throw (IO.userError "moving the lookup after the mutation should fail")

private def testRetainedOpaque : IO Unit := do
  let items : List LinkedInput.SourceItem :=
    [.executable 0 (.decl .const "seed" (.bool true)),
      .executable 1 (.opaque 1 [] [] ["seed"] .world),
      .executable 2 (.decl .const "result" (.bool true))]
  let entry : CoreJS.Module :=
    ⟨"entry.mjs", [], items.filterMap LinkedInput.SourceItem.executable?, [("result", "result")]⟩
  let baseline : Program := ⟨entry.name, [entry]⟩
  let decoded : LinkedInput.DecodedSource :=
    { nodes := #[default, default, default]
      program := baseline
      source := entry
      singleton := rfl
      localExports := []
      hasTemplates := false
      sourceItems := items
      localExportProjection := rfl
      executableProjection := rfl
      sourceOrdinals := rfl
      sourceProjection := LinkedInput.sourceItemOrdinalsPermProjections items }
  let indexed ← IO.ofExcept (AuthenticatedSource.checkIndexedSource decoded)
  let bundle := OrderPreservingSplit.summarize baseline
  let request : EsmSplit.Spec :=
    { entry := entry.name
      modules := [(entry.name, [.stmt 1, .stmt 2]), ("worker.mjs", [.stmt 0])]
      sequential := true
      order := ["worker.mjs"] }
  let built ← IO.ofExcept
    (PlacementConstructor.constructWithPlan indexed bundle request (EsmSplit.mkPlan bundle request))
  checkModule built.program entry.name [1, 2] [⟨"worker.mjs", [("seed", "seed")]⟩]
  checkModule built.program "worker.mjs" [0] []
  let some [("result", resultCell)] := exports World.probe baseline
    | throw (IO.userError "source lost its result export")
  for program in [baseline, built.program] do
    unless exports World.probe program == some [("result", resultCell)] do
      throw (IO.userError "retained opaque code changed the result export cell")
    let .ok () normal := runProgram (opaqueWorld false) [] 16 program
      | throw (IO.userError "the opaque expression did not return normally")
    unless Nat.beq normal.world.state 2 && (normal.cellAt resultCell).bind Binding.value == some (.bool true) do
      throw (IO.userError "the opaque expression did not read the capture and continue")
    let .throw (.str "opaque failure") abrupt := runProgram (opaqueWorld true) [] 16 program
      | throw (IO.userError "the opaque expression did not propagate its throw")
    let some uninitialized := abrupt.cellAt resultCell
      | throw (IO.userError "abrupt evaluation lost the allocated result cell")
    unless Nat.beq abrupt.world.state 2 && uninitialized.value.isNone do
      throw (IO.userError "the opaque throw lost its world state or ran the continuation")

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

private abbrev branchWorld (present : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ trace => (.unknown "unexpected host call", trace)
  talk := fun _ trace => (.unknown "unexpected host conversation", trace)
  hostRef := fun
    | .binding "window", trace => some (.identity "window", trace)
    | _, _ => none
  hostInObject := (· == "window")
  hostIn := fun
    | "window", "x", trace => some (present, trace ++ ["x"])
    | "window", "y", trace => some (true, trace ++ ["y"])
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
    let .ok () normal := runProgram (branchWorld false) [] 32 p
      | throw (IO.userError "absent x must reach the continuation")
    unless normal.world.state == ["x", "y"] &&
        (normal.cellAt cell).bind Binding.value == some (.bool true) do
      throw (IO.userError "wrong probe order or result after absent x")
    let .throw (.str "present") abrupt := runProgram (branchWorld true) [] 32 p
      | throw (IO.userError "present x must throw")
    unless abrupt.world.state == ["x"] do
      throw (IO.userError "the continuation ran despite the throw")
  let changed ← IO.ofExcept (checkProbePair before early)
  match checkLinkedMove [] changed (allowInitializerSwap := true) with
  | .ok _ => throw (IO.userError "accepted the second probe ahead of the guard")
  | .error why =>
    unless why.contains "unit 1 may throw ahead" do
      throw (IO.userError s!"unexpected refusal: {why}")
  let .throw (.str "present") bad := runProgram (branchWorld true) [] 32 early
    | throw (IO.userError "the reordered program lost the throw")
  unless bad.world.state == ["y", "x"] do
    throw (IO.userError "expected the same throw with a different host trace")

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
     (2, .funDecl (.opaque (.fixed "host") .normal false 1 2 0 [] (some "test host")))]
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
  let reenter (fuel : Nat) : Call World.probe := fun f receiver args => do
    let (.obj _, .undef, [callback]) := (f, receiver, args) | unknown "unexpected call"
    callFn fuel callback .undef []
  let run (dispatch : Nat → Call World.probe) (p : Program) : Res World.probe Unit :=
    (do
      let linked ← link p
      DirectCallSchedule.run dispatch 24 (unitsOf linked)) (initialState World.probe p.regions [])
  for p in [before, kept, changed] do
    let .unknown (.model "deferred function host: test host") _ := runProgram World.probe [] 24 p
      | throw (IO.userError "expected the ordinary evaluator to stop at host")
  for p in [before, kept] do
    let linked ← IO.ofExcept (checkLink p)
    let [first, (id, .decl .const x (.call f args), env), last] :=
        captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert)
      | throw (IO.userError "expected a direct initializer between two executable units")
    let .ok pending atCall :=
        HoistedFunctionLink.suspend callFn 22 [first] id env x f args [last] linked.ready
      | throw (IO.userError "the real prefix did not reach dispatch")
    let reenterThenThrow : Call World.probe := fun f receiver args => do
      discard (reenter 22 f receiver args)
      throwVal .null
    let .throw .null abrupt := pending.invoke reenterThenThrow atCall
      | throw (IO.userError "an abrupt reply reached the suffix")
    let .throw (.bool true) resumed := pending.invoke (reenter 22) atCall
      | throw (IO.userError "a reentrant reply did not reach the suffix")
    let .throw (.bool true) state := run reenter p
      | throw (IO.userError "the suffix did not throw the callback's reply")
    let some [("live", cell)] := exports World.probe p | throw (IO.userError "missing live export")
    let .ok (.bool false) _ := readCell cell atCall | throw (IO.userError "callback ran before dispatch")
    let .ok (.bool true) _ := readCell cell abrupt | throw (IO.userError "throw lost the live write")
    let .ok (.bool true) _ := readCell cell resumed | throw (IO.userError "resumption lost the live write")
    let .ok (.bool true) _ := readCell cell state | throw (IO.userError "lost the callback's live write")
  let .throw (.bool false) _ := run reenter changed
    | throw (IO.userError "the changed suffix did not produce its distinct value")
  let .throw .null _ := run (fun _ _ _ _ => throwVal .null) kept
    | throw (IO.userError "the suffix ran after an abrupt dispatch")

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

private def privateSource (text : String) : IO ProvenCoreJS := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program text)
  let decoded ← IO.ofExcept (LinkedInput.decodeOperationsSourceNodes nodes "entry.mjs" [])
  IO.ofExcept (initialDecoded [] decoded)

private def privateProgram (choose : String) (expose abrupt : Bool) (suffix : String) : IO ProvenCoreJS :=
  privateSource <| "function off() { return false; } function on() { return true; } " ++
    "function read() { return " ++ (if expose then "hidden" else "7") ++ "; } " ++
    "function register(fn) { " ++ (if abrupt then "throw" else "return") ++ " fn(); } " ++
    "const hidden = " ++ choose ++ "; export const result = register(read);" ++ suffix

private def testNumericChain : IO Unit := do
  let program := fun flag arg => privateSource <|
    "function id(x) { return x; } const hidden = " ++ flag ++
    "; export const result = id(" ++ arg ++ "); throw result;"
  let p := (← program "false" "2").baseline
  for (arg, expected) in [("1 + 1", Val.num 2), ("1 + 2", Val.num 3)] do
    let input ← program "true" arg
    let moved ← IO.ofExcept (applyChecked input (extract "worker.mjs" [0]))
    let links ← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair input.baseline moved.program)))
    let pair ← IO.ofExcept (checkProbePair p input.baseline)
    match PrivatePrefix.check pair.before pair.after .numeric with
    | some e =>
      unless expected == .num 2 do throw (IO.userError "accepted changed numeric input")
      let actual ← IO.ofExcept (checkProbePair p moved.program)
      let some checked := PrivateChain.check e actual World.probe []
        | throw (IO.userError "rejected isolated numeric chain")
      have _runs := checked.exports links.orderedLinks 95
      pure ()
    | none =>
      if expected == .num 2 then throw (IO.userError "missed equal numeric inputs")
    for (actual, value) in [(p, Val.num 2), (moved.program, expected)] do
      let some [("result", cell)] := exports World.probe actual | throw (IO.userError "missing result")
      let .throw v final := runProgram World.probe [] 100 actual | throw (IO.userError "lost suffix")
      unless v == value && (final.cellAt cell).bind Binding.value == some value do
        throw (IO.userError "wrong moved numeric result")

private def testPrivateChain (expose abrupt throwSuffix : Bool) : IO Unit := do
  let suffix := if throwSuffix then "throw result;" else "const seen = result;"
  let p := (← privateProgram "false" expose abrupt suffix).baseline
  let input ← privateProgram "true" expose abrupt suffix
  let pair ← IO.ofExcept (checkProbePair p input.baseline)
  let some e := PrivatePrefix.check pair.before pair.after
    | throw (IO.userError "failed to derive the one-cell prefix")
  let moved ← IO.ofExcept (applyChecked input (extract "worker.mjs" [3]))
  let links ← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair input.baseline moved.program)))
  let actual ← IO.ofExcept (checkProbePair p moved.program)
  if let some checked := PrivateChain.check e actual World.probe [] then
    if expose then throw (IO.userError "accepted a capturing callback")
    have _runs := checked.exports links.orderedLinks 96
    pure ()
  else unless expose do throw (IO.userError "rejected an isolated callback")
  for (program, flag) in [(p, false), (moved.program, true)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing export")
    unless cell == e.cut.site.result do throw (IO.userError "wrong result address")
    let expected := if expose then Val.bool flag else .num 7
    let final ← match abrupt || throwSuffix, runProgram World.probe [] 100 program with
      | false, .ok () s => pure s
      | true, .throw v s =>
        unless v == expected do throw (IO.userError "wrong thrown value")
        pure s
      | _, _ => throw (IO.userError "unexpected private chain outcome")
    let result := if abrupt then none else some expected
    unless final.cellAt cell == some ⟨result, false⟩ &&
        (final.cellAt e.cell).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong public or private result")

private def testPrivateAlias : IO Unit := do
  let alias := "export { hidden as leaked };"
  let p := (← privateProgram "false" false false alias).baseline
  let input ← privateProgram "true" false false alias
  let pair ← IO.ofExcept (checkProbePair p input.baseline)
  let some e := PrivatePrefix.check pair.before pair.after | throw (IO.userError "missing prefix")
  let moved ← IO.ofExcept (applyChecked input (extract "worker.mjs" [3]))
  let actual ← IO.ofExcept (checkProbePair p moved.program)
  unless PrivateChain.eligible e World.probe [] [] do throw (IO.userError "expected result-only guard to pass")
  if (PrivateChain.check e actual World.probe []).isSome then
    throw (IO.userError "accepted alias for private cell")
  for (program, flag) in [(p, false), (moved.program, true)] do
    let some names := exports World.probe program | throw (IO.userError "missing exports")
    let some leaked := names.lookup "leaked" | throw (IO.userError "missing alias")
    let .ok () final := runProgram World.probe [] 100 program | throw (IO.userError "alias case stopped")
    unless leaked == e.cell && (final.cellAt leaked).bind Binding.value == some (.bool flag) do
      throw (IO.userError "alias did not expose the difference")

open SyntaxMatch in
private def sameRest : MatchEq (List LinkedUnit) :=
  listEq fun (i, st, env) (j, other, captured) => do
    let ⟨id⟩ ← scalarEq i j
    let ⟨stmt⟩ ← stmtEq st other
    let ⟨bindings⟩ ← scalarEq env captured
    return ⟨id ▸ stmt ▸ bindings ▸ rfl⟩

private def testPrivateCall (expose abrupt : Bool) (suffix : String := "") : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix).baseline
  let input ← privateProgram "on(read)" expose abrupt suffix
  let q := input.baseline
  let moved ← IO.ofExcept (applyChecked input (extract "worker.mjs" [3]))
  let links := (← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair q moved.program)))).orderedLinks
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
      have right : Reaches moved.program [] callFn 98 l.site.id (l.site.withRest callFn 96 l.rest)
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
  for (program, flag) in [(p, false), (moved.program, true)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
    unless cell == l.site.result do throw (IO.userError "changed public root")
    let expected := if expose then Val.bool flag else .num 7
    match abrupt, runProgram World.probe [] 100 program with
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

open CoreJS.HoistedFunctionLink in
private def testMovedOpenCall : IO Unit := do
  let text := "function make(x) { return x; } const arg = 7; export const result = make(arg); throw result;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program text)
  let decoded ← IO.ofExcept (LinkedInput.decodeOperationsSourceNodes nodes "entry.mjs" [])
  let state ← IO.ofExcept (initialDecoded [] decoded)
  let linked ← IO.ofExcept (checkLink state.baseline)
  if root : linked.ready.region = 0 then
    match cut : captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert) with
    | [first, (id, .decl .const x (.call f args), env), last] =>
      match reached : suspend callFn 22 [first] id env x f args [last] linked.ready with
      | .ok pending atCall =>
        have hit : Reaches state.baseline [] callFn 22 id pending atCall :=
          ⟨linked, [first], env, x, f, args, [last], root, cut, reached⟩
        match accepted : applyChecked state (extract "worker.mjs" [0]) with
        | .error why => throw (IO.userError why)
        | .ok moved =>
          if ordered : (moved.proof matches .ordered _) = true then
            have output := applyChecked_openCall accepted ordered hit
            have _run : runProgram World.probe [] 24 moved.program = pending.invoke (callFn 22) atCall :=
              output.runProgram
            checkModule moved.program "worker.mjs" [0] []
            let .throw (.num actual) _ := runProgram World.probe [] 24 moved.program
              | throw (IO.userError "the moved call did not reach the throw")
            unless actual == 7 do throw (IO.userError "the moved call lost its argument")
            let some [("result", cell)] := exports World.probe moved.program
              | throw (IO.userError "missing result export")
            let .throw (.num value) final := pending.invoke (fun _ _ _ => pure (.num 11)) atCall
              | throw (IO.userError "the continuation did not throw the reply")
            unless value == 11 && (final.cellAt cell).bind Binding.value == some (.num 11) do
              throw (IO.userError "the reply did not reach the moved export")
          else throw (IO.userError "lost ordered evidence")
      | _ => throw (IO.userError "source did not reach dispatch")
    | _ => throw (IO.userError "expected a direct initializer between two executable units")
  else throw (IO.userError "link did not finish in the root region")

open CoreJS.HoistedFunctionLink in
/-- Move the functions, then the first of two identical calls. A handler
that observes the first result cell distinguishes the opposite order. -/
private def testMovedPrefix : IO Unit := do
  let text := "function pass(x) { return x; } function seed() { return 7; } " ++
    "const first = pass(seed); const result = pass(seed); export { first, result };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program text)
  let decoded ← IO.ofExcept (LinkedInput.decodeOperationsSourceNodes nodes "entry.mjs" [])
  let input ← IO.ofExcept (initialDecoded [] decoded)
  let state ← IO.ofExcept (applyChecked input (extract "functions.mjs" [0, 1]))
  let move (id : Nat) := extract "call.mjs" [id] ["functions.mjs"]
  let .error refusal := applyCheckedNaming state (move 3)
    | throw (IO.userError "accepted the second call ahead of the first")
  let some failure := refusal.scheduleFailure | throw (IO.userError refusal.reason)
  unless failure.movedUnits.map (·.id) == [3] && failure.crossedUnits.map (·.id) == [2] do
    throw (IO.userError s!"wrong call order witness: {repr failure}")
  match accepted : applyCheckedNaming state (move 2) with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.proof matches .ordered _) = true))
      | throw (IO.userError "the first call lost ordered links")
    unless (moved.program.find "call.mjs").map (fun m => m.body.map Prod.fst) == some [2] do
      throw (IO.userError "the first call did not move")
    let linked ← IO.ofExcept (checkLink state.baseline)
    let .isTrue root := (inferInstance : Decidable (linked.ready.region = 0))
      | throw (IO.userError "link did not finish in the root region")
    match cut : executableUnits linked with
    | [a, b] =>
      match found : directInitializer? linked.ready a with
      | none => throw (IO.userError "missing first initializer")
      | some first =>
        let dispatch : Nat → Call World.probe := fun _ _ _ _ s =>
          if ((s.cellAt first.result).bind Binding.value).isSome then .ok (.num 22) s else .ok (.num 11) s
        have start : AfterPrefix state.baseline [] dispatch 20 [a, b] linked.ready := by
          rw [← cut]
          exact .start linked root
        match reply : first.pending.invoke (dispatch 22) { linked.ready with region := first.id + 1 } with
        | .ok () after =>
          have cursor := applyCheckedNaming_afterPrefix accepted ordered (start.resume found reply)
          match second : directInitializer? after b with
          | some site =>
            have _next := cursor.reaches second
            let output ← IO.ofExcept (checkLink moved.program)
            let .ok () final := DirectCallSchedule.run dispatch 24 (unitsOf output.linked) output.ready
              | throw (IO.userError "the moved calls did not complete")
            let some cells := exports World.probe moved.program | throw (IO.userError "missing exports")
            unless cells.lookup "first" == some first.result && cells.lookup "result" == some site.result &&
                (final.cellAt first.result).bind Binding.value == some (.num 11) &&
                (final.cellAt site.result).bind Binding.value == some (.num 22) do
              throw (IO.userError "dispatch observed the wrong live cells")
          | none => throw (IO.userError "missing second initializer after the reply")
        | _ => throw (IO.userError "the first reply failed")
    | _ => throw (IO.userError "expected two executable calls")

/-- The entry re-exports a library binding under a different name. A call
back into the moved function updates it even when dispatch then throws. -/
private def testExportReads : IO Unit := do
  let add (input : GraphInput) (name text : String) : Except String GraphInput := do
    let parsed ← NativeJs.resolveSource text
    input.push (← GraphModule.fromAST name parsed.program)
  let entry := "entry.mjs"
  let library := "library.mjs"
  let input ← IO.ofExcept (add {} entry
    ("import { live, twin, bump } from './library.mjs'; export { live as seen, twin }; " ++
     "function invoke(fn) { return fn(); } export const result = invoke(bump);"))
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
      match found : graph.before.modules.find? (·.name == entry) with
      | none => throw (IO.userError "missing original entry")
      | some m =>
        match resolved : EntryExports.resolve m.name probe.linked with
        | .error why => throw (IO.userError why)
        | .ok cells =>
          let .isTrue alias := (inferInstance : Decidable (("seen", live) ∈ cells))
            | throw (IO.userError "the entry did not re-export the live binding")
          for raises in [false, true] do
            let dispatch (n : Nat) : Call World.probe := fun _ _ args => do
              let [callback] := args | unknown "missing callback"
              let .num 0 ← readCell live | unknown "the callback already ran"
              let reply ← callFn n callback .undef []
              if raises then throwVal .null else pure reply
            let execute (p : Program) := attempt (link p >>= fun ms =>
              DirectCallSchedule.run dispatch 64 (unitsOf ms)) (initialState World.probe p.regions [])
            match done : execute graph.installed with
            | .ok outcome final =>
              let observed := readCell live final
              have original : ExportRead graph.installed [] dispatch 64 m.name "seen" live outcome observed :=
                ⟨⟨probe, cells, resolved, alias⟩, final, done, rfl⟩
              have _moved := (GraphState.applyKeepGoing_exportReads initialized run ordered
                (List.mem_of_find?_eq_some found) resolved [] dispatch 64 "seen" live outcome observed).mp original
              let .ok (.num 1) _ := observed | throw (IO.userError "missing callback write")
              let .ok exit after := execute output | throw (IO.userError "the moved call stopped")
              unless (if raises then exit matches .error .null else exit matches .ok ()) do
                throw (IO.userError "dispatch outcome changed")
              let .ok (.num 1) _ := readCell live after | throw (IO.userError "lost callback write")
            | _ => throw (IO.userError "the original call stopped")
          let wrong := { output with modules := output.modules.map fun md =>
            if md.name != entry then md else
              { md with exports := md.exports.map fun (name, loc) => (name, if name == "seen" then "twin" else loc) } }
          for (p, addr) in [(output, live), (wrong, twin)] do
            let some names := exports World.probe p | throw (IO.userError "missing entry exports")
            unless live != twin && names.lookup "seen" == some addr do throw (IO.userError "wrong alias")
            let .ok () final := runProgram World.probe [] 64 p | throw (IO.userError "callback failed")
            let .ok (.num 1) _ := readCell addr final | throw (IO.userError "expected equal values")
          let .error why := checkMoveSchedule [] graph.installed wrong true
            | throw (IO.userError "accepted the unchanged twin in place of the live binding")
          unless why.reason.startsWith "entry exports do not resolve to the same live cells" do
            throw (IO.userError why.reason)
    | (_, refusal :: _) => throw (IO.userError (toString refusal))

def test : IO Unit := do
  testExportReads
  testMovedPrefix
  testMovedOpenCall
  testHostBranch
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
  testNumericChain
  testPrivateAlias
  testCollectionSites
  testChangedCachedBindings
  testRegistryAhead
  testReversedStartupImports
  testChain
  testRequestedOrder
  testRetainedOpaque
  testOrderedStandIn
  let forwardRead := source [.decl .const "a" (.var "b"), .decl .const "b" (.num 7),
    .decl .const "result" (.var "a")]
  reject (initial [] forwardRead) (extract "b.mjs" [1]) "plan failed the placement, linkage or scope checks"

end EsmSplit.Approaches.Operations

public def main : IO Unit :=
  EsmSplit.Approaches.Operations.test
