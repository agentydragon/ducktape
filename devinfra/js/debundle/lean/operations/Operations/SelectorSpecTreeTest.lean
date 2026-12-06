import Operations.SelectorSpecTree

open EsmSplit.Approaches.Operations.AuthoredSpec

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def failed {ε α : Type} : Except ε α → Bool
  | .error _ => true
  | .ok _ => false

def main : IO Unit := do
  let some tmp ← IO.getEnv "TEST_TMPDIR" | throw (IO.userError "missing TEST_TMPDIR")
  let root : System.FilePath := tmp
  IO.FS.createDirAll (root / "modules" / "left" / "nested")
  IO.FS.createDirAll (root / "modules" / "right")
  IO.FS.writeFile (root / "config.yaml")
    "main_chunk_id: main\nmodule_roots: {left: main, right: other}\ninputs: {root: src, js_list_path: list}\nunassigned_mode: {}\n"
  IO.FS.writeFile (root / "modules" / "left" / "nested" / "a.yaml") "members: []\n"
  IO.FS.writeFile (root / "modules" / "right" / "b.yaml") "members: []\n"
  IO.FS.writeFile (root / "modules" / "right" / "ignored.yml") "invalid: [\n"
  let tree ← loadTree (root / "config.yaml") (root / "modules")
  check (tree.modules.map (fun m => (m.chunk, m.path)) == #[("main", "nested/a"), ("other", "b")])
    "module roots or logical ordering differ"
  check (failed (validateRoots #[("a", "main"), ("a/b", "other")])) "overlapping roots accepted"
  check (failed (validateRoots #[("../outside", "main")])) "parent path accepted"
  IO.FS.writeFile (root / "config.yaml")
    "main_chunk_id: main\nmodule_roots: {left: main, right: main}\ninputs: {root: src, js_list_path: list}\nunassigned_mode: {}\n"
  IO.FS.createDirAll (root / "modules" / "right" / "nested")
  IO.FS.writeFile (root / "modules" / "right" / "nested" / "a.yaml") "members: []\n"
  let duplicate ← (loadTree (root / "config.yaml") (root / "modules")).toBaseIO
  check (failed duplicate) "duplicate logical modules accepted"
