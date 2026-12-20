module

public import Operations.Graph
public import Operations.Graph.Trace
public import Operations.Move
import NativeJs.Input

public section

namespace EsmSplit.Approaches.Operations.PrivateRegistrationFixture

open CoreJS CoreJS.LinkedBehavior

private def graphSource (text : String) (promises : List HostPromise := []) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init promises "entry.mjs" input)

def privateProgram (choose : String) (expose abrupt : Bool) (suffix : String)
    (deferred : Bool := false) : IO GraphState :=
  let schedule := if deferred then "queueMicrotask(() => { queueMicrotask(() => { throw fn(); }); }); " else ""
  let answer := if deferred then "7" else "fn()"
  graphSource <| "function off() { return false; } function on() { return true; } " ++
    "function read() { return " ++ (if expose then "hidden" else "7") ++ "; } " ++
    "function register(fn) { " ++ schedule ++ (if abrupt then "throw " else "return ") ++ answer ++ "; } " ++
    "const hidden = " ++ choose ++ "; export const result = register(read);" ++ suffix

def forEachCase (run : Bool → Bool → String → IO Unit) : IO Unit := do
  run false false ""
  run false true ""
  run true false ""
  run false false "const seen = result;"
  run false false "throw result;"
  run false true "throw null;"
  run false false "throw hidden;"

end EsmSplit.Approaches.Operations.PrivateRegistrationFixture

end
