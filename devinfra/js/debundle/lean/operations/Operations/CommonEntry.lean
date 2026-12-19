module

public import Operations.LiteralView
public import Operations.CommonPrefix
public import Operations.ProjectedSuffix
public import Operations.ReachedCallInterval

public section

namespace EsmSplit.Approaches.Operations.CommonValidator

open CoreJS CoreJS.LinkedBehavior

/-- Pick the source summary from the actual linked syntax after alignment.
Both producers must finish the same checked plan; neither may retry a refusal. -/
def check (pair : CheckedProbePair p q) : Except String (Result p q) :=
  checkView pair fun prep => LiteralView.choose prep fun _ => do
    let cut := ProjectedSuffix.split prep.index.sourceKeys.toList prep.index.targetKeys.toList
    let n := cut.left.length
    let row := slotRow prep
    -- A named call in the common tail is a barrier, not the moved call.
    for i in [:n] do
      if let .decl .const _ (.call (.var _) []) := (row i).stmt then
        return ReachedCallInterval.prepareAt prep i
    return arithmeticPrefix prep n

end EsmSplit.Approaches.Operations.CommonValidator

end
