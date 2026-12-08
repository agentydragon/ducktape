import Operations.Main
import EditorInit.Startup

open EsmSplit.Approaches.Operations

private def loadDeployment (path : System.FilePath) : IO StartupDeployment := do
  let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile path))
  let profile ← IO.ofExcept (json.getObjValAs? String "profile")
  unless profile == "excalidraw-page" do throw (IO.userError s!"unknown startup deployment profile: {profile}")
  let origin ← IO.ofExcept (json.getObjValAs? String "origin")
  let inputs ← IO.ofExcept (EditorInit.Deployment.ofJson json)
  return { trace := EditorInit.traceStartup origin inputs, certify := EditorInit.certifyStartup origin inputs }

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← EsmSplit.Approaches.Operations.main args loadDeployment
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
