module

import Operations.Scalar.Authored

open CoreJS EsmSplit EsmSplit.Approaches.Operations ModuleFiles ScalarAuthored

public def main (args : List String) : IO Unit := do
  let [dir, out] := args | throw (IO.userError "expected fixture and output directories")
  let root := System.FilePath.mk dir
  let bad ← ScalarAuthored.load root "wrong"
  let .error "wrong selector owners" := ScalarAuthored.resolve bad |
    throw (IO.userError "valid selectors assigned to wrong owners were not refused")
  let f ← ScalarAuthored.load root
  let .error "wrong executable inventory" := ScalarAuthored.resolve {f with text := f.text ++ "\nconst spare = 0;"} |
    throw (IO.userError "accepted a fifth unclaimed unit")
  let config := f.tree.config
  let reversed := {config with chunkImports := config.chunkImports.map fun (chunk, requests) =>
    (chunk, requests.reverse)}
  let .error "unexpected request order" := ScalarAuthored.resolve {f with tree := {f.tree with config := reversed}} |
    throw (IO.userError "accepted reversed effective entry requests")
  let h ← IO.ofExcept (ScalarAuthored.resolve f)
  let p ← IO.ofExcept h.prepare
  let out := System.FilePath.mk out
  IO.ofExcept (← ScalarTree.stage p (out / "emitted") (out / "work") fun _ physical => do
    let _ ← (h.realized p physical).output
    pure ())
