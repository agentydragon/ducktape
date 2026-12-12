module

public import Operations.DeploymentStartup
public import Operations.Graph
public import EsmSplit.CoreJS.DirectCallSchedule
public import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.Split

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

private theorem GraphState.orderedNamespace (state : GraphState)
    (ordered : (state.layout.proof matches .ordered _) = true)
    {w : World} {display : Display} (before : CheckedLink state.installed w display)
    (m : CoreJS.Module) (original : m ∈ state.before.modules)
    (names) (resolved : EntryExports.resolve m.name before.linked = .ok names) :
    ∃ after : CheckedLink state.layout.installed w display, ∃ exported,
      EntryExports.resolve m.name after.linked = .ok exported ∧ names.Perm exported := by
  obtain ⟨pair, _⟩ := state.orderedLinks ordered
  let after := pair.after.forWorld w display
  exact ⟨after, state.preservesPublicExports before after m original names resolved⟩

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
  obtain ⟨after, exported, found, perm⟩ := state.orderedNamespace ordered before m original names resolved
  refine ⟨after, exported, found, perm, ?_⟩
  intro dispatch fuel outcome output host reads
  simp only [PublicEnding, attempt, (state.orderedLinks ordered).directCalls w display dispatch fuel, perm.mem_iff]

/-- A client gets the original module's name lookup after normal startup.
It can retain addresses, call an export repeatedly, catch throws and read
other exports in the resulting state. A startup throw skips the client. -/
@[expose] def runPublicClient {w : World} {α : Type} (p : Program) (moduleName : String)
    (display : Display) (dispatch : Nat → Call w) (fuel : Nat)
    (client : (Name → Option Addr) → M w α) : Res w (Except Val α) :=
  attempt (do
    let ms ← link p
    let .ok cells := EntryExports.resolve moduleName ms | unknown "unresolved public namespace"
    DirectCallSchedule.run dispatch fuel (unitsOf ms)
    client (fun name => cells.lookup name)) (initialState w p.regions display)

private theorem sameLookup {names exported : EntryExports.Bindings} (perm : names.Perm exported)
    (unique : (names.map Prod.fst).Nodup) (name : Name) :
    names.lookup name = exported.lookup name := by
  cases found : names.lookup name with
  | none =>
    symm
    exact lookup_none_iff_not_mem_keys.mpr (fun h =>
      lookup_none_iff_not_mem_keys.mp found ((perm.map Prod.fst).mem_iff.mpr h))
  | some addr =>
    symm
    exact lookup_of_mem (perm.mem_iff.mp (lookup_mem found)) fun _ h =>
      nodup_keys unique (perm.mem_iff.mpr h) (lookup_mem found)

/-- Public membership alone cannot justify first-match lookup for a
malformed namespace with duplicate names. Uniqueness on the original side
suffices for all subsequent client behavior, including calls that throw.
Only actual return and throw observations are related. -/
theorem GraphState.orderedClient {state : GraphState}
    (ordered : (state.layout.proof matches .ordered _) = true)
    {w : World} {display : Display} {before : CheckedLink state.installed w display}
    {m : CoreJS.Module} (original : m ∈ state.before.modules)
    {names} (resolved : EntryExports.resolve m.name before.linked = .ok names)
    (unique : (names.map Prod.fst).Nodup)
    (dispatch : Nat → Call w) (fuel : Nat) {α : Type} (client : (Name → Option Addr) → M w α)
    (outcome : Except Val α) (final : State w) :
    runPublicClient state.installed m.name display dispatch fuel client = .ok outcome final ↔
      runPublicClient state.layout.installed m.name display dispatch fuel client = .ok outcome final := by
  obtain ⟨after, exported, found, perm⟩ := state.orderedNamespace ordered before m original names resolved
  have calls := (state.orderedLinks ordered).directCalls w display dispatch fuel
  simp only [M.bind_apply, before.equation, after.equation] at calls
  simp only [runPublicClient, attempt, M.bind_apply, before.equation, after.equation, resolved, found,
    calls, sameLookup perm unique]

end EsmSplit.Approaches.Operations

end
