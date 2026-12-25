module

import EsmSplit.CoreJS.Modules.LinkedInput
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTree.Decode

public section

open CoreJS Lean

private def realm := HostPremises.ecmascript.specialize (ECMAScriptStartup.world { errorRealm := some .node })

private def observe (program : Program) (budget : Nat) : M realm Val := do
  let linked ← link program
  let [(_, env)] := linked | unknown "expected one linked module"
  Machine.runUnits 1024 (unitsOf linked)
  Machine.drainJobs 1024 budget
  readVar env "trace"

def main : IO Unit := do
  let json ← IO.ofExcept (Json.parse (← (← IO.getStdin).getLine))
  let ast ← IO.ofExcept (json.getObjVal? "source" >>= ESTree.Decode.program)
  let budget ← IO.ofExcept (json.getObjVal? "budget" >>= Json.getNat?)
  let program ← IO.ofExcept (LinkedInput.program ast {} {} "main" .standaloneECMAScript)
  match observe program budget (initialState realm program.regions []) with
  | .ok (.str out) _ => IO.println (toJson out).compress
  | .fuel => IO.println "null"
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "expected the final trace string")

end
