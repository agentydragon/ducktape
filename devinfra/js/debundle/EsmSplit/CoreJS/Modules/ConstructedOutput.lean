module

public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.Transformation.Split.PlanPlacement
public import EsmSplit.CoreJS.Equivalence.SyntaxMatch
public import EsmSplit.ESTreeUnits

public section

/-! Decode and check the independently read artifact against the constructed program. -/

namespace CoreJS.ConstructedOutput

/-- The independent parser also records writes inside retained JavaScript that
can be opaque to the CoreJS decoder: the imported bindings each module assigns. -/
@[expose]
def NoWrittenImports (written : Std.TreeMap String (List String)) : Prop :=
  ∀ row ∈ written.toList, row.2 = []

def checkNoWrittenImports (written : Std.TreeMap String (List String)) :
    Except String (PLift (NoWrittenImports written)) :=
  match failed : written.toList.find? (!·.2.isEmpty) with
  | some (path, names) => throw s!"{path}: assignment to imported binding {", ".intercalate names}"
  | none => return ⟨by simpa [NoWrittenImports] using failed⟩

/-- Lower the independently parsed files using the constructor's file names
and source ordinals. Bodies, binding names, imports and exports come from the
reread files. The staged ESTree comparison still checks the full artifact.
Only the `pinned` modules may lower units with nonrelocatable `import()` or `import.meta` uses.
A module in `standIns` is an opaque stand-in (`CoreJS.StandIn`) whose staged
bytes the frontend compared with its input, so it rereads as the stand-in
built from that input. -/
def decodeConstructedOutput (files : ESTree.Files) (constructed : Program)
    (profile : HostProfile := .openWorldReferences) (sourceNodes : Option LinkedInput.OriginalUnits := none)
    (pinned : List String := []) (standIns : List Module := []) (sharedMeta : List SharedMeta := []) (staticResolve := false) :
    Except String Program := do
  let names := files.keys
  unless names.Perm (constructed.modules.map (·.name)) do
    throw "output filenames differ from the constructed modules"
  -- Modules lower independently, so each gets a task. `Task.get` of a spawned
  -- task is the function's value, and the first error in module order wins.
  let lowered := constructed.modules.map fun m => Task.spawn fun _ => do
    if let some standIn := standIns.find? (·.name == m.name) then return standIn
    let some file := files.get? m.name | throw s!"missing output module {m.name}"
    let nodes ← ESTreeUnits.nodes file
    LinkedInput.parseLinkedModuleWithOrdinals m.name nodes (m.body.map Prod.fst) profile sourceNodes
      (pinned := pinned.contains m.name) (sharedMeta := sharedMeta) (staticResolve := staticResolve)
  let modules : List Module ← lowered.mapM Task.get
  return { entry := constructed.entry, modules }

/-- Share the independent decode with clients that also install templates. -/
def checkDecodedOutput (decoded : Except String Program) (constructed : Program) :
    Except String (PLift (decoded = .ok constructed)) := do
  match lowered : decoded with
  | .error reason => throw reason
  | .ok actual =>
    let some ⟨same⟩ := SyntaxMatch.programEq actual constructed |
      throw "reread output differs from the constructed CoreJS program"
    return ⟨lowered.trans (congrArg Except.ok same)⟩

/-- Check exact CoreJS identity at the artifact boundary. This checks the
representation of the constructed program without evaluating either layout. -/
def checkConstructedOutput (files : ESTree.Files) (constructed : Program)
    (profile : HostProfile := .openWorldReferences) (sourceNodes : Option LinkedInput.OriginalUnits := none)
    (pinned : List String := []) (standIns : List Module := []) (sharedMeta : List SharedMeta := []) (staticResolve := false) :
    Except String
      (PLift (decodeConstructedOutput files constructed profile sourceNodes pinned standIns sharedMeta staticResolve = .ok constructed)) :=
  checkDecodedOutput (decodeConstructedOutput files constructed profile sourceNodes pinned standIns sharedMeta staticResolve)
    constructed

/-- Check the independently emitted layout against both sides of the evidence
boundary: the authored spec and supplied plan determine ownership, while the
constructed program determines the realized CoreJS syntax and live-cell
identity. In particular, equal values in two cells do not make a retargeted
export acceptable. -/
def checkRealizedOutput (files : ESTree.Files) (source : Program) (B : EsmSplit.UnitSummaries)
    (S : EsmSplit.ModuleAssignment) (candidate : EsmSplit.ModulePlan) (constructed : Program) :
    Except String
      (PLift
        (decodeConstructedOutput files constructed = .ok constructed ∧
          Places (PlanPlacement.assignments candidate) source constructed ∧
          EsmSplit.Faithful B S candidate)) := do
  let .isTrue authored :=
    (inferInstance : Decidable (EsmSplit.Faithful B S candidate)) |
    throw "supplied plan does not realize the authored placement"
  match lowered : decodeConstructedOutput files constructed with
  | .error reason => throw reason
  | .ok actual =>
    let ⟨placed⟩ ← checkPlaces (PlanPlacement.assignments candidate) source actual
    let some ⟨same⟩ := SyntaxMatch.programEq actual constructed |
      throw "realized output differs from the constructed CoreJS program"
    return ⟨⟨lowered.trans (congrArg Except.ok same), by
      rw [← same]
      exact placed, authored⟩⟩

theorem checkConstructedOutput_sound {files : ESTree.Files} {constructed : Program}
    (accepted : (checkConstructedOutput files constructed).isOk = true) :
    decodeConstructedOutput files constructed = .ok constructed := by
  cases h : checkConstructedOutput files constructed with
  | ok witness => exact witness.down
  | error reason => simp [h, Except.isOk, Except.toBool] at accepted

theorem checkRealizedOutput_sound {files : ESTree.Files} {source : Program} {B : EsmSplit.UnitSummaries}
    {S : EsmSplit.ModuleAssignment} {candidate : EsmSplit.ModulePlan} {constructed : Program}
    (accepted : (checkRealizedOutput files source B S candidate constructed).isOk = true) :
    decodeConstructedOutput files constructed = .ok constructed ∧
      Places (PlanPlacement.assignments candidate) source constructed ∧
        EsmSplit.Faithful B S candidate := by
  cases h : checkRealizedOutput files source B S candidate constructed with
  | ok witness => exact witness.down
  | error reason => simp [h, Except.isOk, Except.toBool] at accepted

end CoreJS.ConstructedOutput
