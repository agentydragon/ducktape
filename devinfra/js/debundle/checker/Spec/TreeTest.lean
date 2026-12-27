module

import Checker.Spec.Tree

open Debundle.Checker.AuthoredSpec

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def failed {ε α : Type} : Except ε α → Bool
  | .error _ => true
  | .ok _ => false

public def main : IO Unit := do
  let some tmp ← IO.getEnv "TEST_TMPDIR" | throw (IO.userError "missing TEST_TMPDIR")
  let root : System.FilePath := tmp
  IO.FS.createDirAll (root / "modules" / "left" / "nested")
  IO.FS.createDirAll (root / "modules" / "right" / "MiXeD")
  IO.FS.writeFile (root / "config.yaml")
    "main_chunk_id: main\ninputs: {root: src, js_list_path: list}\nchunks: {main: {module_roots: [left]}, other: {module_roots: [right]}}\n"
  IO.FS.writeFile (root / "modules" / "left" / "nested" / "a.yaml") "members: []\n"
  IO.FS.writeFile (root / "modules" / "right" / "b.yaml") "members: []\n"
  IO.FS.writeFile (root / "modules" / "right" / "MiXeD" / "Name.yaml") "members: []\n"
  let unsupported := root / "modules" / "right" / "MiXeD" / "other.yml"
  IO.FS.writeFile unsupported "members: []\n"
  let mixed ← (loadTree (root / "config.yaml") (root / "modules")).toBaseIO
  check (failed mixed) "unsupported selector extension accepted in a mixed tree"
  IO.FS.removeFile unsupported
  let tree ← loadTree (root / "config.yaml") (root / "modules")
  check (tree.modules.map (fun m => (m.chunk, m.path, m.canonicalPath)) == #[
    ("main", "nested/a", "nested/a"), ("other", "MiXeD/Name", "mixed/name"), ("other", "b", "b")])
    "module roots, authored/canonical paths, or logical ordering differ"
  check (failed (validateRoots #[{ rootPath := "a", chunkId := "main" },
    { rootPath := "a/b", chunkId := "other" }])) "overlapping roots accepted"
  check (failed (validateRoots #[{ rootPath := "../outside", chunkId := "main" }])) "parent path accepted"
  IO.FS.writeFile (root / "config.yaml")
    "main_chunk_id: main\ninputs: {root: src, js_list_path: list}\nchunks: {main: {module_roots: [left, right]}}\n"
  IO.FS.createDirAll (root / "modules" / "right" / "nested")
  IO.FS.createDirAll (root / "modules" / "right" / "NESTED")
  IO.FS.writeFile (root / "modules" / "right" / "NESTED" / "A.yaml") "members: []\n"
  let duplicate ← (loadTree (root / "config.yaml") (root / "modules")).toBaseIO
  check (failed duplicate) "case-colliding logical modules accepted"
