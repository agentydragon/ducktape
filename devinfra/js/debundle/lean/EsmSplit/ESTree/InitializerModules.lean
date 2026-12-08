import EsmSplit.ESTree.InitializerSource
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTreeSource
import NativeJs.Input

namespace ESTree.InitializerSource

private def importsProvider (request : String) : TopLevel → Bool
  | { item := .import_ import_, .. } => import_.source.value == some (.string request)
  | _ => false

private def namedImports (declaration : ImportDeclaration) : Except String (Array (String × String)) :=
  declaration.specifiers.mapM fun
    | .named (.identifier imported) localName => pure (imported.name, localName.name)
    | _ => throw "expected named identifier imports from the provider module"

private def staticRequests (program : Program) : Array LiteralValue :=
  program.body.filterMap fun unit =>
    match unit.item with
    | .import_ declaration => declaration.source.value
    | .exportNamed declaration => declaration.source.bind (·.value)
    | .exportAll declaration => declaration.source.value
    | _ => none

private def slice (source : OutputCheck.Original) (start stop : Nat) : Except String String :=
  if start == stop then pure "" else source.renderSlice ⟨start, stop⟩ (.stmt .empty)

/-- Render the selected, standalone stock declaration and extend an existing named
import of its provider. Only the caller declaration and import clause are replaced.
The linked checker authenticates the destination and captures in the resulting files. -/
def renderModules (callerTextBefore providerTextBefore request helper : String) (stockCaller : NativeJs.ResolvedProgram)
    (siteIndex : Nat) : Except String (String × String) := do
  if callerTextBefore.contains helper || providerTextBefore.contains helper then
    throw "initializer helper name already occurs in a changed module"
  let body := stockCaller.program.body
  let some original := body[siteIndex]? | throw "missing initializer declaration"
  let indices := Array.range body.size
  let #[importIndex] := indices.filter (fun i => importsProvider request body[i]!) |
    throw "expected one existing import of the initializer provider"
  let { item := .import_ import_, span := some importSpan } := body[importIndex]! |
    throw "missing provider import source range"
  let some siteSpan := original.span | throw "missing initializer source range"
  let _ ← namedImports import_
  unless importSpan.stop ≤ siteSpan.start do throw "expected provider import before initializer"
  let source ← OutputCheck.original callerTextBefore []
  let (callerText, providerText) ← InitializerSource.render source original helper
  let [importLead, importRest] := (← slice source importSpan.start importSpan.stop).splitOn "{" |
    throw "expected a named imports clause"
  let callerModule :=
    (← slice source 0 importSpan.start) ++ importLead ++ "{" ++ helper ++ ", " ++ importRest ++
    (← slice source importSpan.stop siteSpan.start) ++ callerText ++
    (← slice source siteSpan.stop (ESTreeSource.ranges callerTextBefore).utf16Length)
  let providerModule := providerTextBefore ++ "\n" ++ providerText ++ "\nexport { " ++ helper ++ " };\n"

  return (callerModule, providerModule)

/-- Compare the actual reread modules with the selected stock declaration and import.
Preserve all static requests and authenticate the added public name and both bodies. -/
def checkModules (callerTextBefore providerModule request helper : String) (siteIndex : Nat)
    (stockCaller stockProvider caller provider : NativeJs.ResolvedProgram) : Except String Unit := do
  let body := stockCaller.program.body
  let #[importIndex] := (Array.range body.size).filter (fun i => importsProvider request body[i]!) |
    throw "expected one existing provider import"
  let .import_ import_ := body[importIndex]!.item | throw "missing provider import"
  let imports ← namedImports import_
  let some original := body[siteIndex]? | throw "missing initializer declaration"
  unless staticRequests caller.program == staticRequests stockCaller.program &&
      staticRequests provider.program == staticRequests stockProvider.program do
    throw "static requests changed"
  unless caller.writtenImports == stockCaller.writtenImports && provider.writtenImports == stockProvider.writtenImports do
    throw "writes to imported bindings changed"
  unless caller.program.body.size == body.size && provider.program.body.size == stockProvider.program.body.size + 2 do
    throw "unexpected top-level units"
  let .import_ checkedImport := caller.program.body[importIndex]!.item |
    throw "the provider import moved"
  unless checkedImport.source.value == import_.source.value &&
      (← namedImports checkedImport) == #[(helper, helper)] ++ imports do
    throw "the provider import did not preserve its original bindings"
  let .exportNamed { declaration := none, specifiers := #[
      { local_ := .identifier localName, exported := .identifier exported }], source := none, .. } :=
      provider.program.body[stockProvider.program.body.size + 1]!.item |
    throw "expected one added provider export"
  unless localName.name == helper && exported.name == helper do throw "the added provider export differs"
  InitializerSource.check callerTextBefore original caller.program.body[siteIndex]!
    provider.program.body[stockProvider.program.body.size]! providerModule helper

end ESTree.InitializerSource
