module

public import Operations.DeploymentStartup
public import Operations.Graph
public import EsmSplit.CoreJS.DirectCallSchedule
public import EsmSplit.CoreJS.EntryExports

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- One ending supplies all public reads, the output log and the host state
(including handed-out object identities). A model stop supplies no ending. -/
@[expose] def PublicEnding {w : World} (program : Program) (names : EntryExports.Bindings)
    (display : Display) (dispatch : Nat → Call w) (fuel : Nat) (outcome : Except Val Unit)
    (output : Array String) (host : Host w) (reads : Addr → Res w Val) : Prop :=
  ∃ final, attempt (link program >>= fun ms => DirectCallSchedule.run dispatch fuel (unitsOf ms))
    (initialState w program.regions display) = .ok outcome final ∧
    final.out = output ∧ final.world = host ∧ ∀ binding ∈ names, readCell binding.2 final = reads binding.2

/-- Use the staged decode evidence required by the deployment report. For
every resolved original namespace, the installed output admits exactly the
same joint observations after a return or throw, even under a different
direct-call dispatch from the deployment replay. This does not prove progress. -/
theorem GraphState.orderedPublication {state : GraphState} {deployment startup actual}
    (accepted : state.checkDeploymentStartup deployment = .ok startup)
    (published : startup.Verified actual)
    (ordered : (state.layout.proof matches .ordered _) = true) :
    (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] ∧
    (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok state.layout.installed ∧
    ∀ {w : World} {display : Display} (before : CheckedLink state.installed w display)
      (m : CoreJS.Module), m ∈ state.before.modules →
      ∀ names, EntryExports.resolve m.name before.linked = .ok names →
        ∃ after : CheckedLink state.layout.installed w display, ∃ exported,
          EntryExports.resolve m.name after.linked = .ok exported ∧ names.Perm exported ∧
          ∀ dispatch fuel outcome output (host : Host w) reads,
            PublicEnding state.installed names display dispatch fuel outcome output host reads ↔
              PublicEnding state.layout.installed exported display dispatch fuel outcome output host reads := by
  obtain ⟨full, same⟩ := checkDeploymentStartup_fullLayout accepted
  refine ⟨full, published.1.trans (congrArg Except.ok same), ?_⟩
  intro w display before m original names resolved
  have links := state.orderedLinks ordered
  have calls := links.directCalls w display
  obtain ⟨pair, _⟩ := links
  let after := pair.after.forWorld w display
  obtain ⟨exported, found, perm⟩ := state.preservesPublicExports before after m original names resolved
  refine ⟨after, exported, found, perm, ?_⟩
  intro dispatch fuel outcome output host reads
  simp only [PublicEnding, attempt, calls dispatch fuel, perm.mem_iff]

end EsmSplit.Approaches.Operations

end
