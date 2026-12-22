module

public import Operations.Machine.Outer.Rows
public import Operations.Deployment.Startup
public import Operations.Graph
public import EsmSplit.CoreJS.Modules.EntryExports

public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open OrderedMachine (active sameStart)

variable {w : World} {d : Display} {p q : Program}

/-- Check the scopes and the unfiltered first actions once, on probe links.
Transport below uses the actual world and display and any outer handler. -/
structure Ready (p q : Program) : Prop where
  runs : ∀ {world : World} {display : Display}
    (l : CheckedLink p world display) (r : CheckedLink q world display)
    (dispatch : Nat → Call world) (fuel : Nat),
    run dispatch fuel (unitsOf l.linked) l.ready = run dispatch fuel (unitsOf r.linked) r.ready

theorem ready (links : OrderedLinks p q) (pair : CheckedProbePair p q)
    (scope : compatible (active pair.before) (active pair.after) = true)
    (start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true) :
    Ready p q := by
  constructor
  intro world display l r dispatch fuel
  rw [OrderedMachine.unique l (pair.before.forWorld world display),
    OrderedMachine.unique r (pair.after.forWorld world display)]
  exact ordered_full dispatch links _ _ scope fuel (fun _ => start)

def check (links : OrderedLinks p q) (pair : CheckedProbePair p q) : Except String (PLift (Ready p q)) := do
  if scope : compatible (active pair.before) (active pair.after) = true then
    if start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true then
      return ⟨ready links pair scope start⟩
    else throw "different first machine actions"
  else throw "unsupported changed scope"

/-- Public startup ends on a normal return or JS throw. All reads come
from this one final state, including the output and the host's handles. -/
@[expose] def Ending (l : CheckedLink p w d) (names : EntryExports.Bindings)
    (dispatch : Nat → Call w) (fuel : Nat) (outcome : Except Val Unit)
    (output : Array String) (host : Host w) (reads : Addr → Res w Val) : Prop :=
  ∃ final, attempt (run dispatch fuel (unitsOf l.linked)) l.ready = .ok outcome final ∧
    final.out = output ∧ final.world = host ∧ ∀ binding ∈ names, readCell binding.2 final = reads binding.2

variable {state : GraphState}

theorem publication {deployment startup actual}
    (accepted : state.checkDeploymentStartup deployment = .ok startup)
    (published : startup.Verified actual)
    (ordered : (state.layout.proof matches .ordered _) = true)
    (aligned : Ready state.installed state.layout.installed) :
    (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] ∧
    reinstall actual state.templates = .ok state.layout.installed ∧
    ∀ {world : World} {display : Display} (before : CheckedLink state.installed world display)
      (m : CoreJS.Module), m ∈ state.before.modules →
      ∀ names, EntryExports.resolve m.name before.linked = .ok names →
        ∃ after : CheckedLink state.layout.installed world display, ∃ exported,
          EntryExports.resolve m.name after.linked = .ok exported ∧ names.Perm exported ∧
          ∀ dispatch fuel outcome output (host : Host world) reads,
            Ending before names dispatch fuel outcome output host reads ↔
              Ending after exported dispatch fuel outcome output host reads := by
  obtain ⟨full, same⟩ := GraphState.checkDeploymentStartup_fullLayout accepted
  refine ⟨full, published.1.trans (congrArg Except.ok same), ?_⟩
  intro world display before m original names resolved
  obtain ⟨pair, _⟩ := state.orderedLinks ordered
  let after := pair.after.forWorld world display
  obtain ⟨exported, found, perm⟩ := state.preservesPublicExports before after m original names resolved
  refine ⟨after, exported, found, perm, ?_⟩
  intro dispatch fuel outcome output host reads
  simp only [Ending, attempt, aligned.runs before after dispatch fuel, perm.mem_iff]

@[expose] def client {α : Type} (l : CheckedLink p w d) (moduleName : String)
    (dispatch : Nat → Call w) (fuel : Nat) (use : (Name → Option Addr) → M w α) :
    Res w (Except Val α) :=
  attempt (do
    let .ok cells := EntryExports.resolve moduleName l.linked | unknown "unresolved public namespace"
    run dispatch fuel (unitsOf l.linked)
    use (fun name => cells.lookup name)) l.ready

/-- A first-match client needs unique names on the source. Its own effects
and exceptions, or the startup throw that skips it, agree exactly. -/
theorem client_eq (aligned : Ready state.installed state.layout.installed)
    {before : CheckedLink state.installed w d} (after : CheckedLink state.layout.installed w d)
    {m : CoreJS.Module} (original : m ∈ state.before.modules)
    {names} (resolved : EntryExports.resolve m.name before.linked = .ok names)
    (unique : (names.map Prod.fst).Nodup)
    (dispatch : Nat → Call w) (fuel : Nat) {α : Type} (use : (Name → Option Addr) → M w α) :
    client before m.name dispatch fuel use = client after m.name dispatch fuel use := by
  obtain ⟨exported, found, perm⟩ := state.preservesPublicExports before after m original names resolved
  simp only [client, attempt, M.bind_apply, resolved, found,
    aligned.runs before after dispatch fuel, EntryExports.lookup_eq_of_perm perm unique]

end EsmSplit.Approaches.Operations.MachineOuter

end
