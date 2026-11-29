import EsmSplit.CoreJS.CheckedSplit
import EsmSplit.CoreJS.IndexedInlineConstructor
import EsmSplit.CoreJS.LiteralReorderConstruct

namespace CoreJS.DeclarationCertificate

/-- The certificate selects the construction whose premises must be checked. -/
inductive Rule where
  | ordered
  | literalSwap

/-- The constructed graph realizes the authored owners and preserves the complete modeled
export table and execution outcome. -/
structure Checked (decoded : AuthenticatedSource.IndexedSource) (spec : EsmSplit.Spec) where
  program : Program
  assignment : List UnitPlacement
  placement : Places assignment decoded.program program
  authored : ∀ id owner, (id, owner) ∈ assignment →
    spec.claimants (CheckedSplit.summarize decoded.program) id = [owner]
  sameExports : LinkedBehavior.SameExports decoded.program program
  allOutcomes : ∀ w fuel, runProgram w fuel decoded.program = runProgram w fuel program

/-- The swap planner uses a more precise effect summary. Both summaries give each
authored selector the same declaration names and original ordinals. -/
private theorem literalClaimants {source spec} (c : LiteralReorderConstruct.Construction source spec)
    (id : Nat) :
    spec.claimants (CheckedSplit.summarize source) id =
      spec.claimants (LiteralReorderLink.bundle c.x c.y c.z) id := by
  have defs : ((CheckedSplit.summarize source).stmt id).defs =
      ((LiteralReorderLink.bundle c.x c.y c.z).stmt id).defs := by
    refine (congrArg (fun p => ((CheckedSplit.summarize p).stmt id).defs) c.sourceEq).trans ?_
    cases id with
    | zero => rfl
    | succ id =>
      cases id with
      | zero => rfl
      | succ id =>
        cases id <;> rfl
  have claims : EsmSplit.Selector.claims (CheckedSplit.summarize source) id =
      EsmSplit.Selector.claims (LiteralReorderLink.bundle c.x c.y c.z) id := by
    funext selector
    cases selector <;> simp only [EsmSplit.Selector.claims, defs]
  simp only [EsmSplit.Spec.claimants, claims]

/-- Check one rule against the decoded original and the unchanged authored specification.
The successful result supplies the program used for publication and disk readback. -/
def check (rule : Rule) (decoded : AuthenticatedSource.IndexedSource) (spec : EsmSplit.Spec) :
    Except String (Checked decoded spec) := do
  match rule with
  | .ordered =>
    let c ← IndexedInlineConstructor.construct decoded (CheckedSplit.summarize decoded.program) spec
    return ⟨c.program, c.assignment, c.placement, c.authored, c.sameExports, c.allOutcomes⟩
  | .literalSwap =>
    let c ← LiteralReorderConstruct.construct decoded.program spec
    let assignment := [(0, c.layout.left), (1, c.layout.right), (2, spec.entry)]
    have authored : ∀ id owner, (id, owner) ∈ assignment →
        spec.claimants (CheckedSplit.summarize decoded.program) id = [owner] := by
      intro id owner member
      rw [literalClaimants c id]
      simp only [assignment, List.mem_cons, List.not_mem_nil, or_false, Prod.mk.injEq] at member
      rcases member with ⟨rfl, rfl⟩ | ⟨rfl, rfl⟩ | ⟨rfl, rfl⟩
      · exact c.layout.leftClaim
      · exact c.layout.rightClaim
      · exact c.layout.entryClaim
    let sound := LiteralReorderConstruct.sound c
    return ⟨c.program, assignment, sound.1, authored, sound.2.1, sound.2.2⟩

end CoreJS.DeclarationCertificate
