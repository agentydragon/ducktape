module

public import Operations.Graph.Trace
public import Operations.RequestSegment
public import EsmSplit.CoreJS.Observation.InteractivePath

@[expose] public section

namespace EsmSplit.Approaches.Operations.InteractivePath

open CoreJS CoreJS.LinkedBehavior CoreJS.InteractivePath CoreJS.InteractivePath.Schedule

export CoreJS.InteractivePath.Schedule (supply)

abbrev planTree {w : World} (fuel : Nat) := traverse (Machine.runUnits (W := w) fuel) (RequestSegment.inspect fuel)

theorem planTree_runs {s : State w} (h : Runs (planTree fuel plan rows s) result) :
    Machine.runUnits fuel rows s = result := traverse_runs h

structure LinkedPath (p : Program) (w : World) (d : Display) (fuel : Nat) where
  link : CheckedLink p w d
  plan : List Nat

def LinkedPath.tree (a : LinkedPath p w d fuel) : Tree w :=
  planTree fuel a.plan (unitsOf a.link.linked) a.link.ready

theorem LinkedPath.runs (a : LinkedPath p w d fuel) (h : Runs a.tree r) :
    beforeJobs w d fuel p = r := by
  simp only [beforeJobs, M.bind_apply, a.link.equation]
  exact planTree_runs h

structure CheckedPaths (p q : Program) (w : World) (d : Display) (fuel : Nat)
    (answers : Event → List Reply) (globals : List Val) where
  source : LinkedPath p w d fuel
  target : LinkedPath q w d fuel
  names : List (Name × Addr)
  sourceExports : exports w p = some names
  targetExports : ∃ ns, exports w q = some ns ∧ names.Perm ns
  related : Related (protocol answers globals (names.map Prod.snd)) source.tree target.tree

/-- Check the admissible replies on independently reached paths and observe the
live entry exports. Equal names at different cells do not suffice. -/
def CheckedPaths.check (left : LinkedPath p w d fuel) (right : LinkedPath q w d fuel)
    (answers : Event → List Reply) (globals : List Val) (compare : Compare w) :
    Except String (CheckedPaths p q w d fuel answers globals) := do
  checkExported (exports w p) (exports w q) (max left.plan.length right.plan.length) compare answers globals
    (fun _ => left.tree) (fun _ => right.tree) (fun names hs ht pair =>
      ⟨left, right, names, hs, ht, pair⟩)

variable {w : World} {p q : Program} {d : Display} {fuel : Nat} {answers : Event → List Reply} {globals : List Val}

theorem CheckedPaths.equivalent (c : CheckedPaths p q w d fuel answers globals) :
    Interaction.Equivalent (protocol answers globals (c.names.map Prod.snd)).contract step step
      c.source.tree c.target.tree := c.related.equivalent

theorem CheckedPaths.production (c : CheckedPaths p q w d fuel answers globals) :
    Related (protocol answers globals (c.names.map Prod.snd))
      (.finish (beforeJobs w d fuel p)) (.finish (beforeJobs w d fuel q)) := by
  obtain ⟨_, _, left, right, ends⟩ := productionBranch c.related
  rwa [c.source.runs left, c.target.runs right]

/-- The checked paths observe the installed module schedules before the FIFO drain. -/
theorem installed {state : GraphState} {actual : Except String Program} {output : Program}
    (c : CheckedPaths state.installed state.layout.installed w state.startupDisplay fuel answers globals)
    (files : state.CertifiedOutput actual output) :
    ∃ target : LinkedPath output w state.startupDisplay fuel,
      let spec := protocol answers globals (c.names.map Prod.snd)
      Interaction.Equivalent spec.contract step step c.source.tree target.tree ∧
      Interaction.Equivalent spec.contract step step target.tree c.source.tree ∧
      Related spec (.finish (beforeJobs w state.startupDisplay fuel state.installed))
        (.finish (beforeJobs w state.startupDisplay fuel output)) := by
  rw [files.target]
  exact ⟨c.target, c.equivalent, c.equivalent.symm, c.production⟩

end EsmSplit.Approaches.Operations.InteractivePath

end
