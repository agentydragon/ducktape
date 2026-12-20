module

import Operations.Startup.Transfer
import Operations.Deployment.Basic
import Operations.Deployment.Startup
import Operations.Graph
import Operations.Graph.Readback.Trace
import Operations.Graph.Trace
import Operations.Machine.DirectCall
import Operations.Machine.TerminalExport
import Operations.Reference
import EsmSplit.CoreJS.Modules.EntryExports
import EsmSplit.CoreJS.Modules.CheckedLink
import EsmSplit.CoreJS.Modules.LinkedInput
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
import EsmSplit.ESTree.Node
import NativeJs.Input


open CoreJS CoreJS.LinkedBehavior ESTree

namespace EsmSplit.Approaches.Operations

private def declarationNode (name : String) (init : Option ESTree.Expr) : ESTree.TopLevel :=
  { span := none
    item := .statement (.declaration (.variable
      { kind := .let_
        declarations := #[{
          span := none
          id := .identifier { name, declares := true }
          init
        }] })) }

private def completedNode : ESTree.TopLevel := declarationNode "completed" none

private def failedNode : ESTree.TopLevel :=
  declarationNode "failed" (some (.identifier { name := "missing" }))

private def sourceModule : CoreJS.Module :=
  { name := "trace.mjs"
    imports := []
    body := [
      (0, .decl .let_ "completed" .undef),
      (1, .decl .let_ "failed" (.var "missing")),
    ]
    exports := [] }

private def graphInput : GraphInput := Id.run do
  let nodes := #[completedNode, failedNode]
  let source := "let completed; let failed = missing;"
  let file : GraphModule :=
    { name := "trace.mjs"
      ast := { body := nodes, sourceType := .module, sourceText := some source }
      source
      nodes }
  return { files := #[(file, sourceModule, [])] }

def test : IO Unit := do
  let graph ← IO.ofExcept (GraphState.init [] "trace.mjs" graphInput)
  let .ok original := graph.originalLink | throw (IO.userError "failed to link trace fixture")
  let link := original.link
  let units := unitsOf link.linked
  for fuel in [0, 1] do
    let short := machineTrace fuel 0 units link.ready
    let .stopped 0 _ row .fuel := short
      | throw (IO.userError s!"expected exhaustion in the first declaration at fuel {fuel}")
    let report ← IO.ofExcept (graph.reportTrace units short)
    let some failure := report.failed | throw (IO.userError "missing source row on exhaustion")
    unless report.completed.isEmpty && row.id == 0 && failure.id == GraphUnitId.ofNat row.id &&
        failure.node == completedNode do
      throw (IO.userError "exhaustion was attributed to the wrong declaration")
    if (graph.reportTrace units.reverse short).isOk then
      throw (IO.userError "reported exhaustion against a different schedule")
  let traced := machineTrace 1000 0 units link.ready
  let report ← IO.ofExcept (graph.reportTrace units traced)
  match traced with
  | .normal .. => throw (IO.userError "trace unexpectedly completed past its failing source unit")
  | .stopped count _ failed (.threw (.error .reference message)) =>
    unless message == "missing is not defined" do
      throw (IO.userError s!"unexpected reference error: {message}")
    unless report.count == count && report.count == 1 do
      throw (IO.userError "trace did not retain the completed unit count")
    unless report.completed.size == 1 do
      throw (IO.userError "trace did not record exactly the completed prefix")
    let some completed := report.completed[0]? | throw (IO.userError "missing completed source unit")
    unless completed.id == GraphUnitId.ofNat 0 && completed.module == "trace.mjs" &&
        completed.ordinal == FileUnitOrdinal.ofNat 0 && completed.declarations == ["completed"] &&
        completed.node == completedNode do
      throw (IO.userError "completed source unit did not retain its source identity")
    let some failure := report.failed | throw (IO.userError "trace omitted the failing source unit")
    unless failure.id == GraphUnitId.ofNat failed.id && failure.id == GraphUnitId.ofNat 1 &&
        failure.module == "trace.mjs" && failure.ordinal == FileUnitOrdinal.ofNat 1 &&
        failure.declarations == ["failed"] && failure.node == failedNode do
      throw (IO.userError "failing source unit did not retain its module and node identity")
  | .stopped .. => throw (IO.userError "expected the second declaration to throw a reference error")
  -- Extract the completed prefix even though the reference execution stops.
  let moves : List MoveOperation := [{ source := graph.entry, target := "start.mjs", units := [0], importOrder := .declared [] }]
  let .error omitted := graph.apply (.batch moves [] .preserve) [] | throw (IO.userError "accepted omitted source row")
  unless omitted.reason == "trace.mjs: missing declared imports" do throw (IO.userError omitted.reason)
  match result : graph.apply (.batch moves [(graph.entry, ["start.mjs"])] .preserve) [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    have _placementAndOrder := GraphState.applyBatch_preservesOrder result
    let .ordered saved := moved.layout.proof | throw (IO.userError "batch lost its ordered links")
    let source ← IO.ofExcept moved.originalLink
    let target ← IO.ofExcept moved.layout.link
    let some ⟨machine⟩ := MachineFamily.orderedFor? [] ⟨source.link, target⟩ saved
      | throw (IO.userError "batch lost its all-budget machine checkpoint")
    have _same : ∀ w display fuel, Machine.runProgram w display fuel moved.installed =
        Machine.runProgram w display fuel moved.layout.installed := fun w d n =>
      MachineCheckpoint.transfer (machine.before w (by simp [HostPromise.Worlds]) d n)
    pure ()

/-- Use the checked schedule at the fixture's bound, including for a
throw. Require a traced unit ending and its production continuation. -/
private def checkedTrace {p q allow} (pair : CheckedProbePair p q) (checked : Checked [] p q allow)
    (w : World) (d : Display) (n : Nat) : IO (GraphTrace w) := do
  if exactRun : checked.proof.strength = .allOutcomes then
    have admitted : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]
    let source := pair.before.forWorld w d
    let target := pair.after.forWorld w d
    let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs admitted source target n (some ⟨pair, checked.proof⟩))
    let trace := machineTrace (n+8) 0 (unitsOf source.linked) source.ready
    match hit : trace with
    | .normal _ final =>
      have normal : StartupTrace source (n+8) final none := (GraphTrace.normal_iff trace final).mpr ⟨_, hit⟩
      have _drain : Machine.runProgram w d (n+8) q = Machine.drainJobs (n+8) (n+8) final :=
        (StartupTrace.transfer checked source target same normal).2.1
      return trace
    | .stopped _ final _ (.threw value) =>
      have thrown : StartupTrace source (n+8) final (some value) :=
        (GraphTrace.throw_iff trace value final).mpr ⟨_, _, hit⟩
      have _throw : Machine.runProgram w d (n+8) q = .throw value final :=
        (StartupTrace.transfer checked source target same thrown).2.1
      return trace
    | .stopped _ _ _ (.unknown why) =>
      throw (IO.userError s!"source trace stopped at unsupported model behavior: {why}")
    | .stopped _ _ _ .fuel => throw (IO.userError "source trace exhausted its machine fuel")
    | .stopped _ _ _ (.violated promise) =>
      throw (IO.userError s!"source trace violated host promise: {promise}")
  else throw (IO.userError "lost exact run evidence")

private def exchangedTrace (p q : CoreJS.Program) (n : Nat) : IO (GraphTrace World.probe) := do
  let pair ← IO.ofExcept (checkProbePair p q)
  let checked ← IO.ofExcept ((checkMoveNaming [] pair true).mapError (·.reason))
  unless checked matches .exchanged _ _ none _ do throw (IO.userError "expected an exact exchange")
  checkedTrace pair checked World.probe [] n

/-- The same two providers can keep executable order, exchange independent
initializers, or supply the wrong cell to an unchanged statement. -/
private def scheduleTest : IO Unit := do
  let flag : Nat × CoreJS.Stmt := (0, .varDecl "flag")
  let a : Nat × CoreJS.Stmt := (1, .decl .const "a" (.num 7))
  let b : Nat × CoreJS.Stmt := (2, .decl .const "b" (.num 7))
  let result : Nat × CoreJS.Stmt := (3, .decl .const "result" (.var "a"))
  let names := [("result", "result")]
  let source : CoreJS.Program := ⟨"entry", [⟨"entry", [], [flag, a, b, result], names⟩]⟩
  let split (imports : List CoreJS.Import) : CoreJS.Program := ⟨"entry", [
    ⟨"entry", imports, [flag, result], names⟩,
    ⟨"first", [], [a], [("a", "a")]⟩,
    ⟨"second", [], [b], [("b", "b")]⟩]⟩
  let first : CoreJS.Import := ⟨"first", [("a", "a")]⟩
  let second : CoreJS.Import := ⟨"second", []⟩
  -- Unit 0 moves behind both initializers, but only runs at link time.
  for swaps in [false, true] do
    unless checkMoveSchedule [] source (split [first, second]) swaps matches .ok (.ordered _) do
      throw (IO.userError "an inert declaration obscured preserved executable order")
  -- Without a saved layout, startup checks both alignment and scope itself.
  let transfers (candidate : CoreJS.Program) : IO Bool := do
    let pair ← IO.ofExcept (checkProbePair source candidate)
    return (transferUnits [] pair.before pair.after 8).isSome
  unless ← transfers (split [first, second]) do
    throw (IO.userError "startup rejected a relocated inert declaration")
  let exchanged := split [second, first]
  let .normal .. ← exchangedTrace source exchanged 8
    | throw (IO.userError "the exchange source did not complete")
  let refuse (candidate : CoreJS.Program) (expected : LinkedScheduleDifference) : IO Unit := do
    let .error refusal := checkMoveSchedule [] source candidate
      | throw (IO.userError "accepted a changed executable schedule without exchanges")
    unless refusal.scheduleFailure.bind (·.scheduleDifference) == some expected &&
        refusal.reason.contains expected.reason do
      throw (IO.userError s!"expected {repr expected}, got {refusal.reason}")
  refuse exchanged (.unitOrder 0 1 2)
  -- The result still reads 7. Only its capture has changed, at executable
  -- position 2 (position 3 in the unfiltered schedule).
  let retargeted := split [⟨"first", []⟩, ⟨"second", [("b", "a")]⟩]
  for p in [source, retargeted] do
    let some [("result", cell)] := exports World.probe p | throw (IO.userError "missing result")
    let .ok () final := Machine.runProgram World.probe [] 16 p | throw (IO.userError "expected normal completion")
    unless (final.cellAt cell).bind Binding.value == some (.num 7) do
      throw (IO.userError "the capture edit should preserve the observed value")
  refuse retargeted (.scopeBinding 2 3 "a")
  if ← transfers retargeted then
    throw (IO.userError "startup accepted the same value through a different binding")
  if (checkMoveSchedule [] source retargeted true).isOk then
    throw (IO.userError "allowing exchanges admitted a changed capture")

private def throwTest : IO Unit := do
  let a : Nat × CoreJS.Stmt := (0, .decl .const "a" (.num 7))
  let b : Nat × CoreJS.Stmt := (1, .decl .const "b" (.num 8))
  let write (n : Float) : CoreJS.Stmt := .expr (.assign (.var "progress") (.num n))
  let tail : List (Nat × CoreJS.Stmt) :=
    [(2, .decl .let_ "progress" (.num 0)), (3, .decl .const "token" (.obj [])),
     (4, write 1), (5, .throw (.var "token")), (6, write 2)]
  let names := [("progress", "progress"), ("token", "token")]
  let source : CoreJS.Program := ⟨"entry", [⟨"entry", [], a :: b :: tail, names⟩]⟩
  let candidate : CoreJS.Program := ⟨"entry", [
    ⟨"entry", [⟨"first", []⟩], a :: tail, names⟩, ⟨"first", [], [b], []⟩]⟩
  match ← exchangedTrace source candidate 24 with
  | .stopped _ _ _ (.threw value) =>
    let .obj token := value | throw (IO.userError "expected a thrown object")
    for p in [source, candidate] do
      let .throw (.obj thrown) s := Machine.runProgram World.probe [] 32 p
        | throw (IO.userError "expected an uncaught object")
      let some cells := exports World.probe p | throw (IO.userError "missing exports")
      let read := fun name => (cells.lookup name >>= s.cellAt).bind CoreJS.Binding.value
      unless thrown == token && read "token" == some (.obj thrown) && read "progress" == some (.num 1) do
        throw (IO.userError "throw changed identity or ran the wrong writes")
  | _ => throw (IO.userError "expected a throwing source trace")

/-- Exchange the first two units. The last binding aliases the first
only on normal completion. Retargeting its export would mask the failed
initialization on a throw, even though both values agree on success. -/
private def endingReadTest (raises : Bool) : IO Unit := do
  let a : Nat × CoreJS.Stmt := (0, .decl .const "a" (.num 1))
  let b : Nat × CoreJS.Stmt := (1, .decl .const "b" (.num 2))
  let branch : CoreJS.Stmt := if raises then .throw (.var "a") else .expr (.var "a")
  let tail : List (Nat × CoreJS.Stmt) := [(2, branch), (3, .decl .const "late" (.var "a"))]
  let names := [("early", "a"), ("late", "late")]
  let source : CoreJS.Program := ⟨"entry", [⟨"entry", [], a :: b :: tail, names⟩]⟩
  let split := fun exports => CoreJS.Program.mk "entry" [
    ⟨"entry", [⟨"first", []⟩], a :: tail, exports⟩, ⟨"first", [], [b], []⟩]
  let candidate := split names
  match ← exchangedTrace source candidate 24 with
  | .normal .. => if raises then throw (IO.userError "source lost the throw")
  | .stopped _ _ _ (.threw _) => unless raises do throw (IO.userError "unexpected source throw")
  | _ => throw (IO.userError "source stopped")
  for p in [source, candidate] do
    let some cells := exports World.probe p | throw (IO.userError "missing exports")
    let some early := cells.lookup "early" | throw (IO.userError "missing early binding")
    let some late := cells.lookup "late" | throw (IO.userError "missing late binding")
    if early == late then throw (IO.userError "aliased the export cells")
    let final ← match Machine.runProgram World.probe [] 32 p with
      | .throw (.num 1) s => if raises then pure s else throw (IO.userError "unexpected throw")
      | .ok () s => if raises then throw (IO.userError "missing throw") else pure s
      | _ => throw (IO.userError "wrong ending")
    unless readCell early final matches .ok (.num 1) _ do throw (IO.userError "missing early value")
    if raises then
      unless readCell late final matches .throw .. do throw (IO.userError "late binding initialized")
    else unless readCell late final matches .ok (.num 1) _ do throw (IO.userError "missing late value")
  if (checkMoveSchedule [] source (split [("early", "a"), ("late", "a")]) true).isOk then
    throw (IO.userError "accepted the early cell for the late export")

private def checkedDeploymentSource (state : GraphState) (deployment : WindowDeployment) :
    IO (DeploymentSource state.promises state.installed state.layout.installed state.startupDisplay
      ((HostPromise.premisesFor state.promises).startupWorld deployment.world)) := do
  let original ← IO.ofExcept state.originalLink
  let retained := ReferenceRun.ofWithExecution original.link state.promises deployment.world state.startupDisplay
  let ⟨completed⟩ ← IO.ofExcept retained.run.certificate
  let .isTrue exactLevel := (inferInstance : Decidable (state.layout.proof.strength = .allOutcomes))
    | throw (IO.userError "expected an exact layout")
  let ⟨checked⟩ ← IO.ofExcept (checkStartupAt completed
    ⟨⟨original.link, ← IO.ofExcept state.layout.link⟩, state.layout.proof⟩ exactLevel)
  let some source := retained.deploymentSource? false (fun _ => checked)
    | throw (IO.userError "lost the completed ordinary run")
  unless source.checkpoint.isSome do throw (IO.userError "lost the checked deployment schedule")
  return source

private def publicationTest : IO Unit := do
  let name := "main.js"
  let file ← IO.ofExcept (GraphModule.fromAST name {body := #[], sourceType := .module, sourceText := some ""})
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] name input)
  let deployment : WindowDeployment := {window := {}, startup := {}, checkStartup := true, json := .null}
  let startup ← IO.ofExcept (state.checkDeploymentStartup deployment)
  unless (SyntaxMatch.programEq startup.candidate state.installed).isSome do
    throw (IO.userError "wrong installed program in the deployment startup witness")
  let original ← IO.ofExcept state.originalLink
  let retained := ReferenceRun.ofWithExecution original.link state.promises deployment.world state.startupDisplay
  let some source := retained.deploymentSource? (q := state.layout.installed) true (by simp) |
    throw (IO.userError "ordinary deployment startup did not retain its concrete source result")
  if source.checkpoint.isSome then throw (IO.userError "a preview supplied a schedule proof")
  let reused ← IO.ofExcept (state.checkDeploymentStartup deployment (some source))
  unless reused.units == startup.units && reused.observations == startup.observations do
    throw (IO.userError "reusing the source result changed startup observations")
  let replaying := {deployment with replay := {now := #[7]}}
  let replaySource ← checkedDeploymentSource state replaying
  match state.checkDeploymentStartup replaying (some replaySource) with
  | .error why => unless why == "unused Date.now deployment inputs" do throw (IO.userError why)
  | .ok _ => throw (IO.userError "reusing the source result skipped replay-consumption checks")
  let nativeOnly ← IO.ofExcept (GraphState.init [HostPromise.nativeArrayIteration] name input)
  match nativeOnly.checkDeploymentStartup deployment with
  | .error why => unless why.contains "native-array-iteration" do throw (IO.userError why)
  | .ok _ => throw (IO.userError "deployment admitted native iteration without its seals")
  let refuse (state : GraphState) (reason : String) : IO Unit := do
    match state.checkDeploymentStartup deployment with
    | .error actual => unless actual == reason do throw (IO.userError actual)
    | .ok _ => throw (IO.userError s!"expected refusal: {reason}")
  refuse {state with parts := state.parts.map fun p => {p with standIn := true}}
    "deployment startup requires a fully lowered graph"
  refuse {state with parts := state.parts.map fun p => {p with modules := []}}
    "published layout differs from the checked installed program"

/-- Exercise a host target directly; its owning realm supplies `push`, but
no test needs to promise a separate property lookup for `push.apply`. -/
private def hostApplyTest : IO Unit := do
  let world := Startup.world
  let target := WVal.host "Array.prototype.push"
  let receiver := WVal.handle 1
  let list := WVal.handle 2
  let (.get (.handle 2) (.prim (.str "length")), pending) :=
    world.talk (.host Function.prototypeApplyHandle target [receiver, list] false) world.init |
    throw (IO.userError "apply did not recognize the standard Array.push identity")
  let (.throw (.prim (.str "getter threw")), after) :=
    world.talk (.threw (.prim (.str "getter threw"))) pending |
    throw (IO.userError "apply swallowed the argument list's throwing getter")
  let (.call (.host "Array.prototype.push") (.handle 1) [], _) :=
    world.talk (.host Function.prototypeApplyHandle target [receiver] false) after |
    throw (IO.userError "apply did not recover for the next call")

private def parseGraph (text : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

/-- Ordinary strict startup can reuse the checked schedule after a real
move. Reinstallation and the candidate link are still required. -/
private def deploymentReuseTest : IO Unit := do
  let graph ← parseGraph "const seed = 3; export const result = seed + 1;"
  let op := Operation.move ⟨graph.entry, "provider.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let deployment : WindowDeployment := {window := {}, startup := {}, checkStartup := true, json := .null}
  let source ← checkedDeploymentSource state deployment
  let fresh ← IO.ofExcept (state.checkDeploymentStartup deployment)
  match accepted : state.checkDeploymentStartup deployment (some source) with
  | .error why => throw (IO.userError why)
  | .ok reused =>
    have ⟨_, installed⟩ := GraphState.checkDeploymentStartup_fullLayout accepted
    have _actual := reused.installed.trans (congrArg Except.ok installed)
    unless reused.units == fresh.units && reused.units > 0 && reused.observations == fresh.observations do
      throw (IO.userError "reusing the schedule changed deployment observations")
  -- Change the files or the link result alone, keeping the checked display.
  let sourceAt (d : Display) : IO (DeploymentSource state.promises state.installed state.layout.installed d
      ((HostPromise.premisesFor state.promises).startupWorld deployment.world)) := do
    let .isTrue same := (inferInstance : Decidable (state.startupDisplay = d))
      | throw (IO.userError "the control changed the startup display")
    return same ▸ source
  let stale := { state with entry := "provider.mjs" }
  let .error "published layout differs from the checked installed program" :=
      stale.checkDeploymentStartup deployment (some (← sourceAt stale.startupDisplay))
    | throw (IO.userError "reused the schedule for a different entry")
  let missing := { state with layout := { state.layout with link := .error "missing split link" } }
  let .error "missing split link" :=
      missing.checkDeploymentStartup deployment (some (← sourceAt missing.startupDisplay))
    | throw (IO.userError "reused the schedule without the candidate link")

private abbrev requestWorld (raises : Bool) : World where
  σ := Nat
  init := 0
  step := fun _ _ _ n => (.unknown "unexpected primitive", n)
  hostRef := fun
    | .binding "ask", n => some (.identity "ask", n)
    | _, _ => none
  talk := fun
    | .host "ask" (.prim .undef) [.prim (.num 1)] false, 0 =>
      (if raises then .throw (.prim (.num 9)) else .done (.prim (.num 1)), 1)
    | _, n => (.unknown "unexpected host call", n)

/-- The provider owns the tag and its captured cell. A throwing reply
leaves the write visible but the entry's result uninitialized. -/
private def installedMoveTest : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "export let seen = 0; export function tag(strings) { seen = 1; return ask(seen); } export const result = tag`x`;")
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init [] file.name input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let move : MoveOperation := ⟨file.name, "provider.mjs", [0, 1], .exact []⟩
    match accepted : graph.apply (.move move) [] with
    | .error why => throw (IO.userError why.reason)
    | .ok next =>
      let .ordered saved := next.layout.proof
        | throw (IO.userError "the move lost ordered links")
      have _sourceInstallation := GraphState.init_installation initialized
      have moves := applyAll_snoc (applyAll_nil (·.apply · []) graph) accepted
      have _candidateInstallation := GraphState.applyAll_installation initialized moves
      let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
      let checked : Checked [] graph.installed next.layout.installed false :=
        .ordered (Eq.mp (congrArg (fun p => OrderedPlacement p next.layout.installed)
          (GraphState.applyAll_context moves).1) saved)
      let output ← IO.ofExcept (LinkedInput.installTemplates next.checked.program next.templates)
      unless (next.checked.program.find templateProviderName).isNone && (output.find templateProviderName).isSome &&
          (output.find move.target).isSome && (SyntaxMatch.programEq output next.layout.installed).isSome do
        throw (IO.userError "missing installed template or provider")
      -- Retargeting result looks harmless on return (both cells hold 1)
      -- but hides its uninitialized read on a throw.
      let wrong := { output with modules := output.modules.map fun m =>
        if m.name != output.entry then m else
          { m with exports := m.exports.map fun (name, localName) =>
            (name, if name == "result" then "seen" else localName) } }
      let .error refusal := checkMoveSchedule [] graph.installed wrong true
        | throw (IO.userError "accepted the earlier write as the result")
      unless refusal.reason.startsWith "entry exports do not resolve to the same live cells" do
        throw (IO.userError refusal.reason)
      for raises in [false, true] do
        let w := requestWorld raises
        match ← checkedTrace pair checked w next.startupDisplay 56 with
        | .normal .. => if raises then throw (IO.userError "lost the source throw")
        | .stopped _ _ _ (.threw value) =>
          unless raises && value == .num 9 do throw (IO.userError "unexpected source throw")
        | _ => throw (IO.userError "source did not reach an ending")
        let some cells := exports w graph.installed | throw (IO.userError "missing source exports")
        let some seen := cells.lookup "seen" | throw (IO.userError "missing seen")
        let some result := cells.lookup "result" | throw (IO.userError "missing result")
        let some moved := exports w output | throw (IO.userError "missing output exports")
        unless seen != result && moved.lookup "seen" == some seen && moved.lookup "result" == some result do
          throw (IO.userError "changed live cells")
        let final ← match Machine.runProgram w next.startupDisplay 64 output with
          | .ok () s => if raises then throw (IO.userError "missing throw") else pure s
          | .throw (.num 9) s => if raises then pure s else throw (IO.userError "unexpected throw")
          | _ => throw (IO.userError "wrong output ending")
        unless (show Nat from final.world.state) == 1 && (readCell seen final matches .ok (.num 1) _) do
          throw (IO.userError "lost the host call or earlier write")
        if raises then
          unless readCell result final matches .throw .. do throw (IO.userError "initialized after throw")
        else unless readCell result final matches .ok (.num 1) _ do throw (IO.userError "lost the reply")

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

/-- Move both hoisted functions to a provider. The entry still calls the
same function with the same callback, even before dispatch has replied. -/
private def orderedGraphTest : IO Unit := do
  let graph ← parseGraph
    "function invoke(fn) { return fn(); } function callback() { return 7; } export const result = invoke(callback);"
  let op := Operation.move ⟨graph.entry, "worker.mjs", [0, 1], .exact []⟩
  match accepted : graph.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "the graph move lost its ordered links")
    have _links := GraphState.apply_orderedLinks accepted ordered
    let output := moved.layout.installed
    let pair ← IO.ofExcept (checkProbePair graph.installed output)
    let ⟨site, left, right⟩ ← IO.ofExcept (MachineDirectCall.shared pair World.probe [] 85 0)
    have _same := MachineCheckpoint.transfer (left.before.trans right.before.symm)
    unless site.rest.isEmpty do throw (IO.userError "expected a terminal callback")
    for program in [graph.installed, output] do
      let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
      let .ok () final := Machine.runProgram World.probe [] 100 program
        | throw (IO.userError "the callback did not complete")
      unless cell == site.result && final.cellAt cell == some ⟨some (.num 7), false⟩ do
        throw (IO.userError "the reply missed the original result cell")
    -- Point the callback import at invoke itself. The program still links
    -- and has the same direct call syntax and order.
    let wrong := { output with modules := output.modules.map fun m =>
      if m.name != graph.entry then m else
        { m with imports := [⟨"worker.mjs", [("invoke", "invoke"), ("invoke", "callback")]⟩] } }
    let linked ← IO.ofExcept (checkLink wrong)
    let ⟨changed, _⟩ ← IO.ofExcept (MachineDirectCall.locate linked 85 0)
    unless changed.callee == site.callee && changed.argument != site.argument && changed.result == site.result do
      throw (IO.userError "expected only the callback argument to change")
    if (checkMoveSchedule [] graph.installed wrong true).isOk then
      throw (IO.userError "accepted a different callback capture")

private abbrev reentrantWorld (raises : Bool) : World where
  σ := Unit
  init := ()
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun msg s =>
    match msg with
    | .host "queueMicrotask" (.prim .undef) [callback] false =>
      (.enqueueMicrotask callback, s)
    | .value (.prim .undef) => (.done (.prim .undef), s)
    | .host "ask" (.prim .undef) [.prim (.num 1)] false =>
      if raises then (.throw (.prim (.num 9)), s) else (.done (.prim (.num 7)), s)
    | _ => (.unknown "unexpected reentrant request", s)

/-- Publish a callback with its live cell in another module. The invoker calls
it reentrantly; its write and queued closure are both visible at the checked
pre-drain checkpoint, including when the callback later throws. -/
private def reentrantOrderedGraphTest : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("export let live = 0; " ++
      "function callback() { live = 1; queueMicrotask(() => { live = 12; }); return ask(1); } " ++
      "function invoke(fn) { return fn(); } " ++
      "export const result = invoke(callback);"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init [] file.name input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let move : MoveOperation := ⟨file.name, "worker.mjs", [0, 1, 2], .exact []⟩
    match accepted : graph.apply (.move move) [] with
    | .error why => throw (IO.userError why.reason)
    | .ok moved =>
      let .ordered saved := moved.layout.proof
        | throw (IO.userError "the graph move lost its ordered links")
      let .isTrue ordered := (inferInstance : Decidable
        ((moved.layout.proof matches .ordered _) = true))
        | throw (IO.userError "the graph move lost ordered-link evidence")
      have _links := GraphState.apply_orderedLinks accepted ordered
      have moves := applyAll_snoc (applyAll_nil (·.apply · []) graph) accepted
      have _installed := GraphState.applyAll_installation initialized moves
      let output ← IO.ofExcept (LinkedInput.installTemplates moved.checked.program moved.templates)
      let some ⟨publishedEq⟩ := SyntaxMatch.programEq output moved.layout.installed
        | throw (IO.userError "the published graph differs from its ordered installation")
      let orderedSource := Eq.mp (congrArg (fun p => OrderedPlacement p moved.layout.installed)
        (GraphState.applyAll_context moves).1) saved
      let checked : Checked [] graph.installed output false :=
        .ordered (Eq.mpr (congrArg (fun p => OrderedPlacement graph.installed p) publishedEq) orderedSource)
      let pair ← IO.ofExcept (checkProbePair graph.installed output)
      let some sourceBindings := exports World.probe graph.installed
        | throw (IO.userError "could not resolve source exports")
      let some publishedBindings := exports World.probe output
        | throw (IO.userError "could not resolve published exports")
      let some liveCell := sourceBindings.lookup "live"
        | throw (IO.userError "missing source live cell")
      let some resultCell := sourceBindings.lookup "result"
        | throw (IO.userError "missing source result cell")
      unless publishedBindings.lookup "live" == some liveCell &&
          publishedBindings.lookup "result" == some resultCell do
        throw (IO.userError "publication changed a live export cell")
      for raises in [false, true] do
        let w := reentrantWorld raises
        let ⟨site, left, right⟩ ← IO.ofExcept (MachineDirectCall.shared pair w [] 85 1)
        have _same := MachineCheckpoint.transfer (left.before.trans right.before.symm)
        unless site.result == resultCell && site.rest.isEmpty do
          throw (IO.userError "the reentrant host call lost its result cell or terminal position")
        let .obj callbackAddr := site.argument
          | throw (IO.userError "the host did not receive the callback")
        let some callbackObject := site.atCall.objAt callbackAddr
          | throw (IO.userError "the callback object was not retained at dispatch")
        let some (.closure _ callbackEnv []) := callbackObject.code
          | throw (IO.userError "the reentrant callback was not a modeled closure")
        unless callbackEnv.vars.lookup "live" == some liveCell do
          throw (IO.userError "the published callback captured a different live cell")
        let trace ← checkedTrace pair checked w moved.startupDisplay 96
        let paused ← match raises, beforeJobs w moved.startupDisplay 112 output with
          | false, .ok () s => pure s
          | true, .throw (.num 9) s => pure s
          | _, _ => throw (IO.userError "the graph did not reach the expected pre-drain checkpoint")
        unless paused.cellAt liveCell == some ⟨some (.num 1), true⟩ do
          throw (IO.userError "the callback write was lost before the job checkpoint")
        let [.microtask (.obj jobAddr)] := paused.jobs.toList
          | throw (IO.userError "the checkpoint did not retain exactly one microtask")
        let some jobObject := paused.objAt jobAddr
          | throw (IO.userError "the queued callback object was not retained")
        let some (.closure _ jobEnv []) := jobObject.code
          | throw (IO.userError "the queued job was not a modeled closure")
        unless jobEnv.vars.lookup "live" == some liveCell do
          throw (IO.userError "the queued closure captured a different live cell")
        match raises, trace with
        | false, .normal .. =>
          unless paused.cellAt resultCell == some ⟨some (.num 7), false⟩ do
            throw (IO.userError "the normal callback result was not initialized before draining")
          let .ok () final := Machine.runProgram w moved.startupDisplay 144 output
            | throw (IO.userError "the published callback did not complete normally")
          unless final.jobs.isEmpty && final.cellAt liveCell == some ⟨some (.num 12), true⟩ &&
              final.cellAt resultCell == some ⟨some (.num 7), false⟩ do
            throw (IO.userError "normal completion lost the queued write or callback result")
        | true, .stopped _ _ _ (.threw value) =>
          unless value == .num 9 && paused.cellAt resultCell == some ⟨none, false⟩ do
            throw (IO.userError "the throwing callback initialized the result or changed its exception")
          let .throw (.num 9) final := Machine.runProgram w moved.startupDisplay 144 output
            | throw (IO.userError "the published callback did not preserve its throw")
          unless final.jobs == paused.jobs && final.cellAt liveCell == some ⟨some (.num 1), true⟩ &&
              final.cellAt resultCell == some ⟨none, false⟩ do
            throw (IO.userError "the throw drained pending work or initialized the result")
        | _, _ => throw (IO.userError "the graph trace reached the wrong ending")

/-- The second argument is unavailable at link time. Use the first reply
to reach the call on the source, then transfer it through the checked move. -/
private def reachedCallTest : IO Unit := do
  let graph ← parseGraph
    ("function save(fn) { return fn; } function read() { return 7; } function invoke(fn) { return fn(); } " ++
      "const saved = save(read); export const result = invoke(saved);")
  let original ← IO.ofExcept graph.originalLink
  let op := Operation.move ⟨graph.entry, "provider.mjs", [0, 1, 2], .exact []⟩
  let moved ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let output := moved.layout.installed
  let pair : CheckedProbePair graph.installed output := ⟨original.link, ← IO.ofExcept moved.layout.link⟩
  let _checked ← IO.ofExcept (checkLinkedMove [] pair)
  -- Run save on each installed link before comparing the operands of invoke.
  -- The lexical cut uses a per-statement budget of 85 + 15.
  let ⟨cut, left, right⟩ ← IO.ofExcept (MachineDirectCall.shared pair World.probe [] 85 1)
  have _same : Machine.runProgram World.probe [] 100 graph.installed =
      Machine.runProgram World.probe [] 100 output :=
    MachineCheckpoint.transfer (left.before.trans right.before.symm)
  let ⟨save, reached⟩ ← IO.ofExcept (MachineDirectCall.locate original.link 85 0)
  let .error "argument unavailable" := MachineSites.locate 85 0 save.rest original.link.ready .lexical
    | throw (IO.userError "expected an uninitialized argument before save")
  let .throw .null stopped := save.resume (.throw .null save.atCall)
    | throw (IO.userError "a failed save reached invoke")
  unless stopped.cellAt save.result == some ⟨none, false⟩ && stopped.cellAt cut.result == some ⟨none, false⟩ do
    throw (IO.userError "a throwing save initialized a binding")
  let cursor : MachineSites.Cursor graph.installed World.probe [] 85 .lexical := ⟨save, reached⟩
  let next ← IO.ofExcept (cursor.next 0 .lexical)
  let site := next.cut
  unless site.rest.isEmpty && site.argument == save.argument &&
      site.atCall.cellAt save.result == some ⟨some save.argument, false⟩ do
    throw (IO.userError "lost the saved callback")
  unless cut.callee == site.callee && cut.argument == site.argument && cut.result == site.result do
    throw (IO.userError "the machine reached a different callback or destination")
  let .ok () final := Machine.runProgram World.probe [] 100 output
    | throw (IO.userError "moved callback did not finish")
  let .ok (.num 7) _ := readCell cut.result final | throw (IO.userError "missing callback result")
  -- Import save as invoke: both calls still return, but the second now
  -- returns the callback itself instead of calling it.
  let wrong := { output with modules := output.modules.map fun m =>
    if m.name != graph.entry then m else
      { m with imports := [⟨"provider.mjs", [("save", "save"), ("read", "read"), ("save", "invoke")]⟩] } }
  let some [("result", cell)] := exports World.probe wrong | throw (IO.userError "missing result")
  let .ok () final := Machine.runProgram World.probe [] 100 wrong | throw (IO.userError "control did not finish")
  let .ok (.obj fn) _ := readCell cell final | throw (IO.userError "expected the callback itself")
  unless cell == cut.result && cut.argument == .obj fn do
    throw (IO.userError "the control changed the saved callback or result cell")
  let changed : CheckedProbePair graph.installed wrong := ⟨original.link, ← IO.ofExcept (checkLink wrong)⟩
  let .error "different direct call" := MachineDirectCall.shared changed World.probe [] 85 1
    | throw (IO.userError "expected a different callee after saving the callback")
  if (checkMoveSchedule [] graph.installed wrong).isOk then
    throw (IO.userError "accepted a retargeted second callee")

open CoreJS.HoistedFunctionLink in
/-- The first phase supplies the functions, the second owns the call.
The entry re-exports two different cells holding the very same function. -/
private def terminalExportTest : IO Unit := do
  let graph ← parseGraph
    "function identity(fn) { return fn; } export function callback() { return 7; } export const result = identity(callback);"
  let original ← IO.ofExcept graph.originalLink
  let ops := [Operation.batch [{ source := graph.entry, target := "functions.mjs", units := [0, 1], importOrder := .declared [] }] [(graph.entry, ["functions.mjs"])] .preserve,
    .batch [{ source := graph.entry, target := "call.mjs", units := [2], importOrder := .declared ["functions.mjs"] }] [(graph.entry, ["functions.mjs", "call.mjs"])] .preserve]
  match accepted : applyAll (·.apply · []) graph ops,
      resolved : EntryExports.resolve graph.installed.entry original.link.linked with
  | .error why, _ => throw (IO.userError (toString why))
  | .ok moved, .ok cells =>
    let .isTrue ordered := (inferInstance : Decidable ((moved.layout.proof matches .ordered _) = true))
      | throw (IO.userError "the last phase lost ordered evidence")
    let output := moved.layout.installed
    let some ⟨site, checked⟩ := (terminalCall? original.link).attach
      | throw (IO.userError "expected a single executable call")
    let .isTrue exported := (inferInstance : Decidable (("result", site.result) ∈ cells))
      | throw (IO.userError "the entry did not export the terminal call")
    -- One source check covers the actual target, even if a handler writes
    -- before throwing. A return must bind its value in that same state.
    let written := { original.link.ready with out := #["handler write"], region := site.id + 1 }
    have _replies : ∃ f, let target := MachineTerminalCall.cut World.probe [] 85 original.link.ready site f
        MachineSites.Reached output [] target ∧
        target.resume (.throw .null written) = .throw .null written ∧
        target.resume (.ok .null written) = .ok () {written.assign site.result .null with region := 0} := by
      obtain ⟨_, ⟨f, _, reached, replies⟩, _⟩ :=
        GraphState.applyAll_checkedTerminalExport accepted ordered checked resolved exported World.probe [] 85
      exact ⟨f, reached, replies (.throw .null written), replies (.ok .null written)⟩
    let units := fun name => (output.find name).map fun m => m.body.map Prod.fst
    unless units "functions.mjs" == some [0, 1] && units "call.mjs" == some [2] &&
        units output.entry == some [] do
      throw (IO.userError "expected two extracted phases and an empty entry body")
    let wrong := { output with modules := output.modules.map fun m =>
      if m.name != output.entry then m else
        { m with exports := m.exports.map fun (name, localName) =>
          (name, if name == "result" then "callback" else localName) } }
    let some callback := cells.lookup "callback" | throw (IO.userError "missing exported callback")
    if callback == site.result then throw (IO.userError "expected distinct live cells")
    let some bad := terminalCall? (← IO.ofExcept (checkLink wrong))
      | throw (IO.userError "the wrong export also changed the call")
    unless bad.result == site.result && bad.argument == site.argument && bad.callee == site.callee do
      throw (IO.userError "the control changed the terminal request")
    for (p, expected) in [(output, site.result), (wrong, callback)] do
      let some names := exports World.probe p | throw (IO.userError "the entry did not link")
      unless names.lookup "result" == some expected do throw (IO.userError "unexpected result address")
      let .ok () paused := beforeJobs World.probe [] 100 p | throw (IO.userError "terminal call did not return")
      let .ok returned _ := readCell expected paused | throw (IO.userError "uninitialized pre-drain export")
      unless returned == site.argument do throw (IO.userError "wrong terminal result at the checkpoint")
      let .ok () final := Machine.runProgram World.probe [] 100 p | throw (IO.userError "the call did not finish")
      let .ok value _ := readCell expected final | throw (IO.userError "uninitialized export")
      unless value == site.argument do throw (IO.userError "expected the same callback value")
    let .error refusal := checkMoveSchedule [] graph.installed wrong true
      | throw (IO.userError "accepted the callback cell in place of the result cell")
    unless refusal.reason.startsWith "entry exports do not resolve to the same live cells" do
      throw (IO.userError refusal.reason)
  | _, _ => throw (IO.userError "expected entry exports")

-- A diagnostic cannot supply a certificate for a different world, bound
-- or display, even with the same original and promise profile.
example {p ps} (link : CheckedLink p World.probe []) (base _other : World)
    (display _otherDisplay : Display) :
    Except String (PLift (StartupCompletes ps p display (ReferenceRun.select link ps base).1 referenceFuel)) := by
  let w := (ReferenceRun.select link ps base).1
  let cert := (ReferenceRun.of link ps base display).certificate
  fail_if_success have : Except String (PLift (StartupCompletes ps p display _other referenceFuel)) := cert
  fail_if_success have : Except String (PLift (StartupCompletes ps p display w 0)) := cert
  fail_if_success have : Except String (PLift (StartupCompletes ps p _otherDisplay w referenceFuel)) := cert
  exact cert

/-- The two independently valid splits compute the same result but put
different literals in the worker. Only one is the certified installation. -/
private def graphReadbackTest : IO Unit := do
  let graph ← parseGraph "const left = 40; const right = 2; export const answer = left + right;"
  let split (unit : Nat) : IO GraphState := do
    let .ok next := graph.apply (.move ⟨graph.entry, "part.mjs", [unit], .exact []⟩) [] |
      throw (IO.userError "expected an independent literal move")
    return next
  let exchanged ← split 1
  let ordered ← split 0
  if exchanged.layout.proof matches .ordered _ then
    throw (IO.userError "expected an exchange, not ordered links")
  let raw : Except String CoreJS.Program := .ok exchanged.checked.program
  let ⟨installed⟩ ← IO.ofExcept (exchanged.checkInstallation raw)
  if exactRun : exchanged.layout.strength = .allOutcomes then
    let .ok link := checkLink exchanged.installed | throw (IO.userError "link failed")
    let ⟨completed⟩ ← IO.ofExcept (ReferenceRun.of link exchanged.promises (display := exchanged.startupDisplay)).certificate
    let target ← IO.ofExcept exchanged.layout.link
    let ⟨matched⟩ ← IO.ofExcept (checkStartup completed ⟨⟨link, target⟩, exchanged.layout.proof⟩ exactRun)
    have checked := exchanged.readback (placementOnly := false) (actual := raw) rfl installed (fun _ => matched)
    have _startup := checked.startup rfl _ installed
    pure ()
  else throw (IO.userError "expected exact startup evidence")
  if (exchanged.checkInstallation (.ok ordered.checked.program)).isOk then
    throw (IO.userError "readback accepted another valid graph with the same exports")

/-- A refused batch has already planned its first move. Neither it nor a
trailing stale request contributes a level. Moving the second literal
instead of the first gives equal runs by exchange, without ordered links. -/
private def keepGoingTest : IO Unit := do
  let graph ← parseGraph "const a = 1; const b = 2; export const result = a + b;"
  let some [("result", cell)] := exports World.probe graph.installed | throw (IO.userError "missing result")
  let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
  for unit in [0, 1] do
    let move : MoveOperation := ⟨graph.entry, "kept.mjs", [unit], .exact []⟩
    let stale := { move with target := "stale.mjs" }
    let batch := Operation.batch [{ move with importOrder := .declared [] },
      { stale with importOrder := .declared [] }] [(graph.entry, [move.target, stale.target])]
    let ops := [batch, .move move, .move stale]
    match run : applyKeepGoing step (graph, #[]) ops with
    | ((next, levels), refused) =>
      have _replay := applyKeepGoing_replay run
      let [first, last] := refused | throw (IO.userError "expected two refusals")
      unless first.operation == 1 && first.refusal.implicated == some [2] && last.operation == 3 &&
          acceptedNumbers ops.length refused == [2] && levels.toList == [some (.allOutcomes, [move])] do
        throw (IO.userError "the failed batch leaked into the accepted steps")
      if ordered : (next.layout.proof matches .ordered _) = true then
        unless unit == 0 do throw (IO.userError "the exchange gained ordered evidence")
        have links := GraphState.applyKeepGoing_orderedLinks run ordered
        have _exports := links.sameExports
        pure ()
      else unless unit == 1 do throw (IO.userError "the stale request lost ordered evidence")
      let output := next.layout.installed
      unless (output.find stale.target).isNone && exports World.probe output == some [("result", cell)] do
        throw (IO.userError "the refused move changed the graph or the public cell")
      let .ok () final := Machine.runProgram World.probe [] 16 output | throw (IO.userError "the retained graph stopped")
      let .ok (.num 3) _ := readCell cell final | throw (IO.userError "wrong retained result")

/-- A dependency moves its tag, then its site. The middle request omits
the new dependency. The template registry exists only in the installed
program, and the entry observes just one of the library's two sevens. -/
private def checkedLayoutTest : IO Unit := do
  let add (input : GraphInput) (name text : String) : Except String GraphInput := do
    let parsed ← NativeJs.resolveSource text
    input.push (← GraphModule.fromAST name parsed.program)
  let entry := "entry.mjs"
  let library := "library.mjs"
  let input ← IO.ofExcept (add {} entry "import { answer } from './library.mjs'; export const result = answer;")
  let input ← IO.ofExcept (add input library
    "export function tag(strings) { return 7; } export const answer = tag`x`; export const twin = 7;")
  match initialized : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let tag : MoveOperation := ⟨library, "tag.mjs", [0], .exact []⟩
    let site : MoveOperation := ⟨library, "site.mjs", [1], .exact [tag.target]⟩
    let bad := { site with target := "missing-import.mjs", importOrder := .exact [] }
    let ops := [Operation.move tag, .move bad, .move site]
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match run : applyKeepGoing step (graph, #[]) ops with
    | ((next, levels), refused) =>
      let [failure] := refused | throw (IO.userError "expected just the middle refusal")
      unless failure.operation == 2 && failure.refusal.reason.contains "dependency import order" &&
          levels.toList == [some (.allOutcomes, [tag]), some (.allOutcomes, [site])] do
        throw (IO.userError failure.refusal.reason)
      let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
        | throw (IO.userError "the retained steps lost their ordered schedule")
      have _layout := GraphState.applyKeepGoing_checkedLayout initialized run ordered World.probe []
      let raw := next.checked.program
      let output ← IO.ofExcept (LinkedInput.installTemplates raw next.templates)
      discard <| IO.ofExcept (next.checkInstallation (.ok raw))
      let stripped := { next with templates := [] }
      if (stripped.checkInstallation (.ok raw)).isOk then
        throw (IO.userError "accepted a tagged graph without its template provider")
      unless (raw.find templateProviderName).isNone && (output.find templateProviderName).isSome &&
          (raw.find tag.target).isSome && (raw.find site.target).isSome && (raw.find bad.target).isNone &&
          (SyntaxMatch.programEq output next.layout.installed).isSome do
        throw (IO.userError "the accepted layout did not reconstruct the installed program")
      let cells (p : CoreJS.Program) : IO EntryExports.Bindings := do
        let link ← IO.ofExcept (checkLink p)
        IO.ofExcept (EntryExports.resolve library link.linked)
      let original ← cells graph.installed
      let some answer := original.lookup "answer" | throw (IO.userError "missing answer")
      let some twin := original.lookup "twin" | throw (IO.userError "missing twin")
      let actual ← cells output
      unless answer != twin && actual.lookup "answer" == some answer && actual.lookup "twin" == some twin do
        throw (IO.userError "the library lost a public cell")
      let .ok () final := Machine.runProgram World.probe [] 64 output | throw (IO.userError "the tagged call stopped")
      for addr in [answer, twin] do
        let .ok (.num 7) _ := readCell addr final | throw (IO.userError "expected equal values")
      -- Redirect only the unused export. Even ordered links for the entry
      -- do not suffice to establish the graph-wide public cell property.
      let wrong := { output with modules := output.modules.map fun m =>
        if m.name != library then m else
          { m with exports := m.exports.map fun (name, localName) =>
            (name, if name == "twin" then "answer" else localName) } }
      unless (← cells wrong).lookup "twin" == some answer &&
          (checkMoveSchedule [] graph.installed wrong matches .ok (.ordered _)) do
        throw (IO.userError "the control did not isolate the non-entry export")

end EsmSplit.Approaches.Operations

public def main : IO Unit := do
  EsmSplit.Approaches.Operations.test
  EsmSplit.Approaches.Operations.scheduleTest
  EsmSplit.Approaches.Operations.throwTest
  EsmSplit.Approaches.Operations.endingReadTest false
  EsmSplit.Approaches.Operations.endingReadTest true
  EsmSplit.Approaches.Operations.publicationTest
  EsmSplit.Approaches.Operations.deploymentReuseTest
  EsmSplit.Approaches.Operations.hostApplyTest
  EsmSplit.Approaches.Operations.installedMoveTest
  EsmSplit.Approaches.Operations.orderedGraphTest
  EsmSplit.Approaches.Operations.reentrantOrderedGraphTest
  EsmSplit.Approaches.Operations.reachedCallTest
  EsmSplit.Approaches.Operations.terminalExportTest
  EsmSplit.Approaches.Operations.graphReadbackTest
  EsmSplit.Approaches.Operations.keepGoingTest
  EsmSplit.Approaches.Operations.checkedLayoutTest
