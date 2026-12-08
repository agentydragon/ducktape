import EsmSplit.ESTree.InitializerSource
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTreeSource
import NativeJs.Input

open ESTree

private def helper : String := "initializePlusPromoIcon"
private def iconsRequest : String := "./editor/packages/excalidraw/components/icons.mjs"

private def plusPromoIcon : TopLevel → Bool
  | { item := .statement (.declaration (.variable { kind := .var, declarations := #[
      { id := .identifier id, init := some (.call (.identifier factory) #[_, .expr (.identifier props)] false), .. }] })), .. } =>
    id.name == "ry" && factory.name == "createIcon" && factory.binding == some .imported &&
      props.name == "tablerIconProps" && props.binding == some .imported
  | _ => false

private def isIconsImport : TopLevel → Bool
  | { item := .import_ import_, .. } => import_.source.value == some (.string iconsRequest)
  | _ => false

private def namedImports (declaration : ImportDeclaration) : Except String (Array (String × String)) :=
  declaration.specifiers.mapM fun
    | .named (.identifier imported) localName => pure (imported.name, localName.name)
    | _ => throw "expected named identifier imports from the stock icons module"

private def staticRequests (program : Program) : Array LiteralValue :=
  program.body.filterMap fun unit =>
    match unit.item with
    | .import_ declaration => declaration.source.value
    | .exportNamed declaration => declaration.source.bind (·.value)
    | .exportAll declaration => declaration.source.value
    | _ => none

private def slice (source : OutputCheck.Original) (start stop : Nat) : Except String String :=
  if start == stop then pure "" else source.renderSlice ⟨start, stop⟩ (.stmt .empty)

private def candidate (editorText iconsText : String) : Except String (String × String) := do
  if editorText.contains helper || iconsText.contains helper then
    throw "initializer helper name is already present"
  let editor ← NativeJs.resolveSource editorText
  let icons ← NativeJs.resolveSource iconsText
  let body := editor.program.body
  let indices := Array.range body.size
  let #[iconIndex] := indices.filter (fun i => plusPromoIcon body[i]!) |
    throw "expected the stock PlusPromoIcon declaration"
  let #[importIndex] := indices.filter (fun i => isIconsImport body[i]!) |
    throw "expected the existing icons import"
  let { item := .import_ import_, span := some importSpan } := body[importIndex]! |
    throw "missing icons import source range"
  let original := body[iconIndex]!
  let some iconSpan := original.span | throw "missing PlusPromoIcon source range"
  let imports ← namedImports import_
  unless imports.contains ("createIcon", "createIcon") && imports.contains ("tablerIconProps", "tablerIconProps") do
    throw "PlusPromoIcon does not link to the stock icons module"

  let source ← OutputCheck.original editorText []
  let (callerText, providerText) ← InitializerSource.render source original helper
  let [importLead, importRest] := (← slice source importSpan.start importSpan.stop).splitOn "{" |
    throw "expected a named imports clause"
  let callerModule :=
    (← slice source 0 importSpan.start) ++ importLead ++ "{" ++ helper ++ ", " ++ importRest ++
    (← slice source importSpan.stop iconSpan.start) ++ callerText ++
    (← slice source iconSpan.stop (ESTreeSource.ranges editorText).utf16Length)
  let providerModule := iconsText ++ "\n" ++ providerText ++ "\nexport { " ++ helper ++ " };\n"

  let caller ← NativeJs.resolveSource callerModule
  let provider ← NativeJs.resolveSource providerModule
  unless staticRequests caller.program == staticRequests editor.program &&
      staticRequests provider.program == staticRequests icons.program do
    throw "static requests changed"
  unless caller.writtenImports == editor.writtenImports && provider.writtenImports == icons.writtenImports do
    throw "writes to imported bindings changed"
  unless caller.program.body.size == body.size && provider.program.body.size == icons.program.body.size + 2 do
    throw "unexpected top-level units"
  let .import_ checkedImport := caller.program.body[importIndex]!.item |
    throw "the icons import moved"
  unless checkedImport.source.value == import_.source.value &&
      (← namedImports checkedImport) == #[(helper, helper)] ++ imports do
    throw "the icons import did not preserve its original bindings"
  let .exportNamed { declaration := none, specifiers := #[
      { local_ := .identifier localName, exported := .identifier exported }], source := none, .. } :=
      provider.program.body[icons.program.body.size + 1]!.item |
    throw "expected one added icons export"
  unless localName.name == helper && exported.name == helper do throw "the added icons export differs"
  InitializerSource.check editorText original caller.program.body[iconIndex]!
    provider.program.body[icons.program.body.size]! providerModule helper
  return (callerModule, providerModule)

def main (args : List String) : IO Unit := do
  let [editor, icons, caller, provider] := args |
    throw (IO.userError "usage: icon_initializer_source_runner STOCK_EDITOR STOCK_ICONS CANDIDATE_EDITOR CANDIDATE_ICONS")
  let (callerModule, providerModule) ← IO.ofExcept (candidate (← IO.FS.readFile editor) (← IO.FS.readFile icons))
  IO.FS.writeFile caller callerModule
  IO.FS.writeFile provider providerModule
