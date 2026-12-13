module

meta import Operations.Resolved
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

private def authoredStep : Step :=
  { moves := [{ chunk := "main", owner := "worker"
                operation := { source := "main.mjs", target := "worker.mjs", units := [0]
                               importOrder := .declared ["authored.mjs"] }
                members := [], derived := ["derived.mjs"], authored := true }]
    imports := [] }

-- A module name can contain `: imports: ` even when its import list passed.
#guard (authoredStep.hint { reason := "export mismatch in module : imports: worker.mjs" }).reason.startsWith
  "main::worker: authored imports"
#guard (authoredStep.hint { reason := "the module lists itself", kind := .importList }).reason ==
  "the module lists itself"
