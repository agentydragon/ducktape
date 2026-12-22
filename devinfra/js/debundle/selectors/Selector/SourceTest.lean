module

import NativeJs.Parser
import Selector.Source

public section

open Selector.Source

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  let program ← IO.ofExcept <| NativeJs.parse
    "import { value as fetch } from './dep.mjs'; const a = 1, b = 2; if (a) { var c = 3; } function d() {} import * as dep from './other.mjs';"
  let source ← IO.ofExcept <| index program
  check (source.units.map (·.statement) == #[0, 1, 1, 2, 3, 4]) "wrong statement to unit mapping"
  check (source.declarations.getD "a" #[] == #[1]) "first declarator not indexed"
  check (source.declarations.getD "b" #[] == #[2]) "second declarator not indexed"
  check (source.declarations.getD "c" #[] == #[3]) "module var inside block not indexed"
  check (program.body.map isAnonymousStatement == #[false, false, true, false, false])
    "only the whole if statement can be claimed anonymously, including its hoisted var"
  check (source.declarations.getD "d" #[] == #[4]) "function declaration not indexed"
  check (source.shadowed.contains "fetch") "import did not shadow global"
  check (source.imports.get? "dep" == some 5) "import ordinal did not account for the split"
  check (!(source.declarations.contains "fetch")) "import incorrectly acquired a source declaration"

end
