module

public import Operations.Graph
public import Operations.GraphOpenCall
public import Operations.GraphTrace

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

/-- The exact output recovered from decoded files carries a contract at
the startup display, alongside the checked startup and public bindings. -/
abbrev DecodedOrderedTransfer {source : Program} (state : GraphState)
    (actual : Except String Program) (contract : Program → Prop) : Prop :=
  ∃ output : Program,
    actual = .ok state.checked.program ∧
    reinstall actual state.templates = .ok output ∧
    MatchedStartup state.promises source output state.startupDisplay ∧
    OrderedLinks source output ∧
    SameExports source output ∧
    contract output

/-- The readback's decoded bytes and template installation identify the exact
candidate covered by the ordered transfer. -/
theorem GraphState.Readback.orderedTransfer {state : GraphState}
    {actual : Except String Program} {source : Program}
    {contract : Program → Prop}
    (readback : state.Readback false actual)
    (baseline : state.installed = source)
    (links : OrderedLinks source state.layout.installed)
    (checked : contract state.layout.installed) :
    DecodedOrderedTransfer (source := source) state actual contract := by
  subst source
  exact ⟨state.layout.installed, readback.decoded, readback.installed,
    readback.startup rfl _ readback.installed, links, links.sameExports, checked⟩

/-- The retained operation, its position, and the final readback are tied
to the same sequence, including the original modules' live export reads. -/
abbrev BatchReadbackTransfer (state next : GraphState) (existing : List String)
    (pre post : List Operation) (moves : List MoveOperation) (imports : List (String × List String))
    (levels : Array (Option Level)) (actual : Except String Program) (contract : Program → Prop) : Prop :=
  ∃ prior checked : GraphState,
    applyAll (·.apply · existing) state pre = .ok prior ∧
    prior.apply (.batch moves imports) existing = .ok checked ∧
    applyAll (·.apply · existing) checked post = .ok next ∧
    levels.toList[pre.length]? = some (some (checked.layout.strength, moves)) ∧
    LinkedInput.installTemplates checked.checked.program checked.templates = .ok checked.layout.installed ∧
    ((checked.layout.proof matches .ordered _) = true →
      OrderedLinks state.installed checked.layout.installed) ∧
    DecodedOrderedTransfer (source := state.installed) next actual contract ∧
    (∀ (m : CoreJS.Module), m ∈ state.before.modules →
      ∀ (probe : CheckedLink state.installed World.probe []),
      ∀ (cells : EntryExports.Bindings),
        EntryExports.resolve m.name probe.linked = .ok cells →
        ∀ (w : World) (exportDisplay : Display) (dispatch : Nat → Call w) (fuel : Nat)
          (name : Name) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val),
          ExportRead state.installed exportDisplay dispatch fuel m.name name addr outcome reading ↔
            ExportRead next.layout.installed exportDisplay dispatch fuel m.name name addr outcome reading)

/-- An accepted batch retained by a keep-going log has its own checked
intermediate graph, followed by the rest of the accepted subset. The ordered
contract reaches the decoded final readback; refused requests are absent from
that subset. -/
theorem GraphState.applyKeepGoing_batchReadback_transfer
    {ps entry input} {state next : GraphState} {ops pre post : List Operation}
    {existing moves imports} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (kept : acceptedOperations ops refused = pre ++ .batch moves imports :: post)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program}
    (readback : next.Readback false actual)
    (contract : Program → Prop)
    (certify : OrderedLinks state.installed next.layout.installed → contract next.layout.installed) :
    BatchReadbackTransfer state next existing pre post moves imports levels actual contract := by
  obtain ⟨prior, checked, prefixRun, accepted, suffix, level, installed, orderedBatch⟩ :=
    GraphState.applyKeepGoing_batchAt initialized run kept
  have links := GraphState.applyKeepGoing_orderedLinks run ordered
  have baseline := GraphState.applyKeepGoing_baseline run
  refine ⟨prior, checked, prefixRun, accepted, suffix, level, installed, orderedBatch,
    readback.orderedTransfer (contract := contract) baseline links (certify links), ?_⟩
  intro (m : CoreJS.Module) original (probe : CheckedLink state.installed World.probe [])
    (cells : EntryExports.Bindings) resolved (w : World) (exportDisplay : Display)
    (dispatch : Nat → Call w) (fuel : Nat) (name : Name) (addr : Addr)
    (outcome : Except Val Unit) (reading : Res w Val)
  exact GraphState.applyKeepGoing_exportReads initialized run ordered original resolved
    exportDisplay dispatch fuel name addr outcome reading

end EsmSplit.Approaches.Operations

end
