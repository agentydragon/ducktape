module

public import Operations.Graph.Realization
import EsmSplit.CoreJS.Equivalence.SyntaxMatch

public section

namespace EsmSplit.Approaches.Operations.PreparedReadback

open CoreJS ModuleFiles

/-- Read-only adapter for the existing physical checker. Its entry, original
coordinates and templates come from the input graph. Its parts are the settled
parts of the one attempt; its inherited layout is never used as a motion proof. -/
@[expose] def view (source : GraphState) (parts : Array GraphPart) : GraphState :=
  { source with parts }

/-- All decoder, scan and report evidence refers to this tree. Program equality
binds it to the inspected program, without constructing an accepted next state. -/
structure Evidence (input : GraphInput) (source : GraphState) (parts : Array GraphPart)
    (program : Program) (tree : Readback) : Prop where
  checked : GraphRealization.Checked input source (view source parts) tree
  planned : (view source parts).checked.program = program

/-- The caller binds the input and source to one inspection and passes its
parts and program. The physical check alone does not establish the origin
of that plan, justify motion or startup, or authorize promotion. -/
def check (input : GraphInput) (source : GraphState) (parts : Array GraphPart)
    (program : Program) (tree : Readback) : Except String (PLift (Evidence input source parts program tree)) := do
  let some ⟨planned⟩ := SyntaxMatch.programEq (view source parts).checked.program program
    | throw "prepared parts differ from the inspected program"
  let ⟨checked⟩ ← GraphRealization.check input source (view source parts) tree
  return ⟨⟨checked, planned⟩⟩

/-- Take the installation identity from the *same* inspection. The caller need
not reinstall templates just to prove this equality. -/
theorem Evidence.installed {input source parts program tree candidate}
    (e : Evidence input source parts program tree)
    (install : LinkedInput.installTemplates program source.templates = .ok candidate) :
    reinstall (GraphRealization.decode input (view source parts) tree) source.templates = .ok candidate := by
  rw [e.checked.decoded, e.planned]
  exact install

end EsmSplit.Approaches.Operations.PreparedReadback

end
