module

public import Operations.PrivateThrowEntry

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior

/-- Arbitrary reached states may retain closures outside the global region.
Check the actual queue and callback errors against each candidate frame. -/
def rows? (s : State w) (us vs : List LinkedUnit) : Option (PLift (Rows s us vs)) :=
  let roots := fun allowed => (CheckpointRoots.check allowed s).toOption
  rowsWith? s us vs (fun _ n => n.addr.region == globalObject.region) roots <|>
    rowsWith? s us vs (fun c n => n != .cell c) roots

end EsmSplit.Approaches.Operations.PrivateThrow
end
