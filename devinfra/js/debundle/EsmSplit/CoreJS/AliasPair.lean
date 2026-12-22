module

public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.Footprint.RegionFrame

public section

namespace CoreJS.ExactProjectedSwap

/-- Lexical declarations initialize their own cell. A `var` initializer is
an assignment, so it also needs an initialized, mutable target from linking. -/
def declWritable? (kind : DeclKind) (ready : State World.probe) (cell : Addr) :
    Option (PLift (kind = .var → Writable ready cell)) :=
  if isVar : kind = .var then
    if writable : writableAt ready cell then some ⟨fun _ => writable_of_writableAt writable⟩
    else none
  else some ⟨fun h => (isVar h).elim⟩

end CoreJS.ExactProjectedSwap

end
