module

import SplitPlan.ModuleFiles

open SplitPlan.ModuleFiles

private def part : OutputPart :=
  { programs := ({} : ESTree.Files).insert "entry.mjs" { body := #[], sourceType := .module }
    source := "// staged module\n"
    verbatim := true }

private def publish (root out : System.FilePath) (verify : IO Unit) : IO Unit := do
  let result ← certifyOutput [part] out (root / "work") fun tree => do
    unless (← IO.FS.readFile (tree.directory / "entry.mjs")) == part.source do
      throw (IO.userError "missing staged module")
    verify
    return .ok ()
  IO.ofExcept result

private def checkCleanup (root : System.FilePath) : IO Unit := do
  if ← (root / ".split-proof-work").pathExists then
    throw (IO.userError "publication left a staging directory")

private def collision (root out : System.FilePath) (verify : IO Unit) : IO Unit := do
  match ← (publish root out verify).toBaseIO with
  | .ok () => throw (IO.userError s!"replaced {out}")
  | .error e => unless e.toString.contains "cannot publish" do throw e
  checkCleanup root
  if ← (out / "entry.mjs").pathExists then
    throw (IO.userError s!"wrote into {out}")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let existing := root / "existing"
  IO.FS.createDir existing
  collision root existing (pure ())
  unless (← existing.readDir).isEmpty do throw (IO.userError "modified existing directory")

  -- Create the competing directory after readback, before the commit. An
  -- ordinary rename can silently replace it precisely because it is empty.
  let late := root / "late"
  collision root late (IO.FS.createDir late)
  unless (← late.readDir).isEmpty do throw (IO.userError "modified late directory")

  let marker := existing / "owner"
  IO.FS.writeFile marker "keep"
  collision root existing (pure ())
  unless (← IO.FS.readFile marker) == "keep" do throw (IO.userError "lost existing content")

  let fresh := root / "fresh"
  publish root fresh (pure ())
  checkCleanup root
  unless (← IO.FS.readFile (fresh / "entry.mjs")) == part.source do
    throw (IO.userError "published module differs from staged module")
