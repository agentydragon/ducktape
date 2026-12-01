import EsmSplit.Cli
import EsmSplit.CoreJS.Split
import EsmSplit.ESTree.Decode
import EsmSplit.ESTree.Node
import EsmSplit.Effects
import EsmSplit.LowerJson
import EsmSplit.SplitFiles

/-! Source, footprints and placement shared by the certified split and the diagnostic preview. -/

namespace EsmSplit.Approaches.OrderedPlan

open Lean EsmSplit.SplitFiles

/-- What a top-level `export` statement publishes: each public name, with the local binding it stands for, if any. -/
def published : ESTree.ModuleItem → List (String × Option String)
  | .exportNamed { declaration := some decl, .. } => (Lower.declarationDefs decl).map fun n => (n, some n)
  | .exportNamed d =>
    d.specifiers.toList.map fun sp =>
      (Lower.specName sp.exported, if d.source.isNone then some (Lower.specName sp.local_) else none)
  | .exportDefault _ => [("default", none)]
  | _ => []

private def toStmt (ast : ESTree.TopLevel) (f : Lower.Footprint) : Stmt :=
  { src := "", defs := f.defs, writes := f.writes, assigns := f.assigns, deps := f.deps,
    eager := f.eager, lazy := f.lazy, exports := published ast.item, hoisted := f.hoisted,
    effect := f.effect }

/-- What a top-level `export` statement publishes: each public name, with the local binding it stands for, if any. -/
private def publishedJson (s : Json) : List (String × Option String) :=
  match LowerJson.typ s with
  | "ExportNamedDeclaration" =>
    if !LowerJson.isNull (LowerJson.fld s "declaration") then
      (LowerJson.topDefs (LowerJson.fld s "declaration")).map fun n => (n, some n)
    else
      (LowerJson.items (LowerJson.fld s "specifiers")).toList.map fun sp =>
        (LowerJson.specName (LowerJson.fld sp "exported"),
          if LowerJson.isNull (LowerJson.fld s "source") then some (LowerJson.specName (LowerJson.fld sp "local"))
          else none)
  | "ExportDefaultDeclaration" => [("default", none)]
  | _ => []

/-- `FootprintsOfSyntax`, decided once. Inlined into the verdict, a stack sample on the large bundle found it re-run
inside the counts below, and the verdict did not finish in 10 minutes. -/
@[noinline]
def footprintsOk (ss : List CoreJS.Stmt) (B : Bundle) : Bool :=
  decide (CoreJS.FootprintsOfSyntax ss B)

inductive Placement where
  | fixed
  | authored (spec : Spec)
  | resolved (chunkId : String) (placement : Json)

structure DeploymentChunk where
  logicalPath : String
  sourceFile : System.FilePath
  placement : Placement

structure DeploymentManifest where
  entry : String
  chunks : List DeploymentChunk
  placementFile : System.FilePath
  certificateFile : System.FilePath

private def relativeTo (manifest : System.FilePath) (value : String) : System.FilePath :=
  let path : System.FilePath := value
  if path.isAbsolute then path else manifest.parent.getD "." / path

def readDeploymentManifest (path : System.FilePath) : IO DeploymentManifest := do
  let json ← IO.ofExcept (StrictJson.parse "deployment manifest" (← IO.FS.readFile path))
  let fields ← IO.ofExcept json.getObj?
  let names := fields.toList.map Prod.fst
  unless names.all (fun field => ["entry", "chunks", "placement", "certificate"].contains field) do
    throw (IO.userError "unexpected deployment manifest field")
  unless ["entry", "chunks", "placement", "certificate"].all names.contains do
    throw (IO.userError "expected deployment manifest fields entry, chunks, placement, certificate")
  let entry ← IO.ofExcept (json.getObjValAs? String "entry")
  let resolve := relativeTo path
  let placementName ← IO.ofExcept (json.getObjValAs? String "placement")
  let certificateName ← IO.ofExcept (json.getObjValAs? String "certificate")
  if placementName.isEmpty then
    throw (IO.userError "expected a placement path")
  if certificateName.isEmpty then
    throw (IO.userError "expected a certificate path")
  let placementFile := resolve placementName
  let placementJson ←
    IO.ofExcept (StrictJson.parse "placement" (← IO.FS.readFile placementFile))
  let placement : Placement ←
    match (placementJson.getObjVal? "chunk_id").toOption with
    | some chunkId =>
      pure (.resolved (← IO.ofExcept chunkId.getStr?) placementJson)
    | none =>
      let spec ← loadAuthoredSpec placementFile
      unless spec.entry == entry do
        throw (IO.userError "placement entry differs from deployment entry")
      pure (.authored spec)
  let chunks ←
    (← IO.ofExcept (json.getObjValAs? (List Json) "chunks")).mapM fun chunk => do
        let route ← IO.ofExcept (chunk.getObjValAs? String "logical_path")
        let fields ← IO.ofExcept chunk.getObj?
        unless
          fields.toList.all (fun (field, _) => ["logical_path", "source_file"].contains field) do
          throw (IO.userError s!"{route}: unexpected deployment chunk field")
        let source ← IO.ofExcept (chunk.getObjValAs? String "source_file")
        if source.isEmpty then
          throw (IO.userError s!"{route}: expected a source path")
        let chunkPlacement : Placement := if route == entry then placement else .fixed
        return { logicalPath := route, sourceFile := resolve source, placement := chunkPlacement }
  let routes := chunks.map (·.logicalPath)
  IO.ofExcept (validateModulePaths routes)
  unless routes.Nodup do
    throw (IO.userError "duplicate original chunk path")
  unless routes.contains entry do
    throw (IO.userError "deployment entry must name an original chunk")
  return { entry, chunks, placementFile, certificateFile := resolve certificateName }

def DeploymentChunk.spec (chunk : DeploymentChunk) (unitCount : Nat) : Except String Spec := do
  match chunk.placement with
  | .fixed =>
    throw s!"{chunk.logicalPath}: a fixed chunk has no placement"
  | .authored spec =>
    pure spec
  | .resolved id placement =>
    parseResolvedSpec placement id chunk.logicalPath unitCount

def DeploymentChunk.sourceHash (chunk : DeploymentChunk) : Except String (Option String) := do
  match chunk.placement with
  | .resolved _ placement =>
    some <$> placement.getObjValAs? String "source_sha256"
  | _ =>
    pure none

def javascriptSource (path : System.FilePath) : Bool :=
  path.extension == some "js" || path.extension == some "mjs"

structure BundleInput where
  program : Json
  source : String
  input : System.FilePath

def readBundle (bundlePath work : System.FilePath) (validateSnapshot timings : Bool)
    (sourceHash : Option String := none) : IO BundleInput := do
  let program ←
    timePhase timings "input_parse" fun _ => loadProgram bundlePath work validateSnapshot sourceHash
  let source ← IO.ofExcept (program.getObjValAs? String "sourceText")
  let input := work / "source.mjs"
  IO.FS.writeFile input source
  return { program, source, input }

def unsupportedStatement (s : ESTree.TopLevel) : Option String :=
  match s.item with
  -- `export * from` publishes names that only the other module knows: a glue export could shadow one.
  | .exportAll _ => some "unsupported top-level statement: ExportAllDeclaration"
  | .import_ { source := { key := none, .. }, .. } =>
    some "unsupported top-level statement: an ImportDeclaration whose source has no literal annotation"
  | item => (Lower.outsideModel item).map fun what => s!"unsupported: {what}"

def analyzeFootprints (asts : Array ESTree.TopLevel) (units : Array ESTree.ModuleItem) (prem : Effects.Premises)
    (timings : Bool) : IO (Array Lower.Footprint × Effects.Result) :=
  let exported := units.toList.flatMap Lower.exportedBindings
  timePhase timings "footprints" fun _ =>
    IO.lazyPure fun _ => Effects.footprints units (Effects.importsOf (asts.map (·.item))) prem exported.toArray

def bundleOfFootprints (asts : Array ESTree.TopLevel) (fps : Array Lower.Footprint) : Bundle :=
  (asts.zip fps).toList.map fun (ast, f) => toStmt ast f

/-- The raw anonymous default function declares a reserved internal binding
in linked CoreJS. An expression (including a parenthesized function) does not
have declaration-time function instantiation. -/
private def anonymousDefaultFunction (ast : Json) : Bool :=
  let declaration := LowerJson.fld ast "declaration"
  LowerJson.typ ast == "ExportDefaultDeclaration" && LowerJson.typ declaration == "FunctionDeclaration" &&
    LowerJson.isNull (LowerJson.fld declaration "id")

/-- The linked execution theorem checks the schedules themselves. Its planner needs only the
bindings each unit declares, mentions, assigns and exports. Promoting lazy reads to eager in
the effect analysis leaves their first-occurrence order in `eager ++ lazy` unchanged. -/
def linkedLayoutBundle (asts units : Array Json) : Bundle :=
  let tops := units.map LowerJson.analyzeTop
  let declared := Effects.declaredNames tops
  (asts.zip tops).toList.map fun (ast, t) =>
    let row : Stmt :=
      { src := "", defs := t.defs, eager := (Effects.dedupeArr t.rawEager).toList,
        lazy := (Effects.dedupeArr t.rawLazy).toList, assigns := Effects.assignedNames t declared,
        exports := publishedJson ast, hoisted := t.hoisted }
    if anonymousDefaultFunction ast then
      { row with
        defs := ["default"], exports := [("default", some "default")], hoisted := true }
    else row

/-- Build the planner bundle from all checked source nodes, including export metadata. -/
def sourceBundle (nodes : Array Json) : EsmSplit.Bundle :=
  -- An import has a source ordinal, but no executable statement.
  linkedLayoutBundle nodes
    (nodes.map fun ast => if LowerJson.typ ast == "ImportDeclaration" then Json.mkObj [("type", "EmptyStatement")] else ast)

/-- The entry module keeps the published interface and loads outside imports before the rest of the bundle. -/
def entryPlacementProblem (B : Bundle) (S : Spec) (ast : ESTree.TopLevel) (i : Nat) : Option String :=
  let t := (ESTree.Node.ofModuleItem ast.item).type
  if
      (ast.item matches .import_ _ | .exportNamed _ | .exportDefault _) &&
        S.moduleOf B i != some S.entry then
    some s!"statement {i} is an `{t}` outside the entry module"
  else none

def planSplit (B : Bundle) (S : Spec) (timings : Bool) : IO Plan := do
  let P ← timePhase timings "placement" fun _ => IO.lazyPure fun _ => mkPlan B S
  let _ ← IO.lazyPure fun _ => P.mods.length + (P.mods.map (·.imports.length)).sum
  return P

end EsmSplit.Approaches.OrderedPlan
