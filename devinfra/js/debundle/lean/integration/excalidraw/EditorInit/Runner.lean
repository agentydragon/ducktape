import EditorInit.Page
import EditorInit.Trace
import EsmSplit.CoreJS.Run
import EsmSplit.CoreJS.SyntaxMatch
import Operations.Discover
import Operations.Main
import Operations.Reference

/-! Synchronous initialization of one deployment, through the operations CLI's
parser, graph discovery, linker and evaluator. A declined request records the
source unit and its completed prefix on either side of a placement. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS

namespace EditorInit

/-- The reported claim has exactly the scope of the certificate theorem. -/
private def normalEvidence {world : World} {candidate : Program} {display : Display} {final : State world}
    (_ : LinkedBehavior.Ends world display candidate (.ok () final) ∧
      ∀ n why s, runProgram world display n candidate ≠ .unknown why s) : String × Json :=
  ("candidateCertifiedNormal", .bool true)

private def traceGraph (origin : String) (deployment : Deployment) (state : GraphState)
    (checkCertificate := false) : IO Json := do
  let world := page origin deployment
  let admitted : Option (PLift (HostPromise.Worlds state.promises world)) ←
    if checkCertificate then do
      if state.parts.any (·.standIn) then
        throw (IO.userError "certificate startup requires a fully lowered graph")
      let installed ← IO.ofExcept (LinkedInput.installTemplates state.checked.program state.templates)
      if (SyntaxMatch.programEq installed state.layout.installed).isNone then
        throw (IO.userError "published layout differs from the checked installed program")
      if same : state.promises = promises then
        pure (some ⟨by
          rw [same]
          exact page_satisfies origin deployment⟩)
      else throw (IO.userError "certificate startup requires the exact page host promises")
    else pure none
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld world []
  let units := unitsOf link.linked
  let location := fun (unit : LinkedUnit) => do
    let some part := state.parts.toList.find? (fun p => p.base ≤ unit.id && unit.id < p.base + p.file.nodes.size)
      | throw (IO.userError s!"no source for scheduled unit {unit.id}")
    let ordinal := unit.id - part.base
    let some node := part.file.nodes[ordinal]? | throw (IO.userError "invalid source ordinal")
    return (part.file.name, ordinal, Lower.topDefs node.item)
  let (count, s, ending) ← match traced : traceUnits referenceFuel 0 units link.ready with
    | .normal count s =>
      if s.world.state.nowConsumed != deployment.now.size then
        pure (count, s, [("end", Json.str "unknown"), ("reason", Json.str "unused Date.now deployment inputs")])
      else if s.world.state.randomConsumed == deployment.random.size then
        let evidence := admitted.toList.map fun ⟨hw⟩ =>
          normalEvidence (certified_normal_of_trace state.layout.holds hw link traced)
        pure (count, s, ("end", Json.str "normal") :: evidence)
      else
        pure (count, s, [("end", Json.str "unknown"), ("reason", Json.str "unused Math.random deployment inputs")])
    | .stopped count s unit stop => do
      let (name, ordinal, _) ← location unit
      let fields := match stop with
        | .unknown reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      pure (count, s, fields ++ [("module", Json.str name), ("ordinal", Lean.toJson ordinal)])
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  let mut declarations : Std.TreeMap String (List (String × Json)) := {}
  for unit in units.take count do
    let (name, ordinal, defs) ← location unit
    unless defs.isEmpty do
      declarations := declarations.insert name ((toString ordinal, Lean.toJson defs) :: declarations.getD name [])
    evaluated := evaluated.insert name ((evaluated.getD name #[]).push ordinal)
  return Json.mkObj (ending ++ [("units", Lean.toJson count), ("output", Lean.toJson s.out),
    ("reactRoot", Json.mkObj [
      ("containerObject", Lean.toJson (s.world.state.dom.rootContainer.any fun (_, callable) => !callable)),
      ("rootListening", Lean.toJson (s.world.state.dom.rootListening == some (.bool true))),
      ("documentListening", Lean.toJson (s.world.state.dom.documentListening == some (.bool true)))]),
    ("queuedMicrotasks", Lean.toJson s.world.state.microtasks.size),
    ("canvas2d", Lean.toJson s.world.state.dom.contexts),
    ("imageSources", Lean.toJson s.world.state.dom.images),
    ("imports", Lean.toJson s.world.state.imports),
    ("calls", Lean.toJson s.world.state.calls),
    ("registrations", Lean.toJson s.world.state.events.calls),
    ("removals", Lean.toJson s.world.state.events.removals),
    ("listenerArguments", Lean.toJson s.world.state.events.arguments),
    ("nowConsumed", Lean.toJson s.world.state.nowConsumed),
    ("randomConsumed", Lean.toJson s.world.state.randomConsumed),
    ("declarations", Json.mkObj (declarations.toList.map fun (name, entries) => (name, Json.mkObj entries))),
    ("messageChannels", Json.mkObj [
      ("created", Lean.toJson (Channels.count s.world.state.channels)),
      ("startedPorts", Lean.toJson (Channels.started s.world.state.channels))]),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])

def run (origin : String) (deployment : Deployment) (path : System.FilePath) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false [] []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  traceGraph origin deployment state

/-- Observe the baseline of the actual authored CLI invocation. The observation
is included in its verdict only once the independently read output has passed
the CLI's existing identity check and been published. -/
def withOperations (origin : String) (deployment : Deployment) (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args fun state => do
    return [("certificateStartup", ← traceGraph origin deployment state true)]

end EditorInit

def main (args : List String) : IO UInt32 := do
  if let "--check-authored" :: origin :: inputs :: operations := args then
    let deployment ← IO.ofExcept (EditorInit.Deployment.parse (← IO.FS.readFile inputs))
    let code ← EditorInit.withOperations origin deployment operations
    (← IO.getStdout).flush
    IO.Process.exit code.toUInt8
  let (path, origin, inputs) ← match args with
    | [path, origin, inputs] => pure (path, origin, some inputs)
    | [path, origin] => pure (path, origin, none)
    | [path] => pure (path, "http://127.0.0.1", none)
    | _ => throw (IO.userError "usage: editor_init_runner ENTRY.js [ORIGIN [DEPLOYMENT.json]]")
  let deployment ← match inputs with
    | some file => IO.ofExcept (EditorInit.Deployment.parse (← IO.FS.readFile file))
    | none => pure {}
  IO.println (← EditorInit.run origin deployment path).compress
  return 0
