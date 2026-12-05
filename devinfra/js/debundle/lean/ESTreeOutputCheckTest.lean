import EsmSplit.ESTree.OutputCheck
import NativeJs.Input

open ESTree.OutputCheck

def main : IO Unit := do
  -- The prefix exercises UTF-16 offsets, and moving a callable's offset preserves its text.
  let source := "/* 😀 */ export function f() { return 7; }"
  let planned := (← IO.ofExcept (NativeJs.resolveSource source)).program
  let input ← IO.ofExcept (original source [])
  let shifted := (← IO.ofExcept (NativeJs.resolveSource ("\n" ++ source))).program
  IO.ofExcept (compare input planned shifted)
  -- This edit changes Function.prototype.toString() without changing syntax.
  let edited := (← IO.ofExcept (NativeJs.resolveSource (source.replace "return 7" "return  7"))).program
  let .error "callable source text differs" := compare input planned edited |
    throw (IO.userError "expected refusal of changed callable text")
  return ()
