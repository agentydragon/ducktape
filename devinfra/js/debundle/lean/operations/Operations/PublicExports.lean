module

public import Operations.Machine.Checkpoint
public import EsmSplit.CoreJS.Modules.CheckedLink
public import EsmSplit.CoreJS.Modules.EntryExports

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- In the linked graph, each original module's public names resolve to its
original live cells, including when a generated module now owns a cell. -/
@[expose] def PreservesPublicExports (originals : List CoreJS.Module) (source candidate : Program) : Prop :=
  ∀ {w : World} {display : Display} (before : CheckedLink source w display)
    (after : CheckedLink candidate w display) (original : CoreJS.Module),
    original ∈ originals →
    ∀ cells, EntryExports.resolve original.name before.linked = .ok cells →
      ∃ published, EntryExports.resolve original.name after.linked = .ok published ∧ cells.Perm published

/-- A client may use any public name, including aliases, and inspect the
actual state just before draining jobs. Export list order is immaterial. -/
@[expose]
def CheckpointObservation {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (owner : String) (fuel : Nat) (paused : State w)
    (client : (Name → Option Addr) → State w → Prop) : Prop :=
  beforeJobs w d fuel p = .ok () paused ∧
    ∃ rows, EntryExports.resolve owner link.linked = .ok rows ∧ (rows.map Prod.fst).Nodup ∧
      client (fun name => rows.lookup name) paused

end EsmSplit.Approaches.Operations
end
