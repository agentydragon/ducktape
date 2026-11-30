import EsmSplit.Cli
import EsmSplit.CoreJS.AuthenticatedSource
import EsmSplit.CoreJS.CheckedSplit
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.IndexedInlineConstructor
import EsmSplit.ESTreeEmit
import EsmSplit.Approaches.OrderedPlan.Input
import EsmSplit.Plan
import EsmSplit.SplitFiles

/-! Check an authored, order-preserving split against a supplied
plan, then publish or independently check the realized artifact. -/

namespace EsmSplit.Approaches.OrderedPlan

open Lean EsmSplit.SplitFiles

namespace CertificateJson

inductive Proof where
  | orderedPlan

structure Certificate where
  plan : Plan
  proof : Proof

private def exactFields (json : Json) (keys : List String) : Except String Unit := do
  unless ((← json.getObj?).toList.map Prod.fst).Perm keys do
    throw s!"expected certificate fields {", ".intercalate keys}"

private def decodeModule (json : Json) : Except String EsmSplit.Module := do
  exactFields json ["name", "stmts", "imports", "exports"]
  return {
    name := ← json.getObjValAs? String "name"
    stmts := ← json.getObjValAs? (List Nat) "stmts"
    imports := ← json.getObjValAs? (List (String × List String)) "imports"
    exports := ← json.getObjValAs? (List (String × String)) "exports" }

private def decodeProof (json : Json) : Except String Proof := do
  exactFields json ["kind"]
  let kind ← json.getObjValAs? String "kind"
  if kind == "ordered-plan" then
    pure .orderedPlan
  else
    throw s!"unsupported certificate proof kind `{kind}`"

def decode (text : String) : Except String Certificate := do
  let json ← StrictJson.parse "certificate" text
  exactFields json ["format", "plan", "proof"]
  unless (← json.getObjValAs? Nat "format") == 1 do
    throw "unsupported certificate format"
  let plan ← json.getObjVal? "plan"
  let proof ← json.getObjVal? "proof"
  exactFields plan ["entry", "modules"]
  return {
    plan := {
      entry := ← plan.getObjValAs? String "entry"
      mods := ← (← plan.getObjValAs? (List Json) "modules").mapM decodeModule }
    proof := ← decodeProof proof }

end CertificateJson

private def reject (requested reason : String) : IO UInt32 := do
  IO.println (Json.mkObj [("status", toJson "rejected"), ("requested", toJson requested),
    ("scope", Json.null), ("guarantee", Json.null), ("every_ending_matches", toJson false),
    ("reason_code", toJson "certificate_rejected"), ("reason", toJson reason)]).compress
  return 1

private def checkDeployment (manifestPath out work : System.FilePath) (certificate : CertificateJson.Certificate)
    (checkOnly timings : Bool) : IO Unit := do
  let manifest ← readDeploymentManifest manifestPath
  let [chunk] := manifest.chunks |
    throw (IO.userError "ordered plans require a single source chunk")
  let .authored spec := chunk.placement |
    throw (IO.userError "ordered plans require an authored placement")
  unless spec.modules.all (fun (name, _) => (System.FilePath.mk name).extension == some "mjs") do
    throw (IO.userError "ordered plans require .mjs output paths")
  let source ← readBundle chunk.sourceFile work true timings
  let decoded ← IO.ofExcept <|
    CoreJS.AuthenticatedSource.decodeIndexedSource source.program source.source spec.entry
  let bundle := CoreJS.CheckedSplit.summarize decoded.program
  let plan := certificate.plan
  match certificate.proof with
  | .orderedPlan => pure ()
  let built ← IO.ofExcept <|
    CoreJS.IndexedInlineConstructor.constructWithPlan decoded bundle spec plan
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms built.program decoded.nodes source.source)
  let part : OutputPart := { programs, source := source.source, input := source.input, work }
  let checked ← certifyOutput [part] out work checkOnly timings fun files =>
    let verified : Except String Unit := do
      for (path, ast) in (← files.getObj?).toList do
        if let name :: _ ← ast.getObjValAs? (List String) "writtenImports" then
          throw s!"{path}: assignment to imported binding {name}"
      let _ ← CoreJS.ConstructedOutput.checkConstructedOutput files built.program
      return ()
    pure (verified.mapError fun reason => { reason })
  match checked with
  | .ok () => return ()
  | .error refusal => throw (IO.userError refusal.reason)

private structure Arguments where
  manifest : System.FilePath
  out : System.FilePath
  requested : String
  checkOnly : Bool

private def parseArguments (args : List String) : Except String Arguments := do
  let (level, args) := EsmSplit.takeFlag "--require" args
  let requested := level.getD "normal-completion"
  unless ["normal-completion", "all-outcomes"].contains requested do
    throw "--require expects all-outcomes or normal-completion"
  let checks := args.filter (· == "--check-output")
  if checks.length > 1 then
    throw "--check-output may be supplied only once"
  let args := args.filter (· != "--check-output")
  if let some flag := args.find? (·.startsWith "-") then
    throw s!"unexpected option {flag}"
  let [manifest, out] := args | throw "expected a deployment manifest and output directory"
  if manifest.isEmpty || out.isEmpty then
    throw "expected nonempty deployment manifest and output directory paths"
  return ⟨manifest, out, requested, !checks.isEmpty⟩

def certified (args : List String) : IO UInt32 := do
  let args ←
    match parseArguments args with
    | .ok args => pure args
    | .error reason =>
      IO.eprintln reason
      IO.eprintln "usage: lowersplit DEPLOYMENT OUT [--require LEVEL] [--check-output]"
      return 2
  try
    let out ← IO.ofExcept (outputDirectory args.out)
    let manifest ← readDeploymentManifest args.manifest
    let certificate ←
      IO.ofExcept (CertificateJson.decode (← IO.FS.readFile manifest.certificateFile))
    let timings := (← IO.getEnv "SPLIT_PROOF_TIMINGS") == some "1"
    IO.FS.withTempDir fun work =>
      checkDeployment args.manifest out work certificate args.checkOnly timings
    IO.println (Json.mkObj [("status", toJson "certified"), ("requested", toJson args.requested),
      ("scope", toJson "ordered-plan"), ("guarantee", toJson "all-outcomes"),
      ("every_ending_matches", toJson true), ("strategy", toJson "compiled-constructor")]).compress
    return 0
  catch e =>
    reject args.requested e.toString

end EsmSplit.Approaches.OrderedPlan
