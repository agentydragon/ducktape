module

public import Checker.Graph.Transition
public import Checker.Spec.Host
import Checker.Compare.Effect

public section

/-! Which entries of the `host` section a checked layout may rely on.

This only serves the report. An entry counts as unused only if the check would
have gone the same way without it. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior Footprint

/-- One entry: `modules` with `node:fs`, or `globals` with `process`. -/
structure HostEntry where
  key : String
  entry : String
  used : Bool
  deriving BEq, Repr

private def factsOf (needs : List Point) : List HostFact :=
  needs.filterMap fun | .answer fact => some fact | _ => none

/-- The answers that the comparison may ask for before it drops the promises. -/
private def askedFacts (ps : List HostPromise) : Probe → List LinkedUnit → List HostFact
  | _, [] => []
  | s, u :: us =>
    match summary? (promisedAnswers ps) s u with
    | none => factsOf (Relational.early (promisedAnswers ps) s u 1).needs
    | some y => factsOf y.needs ++ if y.throws then [] else askedFacts ps ((s.runAll y.edits).enter 0) us

private partial def anyExpr (test : ESTree.Expr → Bool) (n : ESTree.Node) : Bool :=
  (match n with | .expr e => test e | _ => false) || n.children.any (anyExpr test)

/-- `startup`: the original also ran in the reference world, which uses `builtins` and `globals` as well. -/
def GraphState.hostEntries (state : GraphState) (host : AuthoredSpec.HostSpec) (startup : Bool) : List HostEntry :=
  let standIns := state.parts.any (·.standIn)
  let reads (test : ESTree.Expr → Bool) := standIns ||
    (state.parts.map fun part => Task.spawn fun _ =>
      part.file.nodes.any fun row => anyExpr test (ESTree.Node.ofModuleItem row.item)).any Task.get
  let ps := state.promises
  let asked := if !state.layout.promised then [] else
    let from_ (link : List (Module × Env)) (ready : State World.probe) :=
      askedFacts ps (.of ready) ((unitsOf link).filter (!·.stmt.inert))
    from_ state.originalLink.linked state.originalLink.ready ++ from_ state.layout.link.linked state.layout.link.ready
  let others := ps.filter fun
    | .observations .. | .intrinsic _ => false
    | _ => true
  let needed (builtins absent : List String) := startup || match HostPromise.startFacts builtins absent with
    | .ok start => asked.any (!promisedFact (others ++ start) ·)
    | .error _ => true
  let requested := state.before.modules.filterMap (ModuleInput.hostSpecifier? ·.name)
  host.builtins.map (fun name => ⟨"builtins", name, needed (host.builtins.erase name) host.absent⟩) ++
  host.absent.map (fun name => ⟨"globals", name, needed host.builtins (host.absent.erase name)⟩) ++
  (HostPromise.sharedMeta host.promises.given).filterMap (fun shared =>
    shared.key?.map fun key => ⟨"import_meta", key, reads (ModuleInput.isSharedMeta [shared])⟩) ++
  (if host.resolveByPath then [⟨"import_meta", "resolve", reads fun
    | .member { object, property := .identifier key, .. } =>
      ModuleInput.isImportMeta object && ["url", "resolve"].contains key.name
    | _ => false⟩] else []) ++
  host.modules.map (fun entry => ⟨"modules", entry, requested.any (ModuleInput.coversHostModule entry) ||
    reads (ModuleInput.isSharedMeta [.hostImport entry])⟩) ++
  host.rootUrl.toList.map fun url =>
    ⟨"root_url", url, standIns || state.parts.any fun part => (part.file.source.splitOn url).length > 1⟩

end Debundle.Checker

end
