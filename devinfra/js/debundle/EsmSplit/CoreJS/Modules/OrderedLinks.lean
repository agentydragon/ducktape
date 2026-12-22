module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Equivalence.UnitAgreement

@[expose] public section

/-! The structural witness shared by the machine and the recursive evaluator.
It records the checked links and the active schedule once. Each evaluator
supplies its own execution law for that schedule. -/

namespace CoreJS.HoistedFunctionLink

open LinkedBehavior

/-- The active statements with exactly the lexical bindings they capture. -/
def executableUnits (linked : CheckedLink source w display) : List LinkedUnit :=
  captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert)

theorem captured (us : List LinkedUnit) : SameUnits (captureUnits us) us := by
  induction us with
  | nil => exact .nil
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    exact .cons ⟨rfl, rfl, Agree.capture env stmt.free⟩ ih

/-- Evidence about the actual links, including the zero-fuel distinction
between an empty schedule and a schedule containing only inert declarations.
The witnesses are proofs, so retaining them does not retain either heap. -/
inductive OrderedLinks (source candidate : Program) : Prop where
  | checked (pair : CheckedProbePair source candidate)
      (ready : pair.before.ready = pair.after.ready) (root : pair.before.ready.region = 0)
      (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
      (same : SameUnits ((unitsOf pair.before.linked).filter fun u => !u.stmt.inert)
        ((unitsOf pair.after.linked).filter fun u => !u.stmt.inert))
      (exports : SameExports source candidate)

theorem OrderedLinks.sameExports {source candidate : Program} (proof : OrderedLinks source candidate) :
    SameExports source candidate := by
  obtain ⟨_, _, _, _, _, exports⟩ := proof
  exact exports

end CoreJS.HoistedFunctionLink

end
