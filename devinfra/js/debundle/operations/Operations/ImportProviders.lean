module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

namespace EsmSplit.Approaches.Operations.ImportProviders

/-- Keep the source-ordered providers whose local imports are used. Requests
from the same provider are combined in their original name order. -/
def usedBy (imports : List CoreJS.Import) (uses : CoreJS.Name → Bool) : List CoreJS.Import :=
  ((imports.map (·.source)).eraseDups).filterMap fun provider =>
    let names := (imports.filter (·.source == provider)).flatMap (·.names)
    let selected := names.filter fun (_, localName) => uses localName
    if selected.isEmpty then none
    else some ({ source := provider, names := selected } : CoreJS.Import)

end EsmSplit.Approaches.Operations.ImportProviders

end
