module

import EsmSplit.CoreJS.ImportSurface

public section

open CoreJS.ImportSurface

private def loader (path argument : String) (label := "😀") : File :=
  { path, bytes := s!"const load = () => [{label.quote}, import({argument})];" }

def main : IO Unit := do
  let old := loader "main.js" "'./a.js'"
  let moved := loader "src/loader.js" "\"../a.js\""
  let before ← IO.ofExcept (index old)
  let after ← IO.ofExcept (index moved)
  let _ ← IO.ofExcept (check before 0 after 0)
  let [a] ← IO.ofExcept (before.parsed.observe old.path 0) | throw (IO.userError "expected an original arrow")
  let [b] ← IO.ofExcept (after.parsed.observe moved.path 0) | throw (IO.userError "expected a moved arrow")
  unless a.nativeText != b.nativeText && a.tokens.map (·.target) == ["a.js"] do
    throw (IO.userError "expected different visible spellings of the same import target")
  let d := fun (i : Nat) (target : String) => s!"<{i}:{target}>"
  unless render d a.form == "() => [\"😀\", import(<0:a.js>)]" && render d a.form == render d b.form do
    throw (IO.userError "the shared presentation changed ordinary text")
  let refuse (candidate : File) (expected : String) : IO Unit := do
    let index' ← IO.ofExcept (index candidate)
    match check before 0 index' 0 with
    | .ok _ => throw (IO.userError "accepted a changed target, ordinary byte, or unnecessary spelling")
    | .error why => unless why == expected do throw (IO.userError why)
  refuse (loader "src/loader.js" "\"../b.js\"") "callable text or import target changed"
  refuse (loader "src/loader.js" "\"../a.js\"" "other") "callable text or import target changed"
  refuse (loader "main.js" "\"./a.js\"") "unnecessary or noncanonical import edit"
  refuse (loader "src/loader.js" "\".././a.js\"") "unnecessary or noncanonical import edit"

  let object (path arg : String) : File :=
    { path, bytes := "const f = () => ({ make() { return () => import(" ++ arg ++ "); } });" }
  let nested := object "main.js" "'./a.js'"
  let nestedMoved := object "src/loader.js" "\"../a.js\""
  let originalObject ← IO.ofExcept (index nested)
  let movedObject ← IO.ofExcept (index nestedMoved)
  let _ ← IO.ofExcept (check originalObject 0 movedObject 0)
  let callables ← IO.ofExcept (originalObject.parsed.observe nested.path 0)
  unless callables.map Callable.nativeText == [
      "() => ({ make() { return () => import('./a.js'); } })",
      "make() { return () => import('./a.js'); }", "() => import('./a.js')"] do
    throw (IO.userError s!"incorrect nested callable ranges: {callables.map Callable.nativeText}")
