module

import Operations.Scalar.AuthoredReceipt

open CoreJS EsmSplit EsmSplit.Approaches.Operations ModuleFiles ScalarAuthored

public def main (args : List String) : IO Unit := do
  let [dir, out, reference, digest] := args | throw (IO.userError "expected fixture, output, reference file and digest")
  let root := System.FilePath.mk dir
  let f ← ScalarAuthored.load root
  let config := f.tree.config
  let grouped := {config with unassignedMode := #[("main", .perAtomicGroup)]}
  let .error why := ScalarAuthored.resolve {f with tree := {f.tree with config := grouped}} |
    throw (IO.userError "accepted grouping with an unclaimed entry unit")
  unless why.contains "per_atomic_group is unsupported for unclaimed executable unit 3" do
    throw (IO.userError s!"unexpected residual refusal: {why}")
  let h ← IO.ofExcept (ScalarAuthored.resolve f)
  unless h.spec.sourceSha256 == some digest do throw (IO.userError "selector digest differs from the selected source")
  let selected ← IO.FS.readBinFile reference
  let p ← IO.ofExcept h.prepare
  -- Changing only the batch order policy leaves the selected moves and
  -- request list untouched. The pair runs units 0 and 2 before the middle runs unit 1.
  let .error order := p.initial.apply (.batch ScalarTree.moves ScalarTree.requests .preserve) [] |
    throw (IO.userError "preserve admitted the checked-order interleaving")
  unless order.reason == "phases change startup order at position 1: expected main.mjs unit 1, found main.mjs unit 2" do
    throw (IO.userError order.reason)
  let out := System.FilePath.mk out
  let stage (dest work : String) (fuel : Nat) := ScalarTree.stage p (out / dest) (out / work) fun tree physical => do
    return (⟨tree, ← receipt h p selected fuel tree physical⟩ : (t : Readback) × Receipt h p selected fuel t)
  let ⟨_, accepted⟩ ← IO.ofExcept (← stage "emitted" "work" 128)
  unless accepted.bindings.lookup "result" == some accepted.cell do throw (IO.userError "missing live export")
  let .error "machine evaluation exhausted" ← stage "short" "short-work" 1 |
    throw (IO.userError "expected startup refusal at one tick")
  if ← (out / "short").pathExists then throw (IO.userError "exhausted startup was promoted")
