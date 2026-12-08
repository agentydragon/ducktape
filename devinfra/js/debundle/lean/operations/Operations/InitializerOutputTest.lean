import Operations.InitializerOutput
import NativeJs.Input

open EsmSplit.Approaches.Operations

private def original : String :=
  "var factory = () => 42; export { factory }; var result = factory(); export { result };"

private def caller : String :=
  "import { factory, initialize } from './factory.mjs'; var result = initialize(); export { factory, result };"

private def provider : String :=
  "var factory = () => 42; export { factory }; export const initialize = () => factory();"

private def stock (source := original) : Except String GraphState := do
  let parsed ← NativeJs.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let state ← GraphState.init [] "entry.mjs" input
  (state.apply (.move ⟨"entry.mjs", "factory.mjs", [0], .declared []⟩) []).mapError (·.reason)

private def check (state : GraphState) (call make : String) :
    Except String (InitializerOutput.CheckedOutput state) := do
  let call ← NativeJs.resolveSource call
  let make ← NativeJs.resolveSource make
  InitializerOutput.check state "entry.mjs" "factory.mjs" 2 "initialize" call make

private def refuse (state : GraphState) (call make message : String) : IO Unit := do
  let .error actual := check state call make | throw (IO.userError s!"accepted invalid initializer: {message}")
  unless actual.contains message do throw (IO.userError s!"expected '{message}', got '{actual}'")

def main : IO Unit := do
  let state ← IO.ofExcept stock
  let result ← IO.ofExcept (check state caller provider)
  unless result.helperId.toNat == 1 do throw (IO.userError "did not reuse the original local export ordinal")
  let some module := result.candidate.find "entry.mjs" | throw (IO.userError "lost the entry module")
  unless module.body.map Prod.fst == [2] do throw (IO.userError "renumbered the original declaration")
  refuse state caller (provider.replace "42" "43") "emitted syntax differs from original var declaration 0"
  refuse state caller (provider ++ " globalThis.extra = true;") "exactly one additional executable unit"
  refuse state (caller.replace "factory, result }" "factory, result, initialize }") provider "changed caller exports"
  refuse state caller (provider ++ " export { factory as extra };") "unchanged existing exports"
  refuse state caller ("import './foreign.mjs'; " ++ provider) "changed provider imports"
  refuse state (caller.replace "factory, initialize" "otherFactory as factory, initialize") provider
    "unchanged existing requests"
  let renamed ← IO.ofExcept ((state.apply (.rename ⟨"factory.mjs", "factory", "make"⟩) []).mapError (·.reason))
  let namedCaller := (caller.replace "factory, initialize" "make, initialize").replace "factory, result" "make as factory, result"
  let namedProvider := provider.replace "factory" "make"
  let _ ← IO.ofExcept (check renamed namedCaller namedProvider)

  let templateSite := " var tagged = factory`raw`;"
  let templated ← IO.ofExcept (stock (original ++ templateSite))
  let templateResult ← IO.ofExcept (check templated (caller ++ templateSite) provider)
  unless (templateResult.candidate.find CoreJS.templateProviderName).isSome do
    throw (IO.userError "lost the stock template registry")

  let opaqueTail := " while (false) { 1; }"
  let withOpaque ← IO.ofExcept (stock (original ++ opaqueTail))
  let _ ← IO.ofExcept (check withOpaque (caller ++ opaqueTail) provider)
  refuse withOpaque (caller ++ " while (false) { 2; }") provider "emitted syntax differs from original opaque unit"
  refuse state (caller.replace "initialize();" "(initialize = factory, initialize());") provider
    "assignment to imported binding initialize"
