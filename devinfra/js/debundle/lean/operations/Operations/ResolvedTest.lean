module

meta import Operations.Resolved
meta import Operations.ImportProviders
import Operations.Resolved
import Operations.ImportProviders


open EsmSplit.Approaches.Operations.Resolved

private def providerImports : List CoreJS.Import := [
  { source := "first.mjs", names := [("publicA", "localA"), ("unused", "notUsed")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
  { source := "first.mjs", names := [("publicC", "localC")] },
  { source := "bare.mjs", names := [] },
]

private def usedLocals (name : CoreJS.Name) : Bool :=
  name == "localA" || name == "localB" || name == "localC"

-- Preserve provider order, combine repeated provider rows, and match imported
-- local names rather than their exported spellings.
#guard EsmSplit.Approaches.Operations.ImportProviders.usedBy providerImports usedLocals == [
  { source := "first.mjs", names := [("publicA", "localA"), ("publicC", "localC")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
]
#guard EsmSplit.Approaches.Operations.ImportProviders.usedBy providerImports (fun _ => false) == []

#guard stepOrder #[] == []
#guard stepOrder #[[], [], [], []] == [[0], [1], [2], [3]]

-- Two disconnected dependency pairs keep their import-order tie, with each dependency first.
#guard stepOrder #[[2], [3], [], [], []] == [[2], [0], [3], [1], [4]]

-- Owners within an SCC keep import order; disconnected SCCs retain deterministic root order.
#guard stepOrder #[[1], [2], [0], [], [3]] == [[0, 1, 2], [3], [4]]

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
