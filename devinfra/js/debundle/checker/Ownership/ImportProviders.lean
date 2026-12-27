module

public import CoreJS.Modules.ModuleInput
public import Std.Data.HashMap.Basic
public import Std.Data.HashSet.Basic

@[expose] public section

namespace Debundle.Checker.ImportProviders

structure Binding where
  source : String
  providerOrder : Nat
  nameOrder : Nat
  names : ESTree.ImportBinding

abbrev Index := Std.HashMap CoreJS.Name (List Binding)

/-- Rank providers at their first request, even a bare one. Within a
provider, preserve every occurrence in the original import list. -/
def index (imports : List CoreJS.Import) : Index := Id.run do
  let mut providers : Std.HashMap String Nat := {}
  let mut byLocal : Index := {}
  let mut ordinal := 0
  for req in imports do
    let rank := providers.getD req.source providers.size
    providers := providers.insert req.source rank
    for pair in req.names do
      let binding : Binding := ⟨req.source, rank, ordinal, pair⟩
      byLocal := byLocal.alter pair.localName fun bs => some (binding :: bs.getD [])
      ordinal := ordinal + 1
  return byLocal

/-- Look up only the generated module's free names. Restore source order
before coalescing requests so hash iteration cannot affect import order. One
declaration cannot hold named imports beside a namespace. -/
def usedBy (byLocal : Index) (used : Std.HashSet CoreJS.Name) : List CoreJS.Import :=
  let selected := used.toList.flatMap fun name => byLocal.getD name []
  let ordered := selected.mergeSort fun a b =>
    a.providerOrder < b.providerOrder || (a.providerOrder == b.providerOrder && a.nameOrder ≤ b.nameOrder)
  ordered.foldr (fun b acc =>
    match acc with
    | req :: rest =>
      if req.source == b.source && !(b.names :: req.names).any (·.imported == CoreJS.ModuleInput.namespaceExport) then { req with names := b.names :: req.names } :: rest
      else ⟨b.source, [b.names]⟩ :: acc
    | [] => [⟨b.source, [b.names]⟩]) []

end Debundle.Checker.ImportProviders

end
