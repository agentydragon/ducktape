module

import SplitPlan.ModulePath

open SplitPlan

private def checkPath (path : String) (expected : Bool) : IO Unit := do
  unless pathSegments path == path.splitOn "/" do
    throw (IO.userError s!"path segments differ from String.splitOn for {repr path}")
  unless safeModulePath path == expected do
    throw (IO.userError s!"expected safeModulePath {repr path} to be {expected}")

public def main : IO Unit := do
  for path in ["", ".", "..", "a/./b", "a/../b", "a\\b", "/", "/root", "a//b", "a/", "café.mjs",
      "a b", "a?b", "a#b", "%2e%2e/file"] do
    checkPath path false
  for path in ["entry.mjs", "A_z-0.9~", "nested/path/file.mjs", ".hidden", "..."] do
    checkPath path true
