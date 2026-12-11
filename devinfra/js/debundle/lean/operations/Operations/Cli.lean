import Operations.Main

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← EsmSplit.Approaches.Operations.main args
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
