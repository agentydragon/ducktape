module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarSchedule

open CoreJS

/-- Number cells along diagonals of constant region + index. For diagonal
d, the keys lie between d² and d² + d. The proof only needs equal cells
to give equal keys: a collision could reject a valid crossing. -/
def key (cell : Addr) : Nat :=
  let d := cell.region + cell.index
  d * d + cell.index

end EsmSplit.Approaches.Operations.ScalarSchedule

end
