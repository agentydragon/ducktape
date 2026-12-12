module

import Operations.DeploymentStartup
import Operations.Graph
import EsmSplit.CoreJS.Eval
import NativeJs.Input

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def decode (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

/-- A literal needed during initialization refuses decoding. The same
literal in an exported function can survive startup as a deferred body. -/
def main : IO Unit := do
  let entry := "entry.mjs"
  let dep := "provider.mjs"
  let input ← IO.ofExcept (decode {} entry
    "import { later } from './provider.mjs'; const x = 3; export { later }; export const result = x;")
  let .error refusal := decode input dep "const n = 2n; export function later() { return n; }"
    | throw (IO.userError "decoded the eager BigInt")
  unless refusal == "provider.mjs: statement 0: unsupported literal" do throw (IO.userError refusal)
  let full ← IO.ofExcept (decode input dep "export function later() { return 2n; }")
  let initial ← IO.ofExcept (GraphState.init [] entry full)
  let request := Operation.move ⟨entry, "worker.mjs", [1], .exact []⟩
  let moved ← IO.ofExcept ((initial.apply request []).mapError (·.reason))
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match accepted : moved.checkDeploymentStartup deployment with
  | .error why => throw (IO.userError why)
  | .ok startup =>
    have ⟨_empty, same⟩ := GraphState.checkDeploymentStartup_fullLayout accepted
    have _installed : LinkedInput.installTemplates moved.checked.program moved.templates =
        .ok moved.layout.installed := startup.installed.trans (congrArg Except.ok same)
    for p in [initial.installed, startup.candidate] do
      let some names := exports World.probe p | throw (IO.userError "missing exports")
      let some addr := names.lookup "later" | throw (IO.userError "lost the function")
      let .ok () final := runProgram World.probe [] 32 p | throw (IO.userError "startup failed")
      let .ok fn s := readCell addr final | throw (IO.userError "uninitialized export")
      let .unknown (.model reason) _ := callFn 32 fn .undef [] s
        | throw (IO.userError "unexpected outcome from the deferred function")
      unless reason.contains "unsupported literal" do throw (IO.userError reason)

end
