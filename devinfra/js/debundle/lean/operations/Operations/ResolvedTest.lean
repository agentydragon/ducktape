import Operations.Resolved

open EsmSplit.Approaches.Operations.Resolved

private def noReads (_ : Nat) : List Nat := []

#guard stepOrder 0 noReads == []
#guard stepOrder 4 noReads == [[0], [1], [2], [3]]

private def independentDependencies : Nat → List Nat
  | 0 => [2]
  | 1 => [3]
  | _ => []

-- Two disconnected dependency pairs keep their import-order tie, with each dependency first.
#guard stepOrder 5 independentDependencies == [[2], [0], [3], [1], [4]]

private def cycleWithIndependentVertices : Nat → List Nat
  | 0 => [1]
  | 1 => [2]
  | 2 => [0]
  | 4 => [3]
  | _ => []

-- Owners within an SCC keep import order; disconnected SCCs retain deterministic root order.
#guard stepOrder 5 cycleWithIndependentVertices == [[0, 1, 2], [3], [4]]
