module

import Operations.InitializerOutput
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.StateMatch
import NativeJs.Input


open EsmSplit.Approaches.Operations
open InitializerOutput (ReadbackContext)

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

private def check (prior : ReadbackContext) (call make : String) (site : FileUnitOrdinal := 2)
    (helper := "initialize") : Except String (InitializerOutput.CheckedOutput prior) := do
  let call ← NativeJs.resolveSource call
  let make ← NativeJs.resolveSource make
  InitializerOutput.check prior "entry.mjs" "factory.mjs" site helper call make

private def refuse (prior : ReadbackContext) (call make message : String) (site : FileUnitOrdinal := 2)
    (helper := "initialize") : IO Unit := do
  let .error actual := check prior call make site helper | throw (IO.userError s!"accepted invalid initializer: {message}")
  unless actual.contains message do throw (IO.userError s!"expected '{message}', got '{actual}'")

private def oneExtraction : IO Unit := do
  let state ← IO.ofExcept stock
  let prior := ReadbackContext.ofGraph state
  let result ← IO.ofExcept (check prior caller provider)
  unless result.helperId.toNat == 1 do throw (IO.userError "did not reuse the original local export ordinal")
  let some module := result.next.installed.find "entry.mjs" | throw (IO.userError "lost the entry module")
  unless module.body.map Prod.fst == [2] do throw (IO.userError "renumbered the original declaration")
  refuse prior caller (provider.replace "42" "43") "emitted syntax differs from original var declaration 0"
  refuse prior caller (provider ++ " globalThis.extra = true;") "exactly one additional executable unit"
  refuse prior (caller.replace "factory, result }" "factory, result, initialize }") provider "changed caller exports"
  refuse prior caller (provider ++ " export { factory as extra };") "unchanged existing exports"
  refuse prior caller ("import './foreign.mjs'; " ++ provider) "changed provider imports"
  refuse prior (caller.replace "factory, initialize" "otherFactory as factory, initialize") provider
    "unchanged existing requests"
  -- Keep the function's explicit name while changing its binding and import.
  let named := "function fixed() { return 42; }"
  let explicit ← IO.ofExcept (stock (original.replace "() => 42" named))
  let renamed ← IO.ofExcept ((explicit.apply (.rename ⟨"factory.mjs", "factory", "make"⟩) []).mapError (·.reason))
  let namedCaller := (caller.replace "factory, initialize" "make, initialize").replace "factory, result" "make as factory, result"
  let namedProvider := (provider.replace "() => 42" named).replace "factory" "make"
  let _ ← IO.ofExcept (check (ReadbackContext.ofGraph renamed) namedCaller namedProvider)

  let templateSite := " var tagged = factory`raw`;"
  let templated ← IO.ofExcept (stock (original ++ templateSite))
  let templateResult ← IO.ofExcept (check (ReadbackContext.ofGraph templated) (caller ++ templateSite) provider)
  unless (templateResult.next.installed.find CoreJS.templateProviderName).isSome do
    throw (IO.userError "lost the stock template registry")
  unless (templateResult.next.physical.find CoreJS.templateProviderName).isNone do
    throw (IO.userError "included the synthetic registry in the emitted modules")

  let opaqueTail := " while (false) { 1; }"
  let opaqueState ← IO.ofExcept (stock (original ++ opaqueTail))
  let withOpaque := ReadbackContext.ofGraph opaqueState
  let _ ← IO.ofExcept (check withOpaque (caller ++ opaqueTail) provider)
  refuse withOpaque (caller ++ " while (false) { 2; }") provider "emitted syntax differs from original opaque unit"
  refuse prior (caller.replace "initialize();" "(initialize = factory, initialize());") provider
    "assignment to imported binding initialize"

private def twoExtractions (shouldThrow : Bool) : IO Unit := do
  let body := if shouldThrow then "{ throw 'first'; }" else "42"
  let input := original.replace "42" body ++ " var second = factory(); export { second };"
  let state ← IO.ofExcept (stock input)
  let prior := ReadbackContext.ofGraph state
  let firstCaller := caller.replace "export { factory, result };"
    "var second = factory(); export { factory, result, second };"
  let firstProvider := provider.replace "42" body
  let first ← IO.ofExcept (check prior firstCaller firstProvider)
  let secondCaller := (firstCaller.replace "factory, initialize" "factory, initialize, initializeSecond")
    |>.replace "var second = factory();" "var second = initializeSecond();"
  let secondProvider := firstProvider ++ " export const initializeSecond = () => factory();"
  let second ← IO.ofExcept (check first.next secondCaller secondProvider 4 "initializeSecond")
  unless first.helperId.toNat == 1 && second.helperId.toNat == 3 do
    throw (IO.userError "the two helpers must occupy distinct reserved ordinals")
  let some entry := second.next.physical.find "entry.mjs" | throw (IO.userError "lost the entry module")
  let some factory := second.next.physical.find "factory.mjs" | throw (IO.userError "lost the factory module")
  unless entry.body.map Prod.fst == [2, 4] && factory.body.map Prod.fst == [0, 1, 3] do
    throw (IO.userError "the second extraction changed earlier unit identities")
  if shouldThrow then
    let .throw a before := CoreJS.runProgram CoreJS.World.probe [] 64 prior.installed |
      throw (IO.userError "the original initializer did not throw")
    let .throw b after := CoreJS.runProgram CoreJS.World.probe [] 80 second.next.installed |
      throw (IO.userError "the first extracted initializer did not throw")
    let projected := (after.put (second.helperId.toNat + 1) #[] #[]).put (first.helperId.toNat + 1) #[] #[]
    unless a == .str "first" && a == b && after.region == 3 && (CoreJS.StateMatch.probe before projected).isSome do
      throw (IO.userError "the second extraction changed the first throw or its state")
  else
    refuse first.next secondCaller (secondProvider.replace "initialize = () => factory()" "initialize = () => 0")
      "emitted syntax differs from original closure unit 1" 4 "initializeSecond"
    refuse first.next (secondCaller.replace "var result = initialize();" "var result = factory();") secondProvider
      "emitted syntax differs from original var declaration 2" 4 "initializeSecond"
    refuse first.next (secondCaller.replace ", initialize, " ", other as initialize, ") secondProvider
      "unchanged existing requests" 4 "initializeSecond"

public def main : IO Unit := do
  oneExtraction
  twoExtractions false
  twoExtractions true
