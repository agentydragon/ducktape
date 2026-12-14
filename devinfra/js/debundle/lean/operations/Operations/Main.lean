module

public import Operations.ScheduleReport
public import Operations.Deployment
public import Operations.DeploymentStartup
public import Operations.Discover
public import Operations.Graph
public import Operations.GraphTrace
public import Operations.FrameMap
public import Operations.FreshGlobal
public import Operations.Move
public import Operations.NodeVm
public import Operations.OrderedDelivery
public import Operations.Reference
public import Operations.RegistrationConfig
public import Operations.Resolved
public import Operations.SelectorCandidates
public import Operations.SelectorCoverage
public import Operations.SelectorOutput
public import Operations.SelectorReadback
public import Operations.SelectorResolution
public import Operations.SelectorSpecTree
public import Operations.UnitTrace
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex
public import EsmSplit.CoreJS.ConstructedOutput
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.NativeSource
public import EsmSplit.ESTreeEmit
public import EsmSplit.ESTreeUnits
public import EsmSplit.ModuleFiles

public section

open Lean (Json)
open EsmSplit.ModuleFiles
open CoreJS.LinkedBehavior (Strength)

namespace EsmSplit.Approaches.Operations

private def moveOperation (json : Json) : Except String MoveOperation := do
  let source ← json.getObjValAs? String "source"
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  -- A listed order is the target's declared import list; an omitted one is checked as empty.
  let importOrder ←
    match json.getObjVal? "importOrder" with
    | .ok value => .declared <$> (value.getArr? >>= (·.toList.mapM (·.getStr?)))
    | .error _ => pure (.exact [])
  return { source, target, units, importOrder }

/-- A request's `imports`: declared import lists of modules that exist before it. -/
private def declaredImports (json : Json) : Except String (List (String × List String)) :=
  match json.getObjVal? "imports" with
  | .error _ => pure []
  | .ok declared => do
    (← declared.getObj?).toList.mapM fun (module, order) => do
      return (module, ← (← order.getArr?).toList.mapM (·.getStr?))

private def operation (json : Json) : Except String Operation := do
  let op ← match json.getObjVal? "op" with
    | .ok (.str value) => pure (some value)
    | .ok _ => throw "operation `op` must be a string when present"
    | .error _ => pure none
  match op with
  | some "rename" =>
    return .rename {
      module := ← json.getObjValAs? String "module"
      binding := ← json.getObjValAs? String "binding"
      to := ← json.getObjValAs? String "to" }
  | some "phases" =>
    let source ← json.getObjValAs? String "source"
    let phases ← json.getObjValAs? (Array Json) "phases"
    if phases.isEmpty then throw "expected at least one startup phase"
    let phases ← phases.toList.mapM fun phase => do
      return (⟨← phase.getObjValAs? String "target", ← phase.getObjValAs? (List Nat) "units"⟩ : StartupPhase)
    return .phases source phases
  | some "batch" =>
    let moves ← json.getObjValAs? (Array Json) "moves"
    if moves.isEmpty then throw "a batch needs at least one move"
    let imports ← declaredImports json
    let moves ← moves.toList.zipIdx.mapM fun (move, k) => do
      if let .ok op := move.getObjVal? "op" then
        unless op == .str "move" do throw s!"move {k + 1}: a batch holds only moves"
      (moveOperation move).mapError fun why => s!"move {k + 1}: {why}"
    return .batch moves imports
  | some "move" | none =>
    -- A move that redeclares existing modules' imports is a batch of one, on the graph route.
    match ← declaredImports json with
    | [] => return .move (← moveOperation json)
    | imports => return .batch [← moveOperation json] imports
  | some other => throw s!"unknown operation `{other}`"

private def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

private def operations (json : Json) : Except String (List Operation) := do
  let .arr rows := json | throw "expected a JSON array of operations"
  if rows.isEmpty then throw "expected at least one operation"
  rows.toList.zipIdx.mapM fun (item, i) =>
    (operation item).mapError fun why => s!"operation {i + 1}: {why}"

/-- The module name of a dependency-free input at path `name`: its first operation's module.
An input that uses `import()` or `import.meta` resolves against its path, so it keeps it. -/
private def logicalEntry (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation) :
    Except String String := do
  let some module := requests.head?.bind (·.modules.head?) | throw "expected at least one operation"
  if module != name && (← LocationUses.scan [(name, nodes)]).dependent then
    throw s!"the operation module `{module}` must name the input `{name}`, which uses import() or import.meta"
  return module

/-- Record a refused operation in `refusal` before failing. -/
private def ofLog (refusal : IO.Ref (Option LogRefusal)) : Except LogRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal.set (some refused)
    throw (IO.userError (toString refused))

/-- Apply operations in order. Without `keepGoing` the first refusal refuses
the log (`applyAll`) and is recorded in `refusal`; with it, refused operations
are skipped and returned (`applyKeepGoing`). -/
private def applyOperations {σ α : Type} (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) : IO (σ × List LogRefusal) :=
  if keepGoing then pure (applyKeepGoing step init operations)
  else return (← ofLog refusal (applyAll step init operations), [])

/-- Pair the levels of the accepted operations with their numbers. -/
private def numberLevels (accepted : List Nat) (levels : Array (Option Level)) : List (Nat × Level) :=
  (accepted.zip levels.toList).filterMap fun (n, level) => level.map (n, ·)

/-- Execute either operation-log backend with the same numbering and keep-going rules. -/
private def checkLog {σ : Type} (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (strength : σ → Strength) (step : σ → Operation → Except Refusal σ)
    (init : σ) (requests : List Operation) : IO (σ × List (Nat × Level) × List LogRefusal) := do
  let ((state, levels), refused) ← applyOperations keepGoing refusal (leveled strength step) (init, #[]) requests
  return (state, numberLevels (acceptedNumbers requests.length refused) levels, refused)

/-- What an accepted move or batch proved, and how much of it the reference run covers. -/
private structure Proved where
  operation : Nat
  strength : Strength
  coverage : Coverage

private def Proved.toJson (p : Proved) : Json :=
  Json.mkObj [("operation", Lean.toJson p.operation), ("level", .str p.strength.label),
    ("coverage", .str p.coverage.label)]

/-- The verdict's guarantee report: each accepted move or batch, and the reference run. -/
private structure Report where
  strength : Strength
  proved : List Proved
  reference : Json
  allOutcomesFailure : Option AllOutcomesFailure := none

/-- Classify each level's moved units against the reference run; `ids` gives a move's linked unit ids. -/
private def guaranteeReport {ps original display} (run : ReferenceRun ps original display) (strength : Strength) (locate : Nat → Option (String × Nat)) (ids : MoveOperation → List Nat)
    (levels : List (Nat × Level)) (world : String) : Report :=
  { strength, proved := levels.map fun (operation, strength, moves) =>
      { operation, strength, coverage := run.coverage (moves.flatMap ids) }
    reference := run.toJson locate world }

/-- Linked unit ids: a move's units are ordinals of the original file of its source module. -/
private def GraphState.unitIds (state : GraphState) (move : MoveOperation) : List Nat :=
  match state.parts.toList.find? (·.modules.any (·.name == move.source)) with
  | some part => move.units.map fun unit =>
      (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)).toNat
  | none => []

private def GraphState.locate (state : GraphState) (id : Nat) : Option (String × Nat) :=
  (state.locateUnit (GraphUnitId.ofNat id)).map fun (source, ordinal) => (source, ordinal.toNat)

/-- A deployment chooses both the reference world and how to lower ambient
names. The default and Window retain open-world binding observations. -/
private inductive Deployment where
  | reference (errorRealm : Option CoreJS.ErrorRealmSnapshot) (allowCompilation : Bool) (freshGlobals absentGlobals : List String)
  | standalone
  | nodeNativeSource (observations : NodeObservations)
  | nodeVm (observations : NodeObservations)
  | window (configured : WindowDeployment)

private def standaloneJson : Json :=
  Json.mkObj [("version", .num 1), ("profile", .str CoreJS.HostProfile.standaloneECMAScript.label)]

private def nodeSourceFields : List (String × Json) :=
  [("version", .num 1), ("node", .str "22.23.5"),
   ("callee", .str CoreJS.IntrinsicName.functionPrototypeToString),
   ("receiver", .str CoreJS.NativeSource.Receiver.hasOwnProperty.identity),
   ("source", .str CoreJS.NativeSource.Receiver.hasOwnProperty.source)]

/-- Only the isolated VM accepts additional callable observations. WeakMap
keeps its existing tagLookup and weakMapToString records. -/
private def vmCallables : List (String × CoreJS.NativeSource.Receiver) :=
  [("create", .create), ("map", .map), ("set", .set), ("dataView", .dataView)]

private def optionalNodeSources (isolated : Bool) : List (String × CoreJS.NativeSource.Receiver) :=
  [("weakMapSource", .weakMap)] ++
    (if isolated then (("object", .object) :: ("defineProperty", .defineProperty) :: vmCallables).map
      fun (key, r) => (key ++ "Source", r) else [])

private def optionalNodeTags (isolated : Bool) : List (String × CoreJS.NativeSource.Receiver) :=
  ("defineProperty", .defineProperty) :: (if isolated then vmCallables else [])

/-- Optional observations apply only within the selected Node realm. -/
private def nodeJson (observations : NodeObservations) (isolated : Bool) : Json :=
  let fields := if isolated then
      ("profile", Json.str "node-isolated-vm") ::
        ("codeGeneration", Json.mkObj [("strings", .bool true)]) :: nodeSourceFields
    else ("profile", Json.str "node-native-source") :: nodeSourceFields
  let fields := if isolated && !observations.globals.isEmpty then
      let properties := observations.globals.map fun c =>
        (c.key, Json.mkObj [("receiver", .str "globalThis"), ("value", .str c.identity),
          ("writable", .bool true), ("enumerable", .bool false), ("configurable", .bool true),
          ("prototype", .str CoreJS.Function.prototypeHandle)])
      ("globalConstructors", Json.mkObj properties) :: fields
    else fields
  let fields := (optionalNodeSources isolated).foldl (fun fields (key, receiver) =>
    if observations.extraSources.contains receiver then
      let observation := Json.mkObj [("callee", .str CoreJS.IntrinsicName.functionPrototypeToString),
        ("receiver", .str receiver.identity), ("arguments", .arr #[]), ("source", .str receiver.source)]
      (key, observation) :: fields
    else fields) fields
  let lookup := fun (receiver key : String) (own : Bool) =>
    [("receiver", Json.str receiver), ("key", .str key),
     ("prototype", .str CoreJS.Function.prototypeHandle), ("own", .bool own)]
  let fields := if observations.weakMapTag then
      let tag := lookup CoreJS.CollectionKind.weakMap.identity CoreJS.WellKnownSymbol.toStringTag.description false
      ("tagLookup", Json.mkObj tag) :: fields
    else fields
  let fields := (optionalNodeTags isolated).foldl (fun fields (key, receiver) =>
    if let some method := observations.tags.lookup receiver then
      let tag := lookup receiver.identity CoreJS.WellKnownSymbol.toStringTag.description method.own
      let tag := if method.ordinaryCallable then ("ordinaryCallable", Json.bool true) :: tag else tag
      (key ++ "Tag", Json.mkObj tag) :: fields
    else fields) fields
  let fields := if observations.inheritedCall then
      let method := lookup CoreJS.Object.prototypeToStringHandle "call" false
      ("inheritedCall", Json.mkObj (("value", .str CoreJS.IntrinsicName.functionCall) :: method)) :: fields
    else fields
  let fields := if observations.weakMapToString then
      let call := Json.mkObj [("callee", .str CoreJS.Object.prototypeToStringHandle),
        ("receiver", .str CoreJS.CollectionKind.weakMap.identity), ("arguments", .arr #[]),
        ("result", .str "[object Function]")]
      ("weakMapToString", call) :: fields
    else fields
  Json.mkObj fields

private def Deployment.parse (json : Json) : Except String Deployment := do
  let name ← (json.getObjValAs? String "profile").mapError fun error => s!"deployment.profile: {error}"
  if name == "window" then return .window (← WindowDeployment.parse json)
  if name == "node-native-source" || name == "node-isolated-vm" then
    let methodTag (key : String) : Option MethodTag := do
      let tag ← (json.getObjVal? key).toOption
      let own ← (tag.getObjValAs? Bool "own").toOption
      return { own, ordinaryCallable := (tag.getObjValAs? Bool "ordinaryCallable").toOption.getD false : MethodTag }
    let isolated := name == "node-isolated-vm"
    let globals := (json.getObjVal? "globalConstructors").toOption
    let observations : NodeObservations := {
      globals := VmConstructor.all.filter fun c => globals.any fun g => (g.getObjVal? c.key).isOk
      weakMapTag := (json.getObjVal? "tagLookup").isOk
      tags := (optionalNodeTags isolated).filterMap fun (key, receiver) =>
        (methodTag (key ++ "Tag")).map (receiver, ·)
      inheritedCall := (json.getObjVal? "inheritedCall").isOk
      weakMapToString := (json.getObjVal? "weakMapToString").isOk
      extraSources := (optionalNodeSources isolated).filterMap fun (key, receiver) =>
        if (json.getObjVal? key).isOk then some receiver else none }
    if (observations.tags.lookup .dataView).isSome || observations.extraSources.contains .dataView then
      unless observations.globals.contains .dataView do
        throw "DataView observations require the measured globalConstructors.DataView property"
    if observations.weakMapToString && !observations.weakMapTag then
      throw "weakMapToString requires the constructor's tagLookup observation"
    if isolated then
      unless json == nodeJson observations true do
        throw "node-isolated-vm requires exact Node observations and codeGeneration.strings set to true"
      return .nodeVm observations
    unless json == nodeJson observations false do
      throw "node-native-source requires the exact pinned Node source and prototype observations"
    return .nodeNativeSource observations
  unless name == CoreJS.HostProfile.standaloneECMAScript.label do
    throw s!"unsupported deployment.profile {repr name} (expected window, node-native-source, node-isolated-vm or standalone-ecmascript)"
  unless json == standaloneJson do
    throw "standalone-ecmascript requires exactly version 1 and profile"
  return .standalone

private def Deployment.profile : Deployment → CoreJS.HostProfile
  | .standalone => .standaloneECMAScript
  | _ => .openWorldReferences

private def Deployment.world (d : Deployment) (ps : List CoreJS.HostPromise) : CoreJS.World :=
  match d with
  | .window d => d.world
  | .nodeVm observations => nodeVmWorld ps observations
  | .nodeNativeSource observations => observations.world (referenceWorld [])
  | .reference errorRealm allowCompilation keys absent =>
    let base := referenceWorld ps errorRealm allowCompilation
    if keys.isEmpty && absent.isEmpty then base
    else FreshGlobal.without (FreshGlobal.world base keys) absent
  | .standalone => referenceWorld []

private def Deployment.json? : Deployment → Option Json
  | .reference .. => none
  | .standalone => some standaloneJson
  | .nodeNativeSource observations => some (nodeJson observations false)
  | .nodeVm observations => some (nodeJson observations true)
  | .window d => some d.json

private def Deployment.startup? : Deployment → Option WindowDeployment
  | .window d => if d.checkStartup then some d else none
  | _ => none

/-- Where the guarantee report goes, and the reference run's wall-clock budget. -/
private structure ReportSink where
  budgetMs : UInt32
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none
  placementOnly : Bool
  reportExchanges : Bool
  startup : IO.Ref (Option Json)
  deployment : Deployment
  callback : Option RegistrationConfig.Config

private def ReportSink.worldName (sink : ReportSink) : String :=
  if sink.callback.isSome then "callback-registration"
  else if sink.deployment.json?.isSome then "deployment" else "reference"

private def ReportSink.recordStartup {ps before after display} (sink : ReportSink)
    (_ : sink.placementOnly = false → MatchedStartup ps before after display) : IO Unit := do
  unless sink.placementOnly do
    sink.startup.set (some (Json.mkObj [("world", .str sink.worldName), ("end", .str "normal"),
      ("candidateCertifiedNormal", .bool true)]))

private def ReportSink.check {ps before after} (sink : ReportSink) (display : CoreJS.Display) (strength : Strength)
    (holds : strength.Holds (CoreJS.HostPromise.Worlds ps) before after)
    (link : Except String (CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe []))
    (locate : Nat → Option (String × Nat)) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none)
    (registration : Option { host : RegistrationConfig.Host before // sink.callback = some host.config } := none) :
    IO (PLift (sink.placementOnly = false → MatchedStartup ps before after display)) := do
  let original ← IO.ofExcept link
  if sink.callback.isSome && registration.isNone then
    throw (IO.userError "callback registration requires a checked graph")
  let base := match registration with
    | some ⟨host, _⟩ => host.runtime
    | none => sink.deployment.world ps
  let run ← ReferenceRun.bounded original sink.budgetMs ps base display
  let report := guaranteeReport run strength locate ids levels sink.worldName
  sink.report.set (some { report with
    allOutcomesFailure := if sink.placementOnly && !sink.reportExchanges then none else allOutcomesFailure.map Thunk.get })
  if preview : sink.placementOnly then return ⟨fun h => by simp [preview] at h⟩
  let .isTrue exactProof := (inferInstance : Decidable (strength = .allOutcomes)) |
    throw (IO.userError s!"startup requires all-outcomes equivalence; the final layout proves {strength.label}")
  let ⟨completed⟩ ← IO.ofExcept run.certificate
  return ⟨fun _ => completed.transfer holds exactProof⟩

/-- Keep registration tied to the state passed to the selector and output checks. -/
private structure GraphReport (sink : ReportSink) (state : GraphState) : Prop where
  matched : sink.placementOnly = false → MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay
  registered : ∀ config, sink.callback = some config → Nonempty (RegistrationConfig.Checked state config)

private abbrev ReportedGraph (sink : ReportSink) := { state : GraphState // GraphReport sink state }

private def GraphState.report (state : GraphState) (sink : ReportSink) (levels : List (Nat × Level)) :
    IO (PLift (GraphReport sink state)) := do
  let check registration := sink.check state.startupDisplay state.layout.strength state.layout.holds
    (state.originalLink.map (·.link)) state.locate state.unitIds levels state.layout.allOutcomesFailure registration
  match h : sink.callback with
  | none =>
    let ⟨matched⟩ ← check none
    return ⟨matched, by simp [h]⟩
  | some config =>
    let v ← IO.ofExcept (RegistrationConfig.validate state config)
    let ⟨host, same⟩ := v.host
    let ⟨matched⟩ ← check (some ⟨host, by rw [same, h]⟩)
    return ⟨matched, by
      intro other same
      cases Option.some.inj (same.symm.trans h)
      exact ⟨v⟩⟩

private def checkedGraphLog (promises : List CoreJS.HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (record : List LogRefusal → IO Unit := fun _ => pure ())
    (expected : Option (List Nat) := none) :
    IO { result : ReportedGraph guarantees × List LogRefusal //
      OrderedDelivery.Accepted promises entry input requests existing keepGoing result.1.val ∧
      (keepGoing = true → OrderedDelivery.Ran promises entry input requests existing result.2 result.1.val ∧
        ∀ ids, expected = some ids → OrderedDelivery.Pinned requests result.2 ids) } := do
  let start ← IO.ofExcept (show Except String { s // GraphState.init promises entry input = .ok s } from
    match GraphState.init promises entry input with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  if partialLog : keepGoing then
    match run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | ((state, levels), refused) =>
      -- Save the refusal rows even when a pinned callback subsequently throws.
      let ⟨pinned⟩ ← show IO (PLift (∀ ids, expected = some ids →
          OrderedDelivery.Pinned requests refused ids)) from do
        match chosen : expected with
        | none => return ⟨by simp [chosen]⟩
        | some ids =>
          record refused
          let ⟨proof⟩ ← IO.ofExcept (OrderedDelivery.pin requests refused ids)
          return ⟨by intro other eq; cases Option.some.inj (chosen.symm.trans eq); exact proof⟩
      let ⟨report⟩ ← state.report guarantees (numberLevels (acceptedNumbers requests.length refused) levels)
      if expected.isNone then record refused
      return ⟨(⟨state, report⟩, refused), fun h => by simp [partialLog] at h,
        fun _ => ⟨⟨start.val, levels, start.property, run⟩, pinned⟩⟩
  else
    match run : applyAll (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | .error why => ofLog refusal (.error why)
    | .ok (state, levels) =>
      let ⟨report⟩ ← state.report guarantees (numberLevels (acceptedNumbers requests.length []) levels)
      return ⟨(⟨state, report⟩, []), fun _ => ⟨start.val, start.property, GraphState.applyAll_accepted run⟩,
        fun h => False.elim (partialLog h)⟩

/-- The modules on the ES module linker's depth-first stack at its deepest, entry first
(the walk of `Program.evalOrder`). Linking and evaluating need host stack for this many
nested modules; the model has no stack limit. -/
private partial def deepestImportChain (program : CoreJS.Program) : List String :=
  let rec visit (m : String) (stack : List String) : StateM (Std.HashSet String × List String) Unit := do
    if (← get).1.contains m then return
    let stack := m :: stack
    modify fun (entered, best) => (entered.insert m, if stack.length > best.length then stack else best)
    for dep in ((program.find m).map (·.imports.map (·.source))).getD [] do
      visit dep stack
  ((visit program.entry []).run ({}, [])).2.2.reverse

/-- Refuse an output whose import depth exceeds `limit` (`--max-import-depth`). An emit-time
check outside the proof: it states a host requirement, not a modeled behavior. -/
private def checkImportDepth (program : CoreJS.Program) : Option Nat → Except String Unit
  | none => pure ()
  | some limit =>
    let chain := deepestImportChain program
    if chain.length ≤ limit then pure ()
    else throw s!"output import depth {chain.length} exceeds --max-import-depth {limit}: {" → ".intercalate chain}"

/-- The program to print and the original source data required for readback. -/
private structure OutputLayout where
  profile : CoreJS.HostProfile
  program : CoreJS.Program
  parts : List OutputPart
  nodes : CoreJS.LinkedInput.OriginalUnits
  /-- Restore the original binding identities in a reread module. -/
  restore : String → ESTree.Program → ESTree.Program
  /-- Original paths, where location-dependent units can stay. -/
  pinned : List String
  standIns : List CoreJS.Module := []

private def OutputLayout.decode (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

private def publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (frameMap : Option (IO.Ref (Option Json)))
    (post : Except String CoreJS.Program → Prop)
    (checkReadback : (actual : Except String CoreJS.Program) → actual = .ok layout.program →
      Except String (PLift (post actual))) :
    IO (PLift (∃ files, post (layout.decode absentKeys emptyMap files))) := do
  let program := layout.program
  let parts := layout.parts
  let nodes := layout.nodes
  let restore := layout.restore
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let result ← certifyOutput parts out work
    (collectConstructorOffsets := frameMap.isSome)
    fun readback => do
      let files := readback.files.foldl (init := {}) fun (files : ESTree.Files) name p =>
        files.insert name (restore name p)
      let verified : Except String (PLift (∃ files, post (layout.decode absentKeys emptyMap files))) := do
        CoreJS.ConstructedOutput.checkNoWrittenImports readback.writtenImports
        let actual := layout.decode absentKeys emptyMap files
        let ⟨same⟩ ← CoreJS.ConstructedOutput.checkDecodedOutput actual program
        let ⟨evidence⟩ ← checkReadback actual same
        return ⟨files, evidence⟩
      if verified.isOk then
        if let some sink := frameMap then sink.set (some (← FrameMap.build parts nodes layout.pinned program readback files))
      pure verified
  IO.ofExcept result

private def graphOutput (state : GraphState) (profile : CoreJS.HostProfile)
    (parsed : Option NativeJs.ResolvedProgram := none) :
    IO { layout : OutputLayout // layout.program = state.checked.program } := do
  let graph := state.checked
  let mut parts := #[]
  for part in graph.parts do
    let file := part.file
    let verbatim := match part.modules with
      | [m] => part.renames.isEmpty && m.imports == part.original.imports
      | _ => false
    let programs ← if verbatim then pure ((∅ : ESTree.Files).insert file.name file.ast)
      else IO.ofExcept (ESTreeEmit.corePrograms ⟨file.name, part.modules⟩ graph.nodes file.source (some file.name)
          part.renames.display)
    let output : OutputPart :=
      { programs := programs
        source := file.source
        sourceNodes := file.nodes
        constructorOffsets := file.constructorOffsets
        verbatim := verbatim
        writtenImports := file.writtenImports
        standIn := part.standIn
        renames := part.renames
        parsed := parsed }
    parts := parts.push output
  let paths := graph.parts.toArray.flatMap fun part => part.file.nodes.map fun _ => part.file.name
  let restore (module : String) (p : ESTree.Program) : ESTree.Program :=
    match graph.parts.find? (·.modules.any (·.name == module)) with
    | some part =>
      restoreProgram part.renames.restore
        (fun name => name != part.file.name && part.modules.any (·.name == name)) module p
    | none => p
  return ⟨{
    profile
    program := graph.program
    parts := parts.toList
    nodes := { nodes := graph.nodes, paths }
    restore
    pinned := graph.parts.map (·.file.name)
    standIns := graph.parts.filterMap fun part => if part.standIn then some part.original else none }, rfl⟩

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
private def publishGraph (sink : ReportSink) (checked : ReportedGraph sink)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (parsed : Option NativeJs.ResolvedProgram := none)
    (selection : Except String CoreJS.Program → Prop := fun _ => True)
    (selected : ∀ actual, actual = .ok checked.val.checked.program → selection actual := by
      intros; trivial)
    (delivery : ∀ {spec}, RegistrationConfig.Checked checked.val spec → Except String CoreJS.Program → Prop :=
      fun _ _ => True)
    (delivered : ∀ {spec} (v : RegistrationConfig.Checked checked.val spec) {actual},
      checked.val.Readback false actual → delivery v actual := by intros; trivial) : IO CoreJS.Program := do
  let state := checked.val
  let report := checked.property
  let ⟨layout, prepared⟩ ← graphOutput state sink.deployment.profile parsed
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : (actual : Except String CoreJS.Program) → actual = .ok state.checked.program →
        Except String (PLift (post actual))) :
      IO (PLift (∃ files, post (layout.decode absentKeys emptyMap files))) := do
    let ⟨both⟩ ← publish layout out work maxImportDepth absentKeys emptyMap sink.frameMap
      (fun actual => post actual ∧ selection actual) fun actual read => do
        let same := read.trans (congrArg Except.ok prepared)
        let ⟨evidence⟩ ← verify actual same
        return ⟨evidence, selected actual same⟩
    return ⟨by
      obtain ⟨files, evidence, _⟩ := both
      exact ⟨files, evidence⟩⟩
  if let some d := sink.deployment.startup? then
    let startup ← state.boundedDeploymentStartup d sink.budgetMs
    let ⟨published⟩ ← stage startup.Verified fun _ read =>
      .ok ⟨startup.readback read⟩
    sink.startup.set (some (startup.report (layout.decode absentKeys emptyMap) published))
  else
    -- The stage conjoins this evidence with the selector proof on the
    -- same decoded files, before promoting the output directory.
    let post := fun actual => state.Readback sink.placementOnly actual ∧
      (sink.placementOnly = false → ∀ config, sink.callback = some config → config.propagate = false →
        ∃ v : RegistrationConfig.Checked state config, v.Output actual ∧ delivery v actual)
    let ⟨published⟩ ← stage post fun actual read => do
      let ⟨installed⟩ ← state.checkInstallation actual
      let verified := state.readback read installed report.matched
      return ⟨verified, by
        intro certified config selectedConfig _
        obtain ⟨v⟩ := report.registered config selectedConfig
        exact ⟨v, v.readback (certified ▸ verified), delivered v (certified ▸ verified)⟩⟩
    sink.recordStartup (ps := state.promises) (before := state.installed) (after := state.layout.installed)
      (display := state.startupDisplay) fun certified => by
        obtain ⟨_, verified, _⟩ := published
        exact verified.startup certified _ verified.installed
  return layout.program

/-- `record` receives the refused operations once all are checked, before
anything is published. Without `keepGoing`, `refusal` receives the refusal. -/
private def runSource (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) (expected : Option (List Nat)) : IO CoreJS.Program := do
  let parsed ← loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let existing ← (requests.flatMap (·.targets)).filterM fun (target : String) => (root / target).pathExists
  let absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
  let profile := guarantees.deployment.profile
  -- Without dependencies, the first operation's module names the input, as in annotated AST mode.
  let name ← if deps.isEmpty then IO.ofExcept (logicalEntry name entry.nodes requests) else pure name
  let entry := { entry with name }
  IO.ofExcept (validateModulePaths [name])
  let files ← discover entry deps root standIns (requests.flatMap (·.modules))
    absentKeys emptyMap guarantees.frameMap.isSome profile
  let ⟨(graph, refused), strict, partialRun⟩ ←
    checkedGraphLog promises name files requests existing keepGoing refusal guarantees record expected
  if selected : expected.isSome then
    if h : keepGoing then
      let ids := expected.get selected
      let ⟨ran, agreed⟩ := partialRun h
      let pinned := agreed ids (Option.some_get selected).symm
      return ← publishGraph guarantees graph out work maxImportDepth absentKeys emptyMap
        (delivery := RegistrationConfig.Checked.Replayed promises name files requests existing refused ids)
        (delivered := fun {_} v {_} read => RegistrationConfig.Checked.replayed ran pinned v read)
    else throw (IO.userError "accepted callback IDs require --keep-going")
  publishGraph guarantees graph out work maxImportDepth absentKeys emptyMap
    (delivery := RegistrationConfig.Checked.PublishedLog promises name files requests existing keepGoing)
    (delivered := fun {_} v {_} read => RegistrationConfig.Checked.published strict v read)

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
private def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

/-- A refused selector-derived rename, with its category (`RenameRefusal.Category`). -/
private def renameRefusal (number : Nat) (rename : Resolved.Rename) (why : RenameRefusal) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", rename.toJson), ("reason", .str why.reason),
    ("category", .str why.category.toString)]

/-- What a `--keep-going` run reports before it publishes. -/
private structure KeepGoingReport where
  /-- Numbers (from 1) of the accepted operations. -/
  accepted : List Nat := []
  refused : List Json := []
  /-- Refused import-cycle steps of several owners, `(chunk ID, owner)` pairs with the reason.
  Not operations: their owners are retried one at a time, and each owner's final status is
  its retry's. -/
  cycleSteps : List (List ChunkOwner × String) := []
  /-- What the check of each accepted move or batch established, by operation number. -/
  levels : List (Nat × Level) := []

/-- Validated authored-spec options. -/
private structure ResolvedArgs where
  config : String
  modulesRoot : String
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]
  /-- Owners to leave unmoved. -/
  excluded : Array ChunkOwner := #[]
  /-- Whether to check each owner's move on its own instead of all as one batch. -/
  sequential : Bool := false

/-- Raw command-line options before the input mode has been validated. -/
private structure RawResolvedArgs where
  specConfig : Option String := none
  modulesRoot : Option String := none
  chunks : Array String := #[]
  excluded : Array ChunkOwner := #[]
  sequential : Bool := false

private def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  let some config := raw.specConfig | throw "expected --spec-config"
  let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
  pure {
    config
    modulesRoot
    chunks := raw.chunks
    excluded := raw.excluded
    sequential := raw.sequential
  }

/-- Apply selector placements derived from the exact `GraphInput` the caller supplies. -/
private def applyResolved (promises : List CoreJS.HostPromise) (name : String)
    (root out work : System.FilePath) (files : GraphInput) (authored : List (SelectorResolution.Checked files))
    (chunkModules : List Resolved.ChunkModule) (excluded : List ChunkOwner)
    (sequentialMode keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (originalParse : Option NativeJs.ResolvedProgram)
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) : IO CoreJS.Program := do
  let chunks := authored.map (·.chunk)
  let steps ← IO.ofExcept (Resolved.steps files chunks chunkModules excluded)
  let resolved := steps.flatMap (·.moves)
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let initResult ← IO.ofExcept (show Except String { s // GraphState.init promises name files = .ok s } from
    match GraphState.init promises name files with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  let init := initResult.val
  -- Every rename names a chunk's binding, so scan each chunk once.
  let chunkFacts : Std.HashMap String RenameFacts := Std.HashMap.ofList <| files.files.toList.filterMap
    fun (file, _, _) => if chunks.any (·.file == file.name) then some (file.name, RenameFacts.ofNodes file.nodes)
      else none
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts
    | none => RenameFacts.ofNodes file.nodes
  let renamesOf (accepted : List Resolved.Move) := if renameMembers then Resolved.renames accepted else []
  let publish {mode : Bool} {claims : Resolved.RenameClaims}
      (run : SelectorReadback.Selection init existing mode)
      (failed : SelectorCoverage.Refusals run)
      (names : SelectorReadback.Names run.state facts claims) (levels : List (Nat × Level)) := do
    let ⟨covered⟩ ← IO.ofExcept (SelectorCoverage.check authored excluded resolved run failed)
    let ⟨agree⟩ ← IO.ofExcept (SelectorReadback.check chunks run.moves
      (SelectorReadback.operations mode run.steps.toList) names.state)
    let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained authored run.moves = true)) |
      throw (IO.userError "accepted move differs from the authored binding or alias")
    let ⟨evidence⟩ ← names.state.report guarantees levels
    publishGraph guarantees ⟨names.state, evidence⟩ out work maxImportDepth
      (CoreJS.HostPromise.importMetaAbsentKeys promises) files.emptyMap originalParse
      (fun actual => SelectorCoverage.Covers authored excluded resolved run failed ∧
        SelectorResolution.Published authored run names actual)
      (fun _ read => ⟨covered, SelectorResolution.published initResult.property run names agree kept read⟩)
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explain (refused : List (ChunkOwner × String)) (why : Refusal) :=
    ({ excluded, refused } : Resolved.Progress).explainRefusal chunks resolved why
  -- A refusal names the authored import lists of the refused step: all moves of a batch.
  let explainLog {σ : Type} (result : Except LogRefusal σ) : Except String (Except LogRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error r => do
      let refused := if sequentialMode then (steps[r.operation - 1]?.map (·.moves)).getD [] else resolved
      let why ← explain [] r.refusal
      return .error { r with refusal := ({ moves := refused, imports := [] } : Resolved.Step).hint why }
  unless keepGoing do
    moves.set resolved
    let renames := renamesOf resolved
    let (run, found) ← ofLog refusal
      (← IO.ofExcept (explainLog (SelectorReadback.execute init existing sequentialMode steps)))
    -- Renames are numbered after the moves, one per move even in a batch.
    let claims := Resolved.renameClaims renames
    let names ← ofLog refusal (renames.zipIdx.foldlM (init := SelectorReadback.unchanged run.state facts claims)
      fun names (next, i) => (names.push next).mapError fun (why : RenameRefusal) =>
        { operation := resolved.length + i + 1, refusal := Refusal.ofReason why.reason })
    -- An atomic refusal discards the entire rename batch, including any valid prefix.
    renamed.set names.kept.toList
    return ← publish run (SelectorCoverage.noneRefused run) names (numberLevels (acceptedNumbers found.size []) found)
  -- The state also holds each refused owner and its refusal, for later explanations.
  let Progress := Σ run : SelectorReadback.Selection init existing true,
    SelectorCoverage.Refusals run × KeepGoingReport × Array (ChunkOwner × String)
  let step (step : Resolved.Step) : StateT Progress (Except String) (Option Refusal) := do
    let ⟨run, failed, report, owners⟩ ← get
    let number := report.accepted.length + report.refused.length + 1
    match outcome : run.push step with
    | .ok next =>
      set (σ := Progress) ⟨next, failed.advance outcome,
        { report with accepted := report.accepted ++ [number]
                      levels := report.levels ++ [(number, next.state.layout.strength, step.operation.moveOps)] }, owners⟩
      return none
    | .error raw =>
      let why := step.hint (← explain owners.toList raw)
      let pairs := step.moves.map fun move => ({ chunk := move.chunk, owner := move.owner } : ChunkOwner)
      if pairs.length > 1 then
        set (σ := Progress) ⟨run, failed, { report with cycleSteps := report.cycleSteps ++ [(pairs, why.reason)] }, owners⟩
        return some raw
      -- The owner's import-cycle step was refused first: a note on its final refusal.
      let note := (report.cycleSteps.find? fun (members, _) => pairs.all members.contains).map fun (_, reason) =>
        ("cycleStepRefusal", Json.str reason)
      let refused := Json.mkObj ([("operation", Lean.toJson number), ("request", step.toJson)] ++
        why.fields ++ note.toList)
      set (σ := Progress) ⟨run, failed.record outcome, { report with refused := report.refused ++ [refused] },
        owners ++ (pairs.map (·, why.reason)).toArray⟩
      return some raw
  let sequential : IO (Σ mode, Σ run : SelectorReadback.Selection init existing mode,
      SelectorCoverage.Refusals run × KeepGoingReport) := do
    let start := SelectorReadback.empty init existing
    let ((), ⟨run, failed, checked, _⟩) ← IO.ofExcept ((Resolved.convert files chunks chunkModules excluded step).run
      ⟨start, SelectorCoverage.noneRefused start, {}, #[]⟩)
    pure ⟨true, run, failed, checked⟩
  let ⟨_, run, failed, checked⟩ ← if sequentialMode then sequential else
    match ← IO.ofExcept (explainLog (SelectorReadback.execute init existing false steps)) with
    | .ok (run, _) =>
      let accepted := (List.range resolved.length).map (· + 1)
      pure ⟨false, run, SelectorCoverage.noneRefused run,
        { accepted, levels := (accepted.zip resolved).map fun (n, move) => (n, run.state.layout.strength, [move.operation]) }⟩
    | .error refused => do
      batchRefusal.set (some refused)
      sequential
  if checked.accepted.isEmpty && !checked.refused.isEmpty then
    report.set checked
    throw (IO.userError "every operation was refused")
  let accepted := run.moves
  let renames := renamesOf accepted
  let claims := Resolved.renameClaims renames
  let mut names := SelectorReadback.unchanged run.state facts claims
  let mut checked := checked
  for request in renames do
    let number := checked.accepted.length + checked.refused.length + 1
    match names.push request with
    | .ok next =>
      names := next
      checked := { checked with accepted := checked.accepted ++ [number] }
    | .error why => checked := { checked with refused := checked.refused ++ [renameRefusal number request why] }
  moves.set accepted
  renamed.set names.kept.toList
  report.set checked
  publish run failed names checked.levels

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
private def runAuthored (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule) (options : ResolvedArgs)
    (standIns keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (selectorFailure : IO.Ref (Option Json)) (guarantees : ReportSink) : IO CoreJS.Program := do
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let parsed ← loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
    (identifierSpans := renameMembers)
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  -- Resolution filters import priority to owners with claims. Check the
  -- roster first, including chunks missing from the loaded tree entirely.
  let loaded := Std.HashSet.ofList (tree.modules.toList.map fun m => (m.chunk, m.canonicalPath))
  for (chunk, owners) in tree.config.importOrder do
    for owner in owners do
      unless loaded.contains (chunk, owner) do
        throw (IO.userError s!"{chunk}::{owner}: import_order names a missing selector module (.yaml)")
  let sources := (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1)).eraseDups
  let boundSources ← sources.mapM fun chunk => do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let files ← discover entry deps root standIns boundSources
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome guarantees.deployment.profile
  let mut chunks : List (SelectorResolution.Checked files) := []
  for chunk in sources do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    let some (source, _, _) := files.files.find? (fun (source, _, _) => source.name == file)
      | throw (IO.userError s!"chunk {chunk}: module {file} is not reached from the entry")
    if files.standIns.contains file then throw (IO.userError s!"chunk {chunk}: module {file} is an opaque stand-in")
    let modules := tree.modules.filterMap fun module =>
      if module.chunk == chunk then some ({
        path := module.path
        canonicalPath := some module.canonicalPath
        spec := module.contents
      } : SelectorCandidates.ModuleSpec)
      else none
    let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.source.toUTF8)
    let priority := (tree.config.importOrder.find? fun (id, _) => id == chunk).map (·.2) |>.getD #[]
    let chunkImports := (tree.config.chunkImports.find? (·.1 == chunk)).map (·.2)
    let input := {
      chunk
      program := source.ast
      modules
      sourceSha256 := some digest
      importOrder := priority
      chunkImports
    }
    let (resolved, matched) ← match SelectorOutput.resolveChunkWithDiagnostics input with
      | .ok resolved => pure resolved
      | .error failure => do
        selectorFailure.set failure.selectorFailure
        throw (IO.userError failure.reason)
    let checked ← IO.ofExcept (SelectorResolution.certify files modules { chunk, file, placement := resolved } matched)
    chunks := chunks ++ [checked]
  applyResolved promises name root out work files chunks chunkModules options.excluded.toList options.sequential keepGoing
    maxImportDepth renameMembers parsed.resolvedWithSpans moves renamed report refusal batchRefusal guarantees

private partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--sequential" :: rest => resolvedArgs { acc with sequential := true } rest
  | "--spec-config" :: file :: rest => resolvedArgs { acc with specConfig := some file } rest
  | "--modules-root" :: dir :: rest => resolvedArgs { acc with modulesRoot := some dir } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | "--exclude" :: pair :: rest =>
    match pair.splitOn "::" with
    | [chunk, owner] => resolvedArgs { acc with excluded := acc.excluded.push { chunk, owner } } rest
    | _ => throw s!"expected --exclude CHUNK::OWNER, got {pair}"
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [FLAGS] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "--spec-config CONFIG.yaml --modules-root DIR " ++
    "(--chunk ID=MODULE)+ (--exclude ID::OWNER)* [--sequential] ENTRY.js OUT; " ++
    "FLAGS are --placement-only, --frame-map, --lower-all, --keep-going, --host-promise ID (repeatable), --browser-empty-import-map, " ++
      "--deployment FILE.json, --callback-registration FILE.json, --reference-fresh-global KEY, " ++
      "--reference-absent-global NAME, --reference-error-realm node|standard, --reference-string-compilation, " ++
      "--max-import-depth N, --reference-budget-ms N and --report-exchanges"

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
private def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

/-- Leading flags. -/
private structure Flags where
  placementOnly : Bool := false
  frameMap : Bool := false
  reportExchanges : Bool := false
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for authored selector inputs. -/
  renames : Option Bool := none
  host : CoreJS.HostPromises := {}
  deployment : Option System.FilePath := none
  freshGlobals : List String := []
  absentGlobals : List String := []
  errorRealm : Option CoreJS.ErrorRealmSnapshot := none
  allowCompilation : Bool := false
  callback : Option System.FilePath := none
  /-- `--browser-empty-import-map`: require a native browser without effective import mappings. -/
  emptyMap : Bool := false
  /-- `--max-import-depth N`: refuse to emit an output deeper than `N` nested modules. -/
  maxImportDepth : Option Nat := none
  /-- `--reference-budget-ms N`: the reference run's wall-clock budget (`ReferenceRun.bounded`). -/
  referenceBudgetMs : UInt32 := 20000

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off`, `--host-promise ID` (repeatable),
`--browser-empty-import-map`, `--deployment FILE.json`, `--callback-registration FILE.json`, `--max-import-depth N`,
`--reference-budget-ms N`, and `--report-exchanges`, in any order. -/
private partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--placement-only" :: rest => flags { acc with placementOnly := true } rest
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--report-exchanges" :: rest => flags { acc with reportExchanges := true } rest
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-promise" :: id :: rest => do
    flags { acc with host := ← acc.host.add (← CoreJS.HostPromise.ofId id) } rest
  | "--reference-string-compilation" :: rest => do
    if acc.allowCompilation then throw "--reference-string-compilation can be specified only once"
    flags { acc with allowCompilation := true } rest
  | "--reference-absent-global" :: name :: rest => do
    unless FreshGlobal.optionalHost name do throw "expected an optional host global name"
    if acc.absentGlobals.contains name then throw "duplicate absent global name"
    flags { acc with absentGlobals := acc.absentGlobals ++ [name] } rest
  | "--reference-fresh-global" :: key :: rest => do
    unless FreshGlobal.eligible key do throw "expected a private fresh global name"
    if acc.freshGlobals.contains key then throw "duplicate fresh global name"
    flags { acc with freshGlobals := acc.freshGlobals ++ [key] } rest
  | "--reference-error-realm" :: name :: rest => do
    if acc.errorRealm.isSome then throw "--reference-error-realm can be specified only once"
    let snapshot ← match name with
      | "node" => pure CoreJS.ErrorRealmSnapshot.node
      | "standard" => pure CoreJS.ErrorRealmSnapshot.standard
      | _ => throw "expected --reference-error-realm node or standard"
    flags { acc with errorRealm := some snapshot } rest
  | "--callback-registration" :: file :: rest => do
    if acc.callback.isSome then throw "--callback-registration can be specified only once"
    flags { acc with callback := some file } rest
  | ["--callback-registration"] => throw "expected --callback-registration FILE.json"
  | "--deployment" :: file :: rest => do
    if acc.deployment.isSome then throw "--deployment can be specified only once"
    flags { acc with deployment := some file } rest
  | ["--deployment"] => throw "expected --deployment FILE.json"
  | "--max-import-depth" :: n :: rest => do
    let some limit := n.toNat? | throw s!"expected --max-import-depth N, got {n}"
    flags { acc with maxImportDepth := some limit } rest
  | "--reference-budget-ms" :: n :: rest => do
    let some ms := n.toNat? | throw s!"expected --reference-budget-ms N, got {n}"
    if h : ms < UInt32.size then
      flags { acc with referenceBudgetMs := UInt32.ofNatLT ms h } rest
    else
      throw s!"--reference-budget-ms exceeds {UInt32.size - 1}: {n}"
  | arg :: rest =>
    if arg.startsWith "--renames" then throw s!"expected --renames=on or --renames=off, got {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

/-- Certified mode requires exact equivalence and normal entry execution.
Exit codes: 0 when every operation is accepted, 2 when `--keep-going`
published the accepted operations and refused others, 1 when nothing was
published (a refused input, operation log or output, or every operation refused).

An authored placement with a `startup` deployment section also requires
normal startup and matching observations in that deployment before publication.
Its evidence is reported only after the output passes readback. -/
def main (args : List String) : IO UInt32 := do
  let startup ← IO.mkRef (none : Option Json)
  let moves ← IO.mkRef ([] : List Resolved.Move)
  let renamed ← IO.mkRef ([] : List Resolved.Rename)
  let kept ← IO.mkRef ({} : KeepGoingReport)
  let refusal ← IO.mkRef (none : Option LogRefusal)
  let batchRefusal ← IO.mkRef (none : Option LogRefusal)
  let selectorFailure ← IO.mkRef (none : Option Json)
  let reported ← IO.mkRef (none : Option Report)
  -- Graph dependencies that no operation names as a source are read as
  -- opaque stand-ins (`CoreJS.StandIn`); `--lower-all` lowers them instead.
  let (flagged, args) ← match flags {} args with
    | .ok parsed => pure parsed
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      return 1
  let registration ← try
    flagged.callback.mapM fun file => do
      if flagged.deployment.isSome || flagged.errorRealm.isSome || !flagged.host.entries.isEmpty || flagged.emptyMap ||
          flagged.placementOnly || args.length != 3 || args.head? == some "--spec-config" then
        throw (IO.userError "callback registration requires an atomic certified source log without other hosts")
      IO.ofExcept (RegistrationConfig.parseLog (← readJson file) flagged.keepGoing)
    catch e =>
      IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
      return 1
  let callback := registration.map Prod.fst
  let expected := registration.bind Prod.snd
  if flagged.errorRealm.isSome && flagged.deployment.isSome then
    IO.println (verdict "rejected" [("reason", .str "--reference-error-realm conflicts with --deployment")]).compress
    return 1
  let deployment ← try
    match flagged.deployment with
    | none => pure (Deployment.reference flagged.errorRealm flagged.allowCompilation flagged.freshGlobals flagged.absentGlobals)
    | some file =>
      let json ← readJson file
      let deployment ← IO.ofExcept ((Deployment.parse json).mapError fun error => s!"{file}: {error}")
      if let .window window := deployment then
        if flagged.host.given.contains CoreJS.HostPromise.ecmascriptGlobal then
          throw (IO.userError "ecmascript-global conflicts with the Window deployment globalThis binding")
        let facts := CoreJS.HostPromise.premisesFor (flagged.host.entries.map Prod.fst)
        IO.ofExcept (window.checkPromises facts)
      pure deployment
    catch e =>
      IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
      return 1
  unless flagged.freshGlobals.isEmpty && flagged.absentGlobals.isEmpty do
    if flagged.deployment.isSome || flagged.callback.isSome || !FreshGlobal.compatible
        flagged.host.given (flagged.freshGlobals ++ flagged.absentGlobals) flagged.allowCompilation then
      IO.println (verdict "rejected" [("reason", .str "global observations require an isolated reference world")]).compress
      return 1
  let { keepGoing, host, emptyMap, .. } := flagged
  let standIns := flagged.placementOnly && flagged.standIns
  let frameMap ← IO.mkRef (none : Option Json)
  let guarantees : ReportSink :=
    { budgetMs := flagged.referenceBudgetMs, report := reported
      frameMap := if flagged.frameMap then some frameMap else none
      placementOnly := flagged.placementOnly, reportExchanges := flagged.reportExchanges, startup, deployment, callback }
  let promises := host.given
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := fields ++ [("mode", .str (if flagged.placementOnly then "placement-only" else "certified-startup"))]
    let fields := if flagged.absentGlobals.isEmpty then fields else
        fields ++ [("referenceAbsentGlobals", Lean.toJson flagged.absentGlobals)]
    let fields := if flagged.freshGlobals.isEmpty then fields else
        fields ++ [("referenceFreshGlobals", Lean.toJson flagged.freshGlobals)]
    let fields := if host.entries.isEmpty then fields else fields ++ [("hostPromises", hostPromisesJson host)]
    let fields := fields ++ callback.toList.map fun spec => ("callbackRegistration", Lean.toJson spec)
    let fields := if flagged.allowCompilation then
        fields ++ [("referenceStringCompilation", .bool true)] else fields
    let fields := fields ++ flagged.errorRealm.toList.map fun snapshot =>
      ("referenceErrorRealm", Json.str (match snapshot with
        | .node => "node" | .standard => "standard" | .chromium => "chromium"))
    let fields := fields ++ deployment.json?.toList.map fun json => ("deployment", json)
    let fields := if emptyMap then fields ++ [("browserEmptyImportMap", .bool true)] else fields
    let converted ← moves.get
    let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
      (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
    let fields := fields ++ refusalField "refusal" (← refusal.get) ++ refusalField "batchRefusal" (← batchRefusal.get)
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let fields := fields ++ selectorFailureFields
    let fields := if converted.isEmpty then fields else fields ++ [("moves", .arr (converted.map (·.toJson)).toArray)]
    let renames ← renamed.get
    let fields := if renames.isEmpty then fields else fields ++ [("renames", .arr (renames.map (·.toJson)).toArray)]
    let checked ← kept.get
    let cycleSteps := checked.cycleSteps.map fun (members, reason) => Json.mkObj [
      ("owners", .arr (members.map fun owner => Json.str s!"{owner.chunk}::{owner.owner}").toArray),
      ("reason", .str reason)]
    -- Each check relates its layout to the original, so the published output has the last one's strength.
    let fields := match ← reported.get with
      | none => fields
      | some { strength, proved, reference, allOutcomesFailure } =>
        fields ++ [("guarantee", .str strength.label), ("guarantees", .arr (proved.map Proved.toJson).toArray),
          ("reference", reference)] ++ allOutcomesFailure.toList.map fun failure =>
          ("allOutcomesFailure", failure.toJson flagged.reportExchanges)
    return if keepGoing then
        fields ++ [("accepted", Lean.toJson checked.accepted), ("refused", .arr checked.refused.toArray)] ++
          (if cycleSteps.isEmpty then [] else [("cycleStepRefusals", .arr cycleSteps.toArray)])
      else fields
  let finish (fields : List (String × Json)) : IO UInt32 := do
    let refusedAny := !(← kept.get).refused.isEmpty
    let evidence := (← startup.get).toList.map fun result => ("certificateStartup", result)
    let evidence := evidence ++ (← frameMap.get).toList.map fun result => ("frameMap", result)
    IO.println (verdict (if refusedAny then "partial" else "accepted") (← report (fields ++ evidence))).compress
    return if refusedAny then 2 else 0
  try
    if let .nodeVm _ := deployment then
      for c in VmConstructor.all do
        if (CoreJS.HostPromise.globalAbsentRootKeys promises).any (·.1 == .str c.key) then
          throw (IO.userError s!"node-isolated-vm cannot assume globalThis.{c.key} is undefined")
      unless promises.contains .ecmascript && promises.contains .ecmascriptGlobal do
        throw (IO.userError "node-isolated-vm requires ecmascript and ecmascript-global")
      if flagged.allowCompilation || promises.contains .windowStartup || emptyMap then
        throw (IO.userError "node-isolated-vm conflicts with --reference-string-compilation and browser settings")
    if let .nodeNativeSource _ := deployment then
      if promises.contains .ecmascriptGlobal then
        throw (IO.userError "node-native-source conflicts with the isolated ecmascript-global realm")
      if promises.contains .windowStartup then
        throw (IO.userError "node-native-source conflicts with the window-startup promise")
    if let .standalone := deployment then
      unless host.entries.isEmpty do
        throw (IO.userError "standalone-ecmascript has writable globals and does not accept --host-promise")
      if emptyMap then throw (IO.userError "standalone-ecmascript does not assume a browser import map")
      if flagged.placementOnly then throw (IO.userError "standalone-ecmascript requires certified startup")
    unless (CoreJS.HostPromise.globalAbsentRootKeys promises).isEmpty || promises.contains .ecmascriptGlobal do
      throw (IO.userError "global-property-undefined requires --host-promise ecmascript-global")
    if promises.contains .ecmascriptGlobal && !promises.contains .ecmascript then
      throw (IO.userError "ecmascript-global requires --host-promise ecmascript")
    if flagged.allowCompilation && !promises.contains .ecmascriptGlobal then
      throw (IO.userError "--reference-string-compilation requires --host-promise ecmascript-global")
    if args.head? == some "--spec-config" then
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      if deployment.startup?.isSome && (standIns || keepGoing) then
        throw (IO.userError "deployment startup requires --lower-all and an atomic authored placement")
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A chunk binding names its module for authored `chunk:` import entries.
      let outDir ← IO.ofExcept (outputDirectory out)
      let renameMembers := flagged.renames.getD keepGoing
      let program ← IO.FS.withTempDir fun work => do
        let tree ← AuthoredSpec.loadTree options.config options.modulesRoot
        runAuthored promises emptyMap entry outDir work tree chunkModules options standIns keepGoing
          flagged.maxImportDepth renameMembers moves renamed kept refusal batchRefusal selectorFailure guarantees
      return ← finish [("modules", Lean.toJson (program.modules.map (·.name)))]
    if deployment.startup?.isSome then
      throw (IO.userError "deployment startup replay requires an authored selector spec")
    if flagged.renames.isSome then throw (IO.userError "--renames requires --spec-config")
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError usage)
    let log ← readJson operationPath
    let requests ← IO.ofExcept (operations log)
    let rows := match log with
      | .arr rows => rows
      | _ => #[]
    let record (refused : List LogRefusal) : IO Unit := do
      kept.set {
        accepted := acceptedNumbers requests.length refused
        refused := refused.map fun r => refusalJson r rows[r.operation - 1]! }
      if !refused.isEmpty && refused.length == requests.length then
        throw (IO.userError "every operation was refused")
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        if flagged.frameMap then throw (IO.userError "--frame-map needs an output directory")
        if keepGoing then throw (IO.userError "--keep-going needs an output directory")
        let ast ← readProgram sourcePath
        let some module := requests.head?.bind (·.modules.head?) |
          throw (IO.userError "expected at least one operation")
        -- The AST has no file path. The first operation's module names the input.
        let file ← IO.ofExcept (GraphModule.fromAST module ast)
        let graph : GraphInput := {
          absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
          emptyMap
          profile := deployment.profile }
        let input ← IO.ofExcept (graph.push file)
        let ⟨(⟨state, evidence⟩, _), _⟩ ← checkedGraphLog promises module input requests [] false refusal guarantees
        guarantees.recordStartup evidence.matched
        return state.checked.program
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        runSource promises emptyMap sourcePath out work requests standIns keepGoing flagged.maxImportDepth refusal guarantees
          record expected
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← EsmSplit.Approaches.Operations.main args
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
end
