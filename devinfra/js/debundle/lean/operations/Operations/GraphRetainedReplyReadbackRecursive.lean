module

public import Operations.GraphOpenCall
public import Operations.GraphRetainedReply
public import Operations.GraphRetainedReplyReadback

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

/-- The existing recursive proof retains every resolved export-read
observation through the accepted ordered batch. -/
abbrev BatchReadbackExportReads (state next : GraphState) : Prop :=
  ∀ (m : CoreJS.Module), m ∈ state.before.modules →
    ∀ (probe : CheckedLink state.installed World.probe []),
    ∀ (cells : EntryExports.Bindings),
      EntryExports.resolve m.name probe.linked = .ok cells →
      ∀ (w : World) (exportDisplay : Display) (dispatch : Nat → Call w) (fuel : Nat)
        (name : Name) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val),
        ExportRead state.installed exportDisplay dispatch fuel m.name name addr outcome reading ↔
          ExportRead next.layout.installed exportDisplay dispatch fuel m.name name addr outcome reading

/-- Preserve the original universal ExportRead contract as a specialization
of the scheduler-free batch/readback transfer. -/
abbrev BatchReadbackTransfer (state next : GraphState) (existing : List String)
    (pre post : List Operation) (moves : List MoveOperation) (imports : List (String × List String))
    (levels : Array (Option Level)) (actual : Except String Program) (contract : Program → Prop) : Prop :=
  BatchReadbackTransferWithContract state next existing pre post moves imports levels actual contract
    (BatchReadbackExportReads state next)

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
  have reads : BatchReadbackExportReads state next := by
    intro (m : CoreJS.Module) original (probe : CheckedLink state.installed World.probe [])
      (cells : EntryExports.Bindings) resolved (w : World) (exportDisplay : Display)
      (dispatch : Nat → Call w) (fuel : Nat) (name : Name) (addr : Addr)
      (outcome : Except Val Unit) (reading : Res w Val)
    exact GraphState.applyKeepGoing_exportReads initialized run ordered original resolved
      exportDisplay dispatch fuel name addr outcome reading
  exact GraphState.applyKeepGoing_batchReadback_transfer_withContract initialized run kept ordered
    readback contract (BatchReadbackExportReads state next) reads certify

/-- A retained-reply transfer whose candidate is the installed program
reconstructed from the CLI's decoded graph readback. -/
abbrev DecodedRetainedReplyTransfer {source : Program} (state : GraphState)
    (actual : Except String Program) (n : Nat) (site : TerminalCall)
    (rest : List LinkedUnit) (s : State w) (name : String) (a : Addr) (o : Obj) : Prop :=
  DecodedOrderedTransfer (source := source) state actual fun output =>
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
    DecodedRetainedReplyTransfer (source := source) state actual n site rest s name a o :=
  readback.orderedTransfer (contract := fun output =>
    RetainedReplyTransfer (source := source) (candidate := output)
      state.startupDisplay n site rest s name a o)
    baseline links (links.retainedReplies hit callee arg route atObj)

/-- Specialize the accepted batch and its final readback to open-call replies. -/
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
    BatchReadbackTransfer state next existing pre post moves imports levels actual
      (fun output => RetainedReplyTransfer (source := state.installed) (candidate := output)
        next.startupDisplay n site rest s name a o) :=
  GraphState.applyKeepGoing_batchReadback_transfer initialized run kept ordered readback
    (fun output => RetainedReplyTransfer (source := state.installed) (candidate := output)
      next.startupDisplay n site rest s name a o)
    (fun links => links.retainedReplies hit callee arg route atObj)

end EsmSplit.Approaches.Operations

end
