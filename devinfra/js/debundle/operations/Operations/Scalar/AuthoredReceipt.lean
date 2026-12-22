module

public import Operations.Scalar.Authored
public import Operations.Scalar.Joined

public section

namespace EsmSplit.Approaches.Operations.ScalarAuthored

open CoreJS CoreJS.LinkedBehavior ModuleFiles

variable {f : Frozen} (h : Handoff f) (p : ScalarTree.Plan h.input [Resolved.Step.batch h.steps])

/-- Locate source unit 2 at executable rank 1 in the generated pair. The
physical slot counts metadata too, and is recovered from this tree. -/
@[expose] def PairSite (initial final : GraphState) (tree : Readback) : Prop :=
  ∃ raw physical logical site, tree.files.get? ScalarTree.pair = some raw ∧
    ESTreeUnits.nodes raw = .ok physical ∧
    ESTreeUnits.nodes (GraphRealization.restore final ScalarTree.pair raw) = .ok logical ∧
    GraphRealization.Located initial final ScalarTree.pair physical logical
      (LinkedInput.executableSlots physical) 2 1 site

private def checkPairSite (initial final : GraphState) (tree : Readback) : Except String (PLift (PairSite initial final tree)) := do
  match file : tree.files.get? ScalarTree.pair with
  | none => throw "missing generated pair"
  | some raw =>
    match read : ESTreeUnits.nodes raw, restored : ESTreeUnits.nodes (GraphRealization.restore final ScalarTree.pair raw) with
    | .error why, _ | _, .error why => throw why
    | .ok physical, .ok logical =>
      let ⟨site, found⟩ ← GraphRealization.locate initial final ScalarTree.pair physical logical
        (LinkedInput.executableSlots physical) 2 1
      return ⟨⟨raw, physical, logical, site, file, read, restored, found⟩⟩

/-- A consumer can follow the accepted moves to individual slots with
`physical.atOwner`, and the returned entry's live binding to the normal
machine state with `run.normal` and `value`. All use this callback's tree. -/
structure Receipt (selected : ByteArray) (fuel : Nat) (tree : Readback) where
  captured : f.text.toUTF8 = selected
  run : ScalarJoined.Verified h.input p.initial p.final fuel tree
  physical : GraphRealization.Realized h.input p.initial p.final [Resolved.Step.batch h.steps] tree
  pairSite : PairSite p.initial p.final tree
  exports : PreservesPublicExports p.initial.before.modules p.initial.installed run.program
  requested : h.spec.mode = .inlineInEntry
  effective : h.origin.checked.receipt.mode = .inlineInEntry
  residual : h.origin.checked.remaining = [3] ∧
    SelectorResolution.routed h.origin.checked.chunk none 3 = true
  link : CheckedLink run.program ScalarStartup.world p.final.startupDisplay
  bindings : EntryExports.Bindings
  resolved : EntryExports.resolve run.program.entry link.linked = .ok bindings
  cell : Addr
  exported : bindings.lookup "result" = some cell
  value : (run.source.final.cellAt cell).bind (·.value) = some (.num 14)

/-- Resolve the candidate's public name to an initialized cell in exactly the
state reached by its certified machine run, including the drained jobs. -/
theorem Receipt.normalResult {selected fuel tree} (r : Receipt h p selected fuel tree) :
    ∃ final bindings cell,
      Machine.runProgram ScalarStartup.world p.final.startupDisplay fuel r.run.program = .ok () final ∧
      EntryExports.resolve r.run.program.entry r.link.linked = .ok bindings ∧
      bindings.lookup "result" = some cell ∧ (final.cellAt cell).bind (·.value) = some (.num 14) :=
  ⟨r.run.source.final, r.bindings, r.cell, r.run.normal, r.resolved, r.exported, r.value⟩

def receipt (selected : ByteArray) (fuel : Nat) (tree : Readback) (checked : GraphRealization.Checked h.input p.initial p.final tree) :
    Except String (Receipt h p selected fuel tree) := do
  let .isTrue captured := decEq f.text.toUTF8 selected | throw "captured bytes differ from selected source"
  match requested : h.spec.mode, effective : h.origin.checked.receipt.mode with
  | .inlineInEntry, .inlineInEntry =>
    have mem : 3 ∈ h.origin.checked.remaining := by rw [h.remaining]; simp
    have routed := List.all_eq_true.mp h.origin.checked.assigned 3 mem
    let physical := ScalarTree.realized p checked
    let ⟨pairSite⟩ ← checkPairSite p.initial p.final tree
    let run ← ScalarJoined.verify p.initialized p.applied fuel tree checked
    have same := Except.ok.inj (physical.installed.symm.trans run.installed)
    let link := (← checkLink run.program).forWorld ScalarStartup.world p.final.startupDisplay
    match resolved : EntryExports.resolve run.program.entry link.linked with
    | .error why => throw why
    | .ok bindings =>
      match exported : bindings.lookup "result" with
      | none => throw "missing result export"
      | some cell =>
        match value : (run.source.final.cellAt cell).bind (·.value) with
        | some (.num n) =>
          if n14 : n = 14 then
            return ⟨captured, run, physical, pairSite, same ▸ GraphState.applyAll_preservesPublicExports p.applied,
              requested, effective, ⟨h.remaining, by simpa [effective, AuthoredSpec.UnassignedMode.catchall] using routed⟩,
              link, bindings, resolved, cell, exported, by simpa [n14] using value⟩
          else throw "unexpected live result"
        | _ => throw "result export has no numeric value"
  | _, _ => throw "expected inline residual policy"

end EsmSplit.Approaches.Operations.ScalarAuthored

end
