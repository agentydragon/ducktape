module

import ESTree.OutputCheck
import NativeJS.Input

public section

/-- Compare the planned source with the physical module exercised by Node. -/
def main : List String → IO UInt32
  | [source, path] => do
    let input ← IO.ofExcept (ESTree.OutputCheck.original source [])
    let planned ← IO.ofExcept (NativeJS.resolveSource source)
    let observed ← NativeJS.readModule path
    match ESTree.OutputCheck.compare input planned.program observed.program with
    | .ok _ => return 0
    | .error why =>
      IO.eprintln why
      return 1
  | _ => throw (IO.userError "expected planned source and staged file")

end
