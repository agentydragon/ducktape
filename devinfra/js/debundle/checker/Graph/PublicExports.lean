module

public import CoreJS.Modules.CheckedLink
public import CoreJS.Modules.EntryExports

public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- In the linked graph, each original module's public names resolve to its
original live cells, including when a generated module now owns a cell. -/
@[expose] def PreservesPublicExports (originals : List CoreJS.Module) (source candidate : Program) : Prop :=
  ∀ {w : World} {display : Display} (before : CheckedLink source w display)
    (after : CheckedLink candidate w display) (original : CoreJS.Module),
    original ∈ originals →
    ∀ cells, EntryExports.resolve original.name before.linked = .ok cells →
      ∃ published, EntryExports.resolve original.name after.linked = .ok published ∧ cells.Perm published

end Debundle.Checker
end
