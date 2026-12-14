module

public import Operations.GraphRetainedReply
public import Operations.GraphTrace

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

/-- A retained-reply transfer whose candidate is the installed program
reconstructed from the CLI's decoded graph readback. -/
abbrev DecodedRetainedReplyTransfer {source : Program} (state : GraphState)
    (actual : Except String Program) (n : Nat) (site : TerminalCall)
    (rest : List LinkedUnit) (s : State w) (name : String) (a : Addr) (o : Obj) : Prop :=
  ∃ output : Program,
    actual = .ok state.checked.program ∧
    (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output ∧
    MatchedStartup state.promises source output state.startupDisplay ∧
    OrderedLinks source output ∧
    SameExports source output ∧
    RetainedReplyTransfer (source := source) (candidate := output)
      state.startupDisplay n site rest s name a o

/-- The readback's decoded bytes and template installation identify the exact
candidate covered by the retained-reply proof. -/
theorem GraphState.Readback.retainedReplies {state : GraphState}
    {actual : Except String Program} {source : Program} {n : Nat}
    {site : TerminalCall} {rest : List LinkedUnit} {s : State w} {name : String}
    {a : Addr} {o : Obj}
    (readback : state.Readback false actual)
    (baseline : state.installed = source)
    (links : OrderedLinks source state.layout.installed)
    (hit : Reaches source state.startupDisplay callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    DecodedRetainedReplyTransfer (source := source) state actual n site rest s name a o := by
  subst source
  have matched := readback.startup rfl _ readback.installed
  exact ⟨state.layout.installed, readback.decoded, readback.installed, matched, links,
    links.sameExports, links.retainedReplies hit callee arg route atObj⟩

/-- An accepted batch retained by a keep-going log has its own checked
intermediate graph, followed by the rest of the accepted subset. The reply
contract reaches the decoded final readback; refused requests are absent from
that subset. -/
theorem GraphState.applyKeepGoing_batchReadback_retainedReplies
    {ps entry input} {state next : GraphState} {ops pre post : List Operation}
    {existing moves imports} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (kept : acceptedOperations ops refused = pre ++ .batch moves imports :: post)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program}
    (readback : next.Readback false actual)
    {w : World} {n : Nat} {site : TerminalCall}
    {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (hit : Reaches state.installed next.startupDisplay callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    ∃ prior checked : GraphState,
      applyAll (·.apply · existing) state pre = .ok prior ∧
      prior.apply (.batch moves imports) existing = .ok checked ∧
      applyAll (·.apply · existing) checked post = .ok next ∧
      levels.toList[pre.length]? = some (some (checked.layout.strength, moves)) ∧
      LinkedInput.installTemplates checked.checked.program checked.templates = .ok checked.layout.installed ∧
      ((checked.layout.proof matches .ordered _) = true →
        OrderedLinks state.installed checked.layout.installed) ∧
      DecodedRetainedReplyTransfer (source := state.installed) next actual n site rest s name a o ∧
      (∀ (m : CoreJS.Module), m ∈ state.before.modules →
        ∀ (probe : CheckedLink state.installed World.probe []),
        ∀ (cells : EntryExports.Bindings),
          EntryExports.resolve m.name probe.linked = .ok cells →
          ∀ (w : World) (exportDisplay : Display) (dispatch : Nat → Call w) (fuel : Nat)
            (name : Name) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val),
            ExportRead state.installed exportDisplay dispatch fuel m.name name addr outcome reading ↔
              ExportRead next.layout.installed exportDisplay dispatch fuel m.name name addr outcome reading) := by
  obtain ⟨prior, checked, prefixRun, accepted, suffix, level, installed, orderedBatch⟩ :=
    GraphState.applyKeepGoing_batchAt initialized run kept
  have links := GraphState.applyKeepGoing_orderedLinks run ordered
  have baseline := GraphState.applyKeepGoing_baseline run
  refine ⟨prior, checked, prefixRun, accepted, suffix, level, installed, orderedBatch,
    readback.retainedReplies baseline links hit callee arg route atObj, ?_⟩
  intro (m : CoreJS.Module) original (probe : CheckedLink state.installed World.probe [])
    (cells : EntryExports.Bindings) resolved (w : World) (exportDisplay : Display)
    (dispatch : Nat → Call w) (fuel : Nat) (name : Name) (addr : Addr)
    (outcome : Except Val Unit) (reading : Res w Val)
  exact GraphState.applyKeepGoing_exportReads initialized run ordered original resolved
    exportDisplay dispatch fuel name addr outcome reading

end EsmSplit.Approaches.Operations

end
