import EsmSplit.ESTree.InitializerModules

open ESTree

private def helper : String := "initializePlusPromoIcon"
private def iconsRequest : String := "./editor/packages/excalidraw/components/icons.mjs"

private def plusPromoIcon : TopLevel → Bool
  | { item := .statement (.declaration (.variable { kind := .var, declarations := #[
      { id := .identifier id, init := some (.call (.identifier factory) #[_, .expr (.identifier props)] false), .. }] })), .. } =>
    id.name == "ry" && factory.name == "createIcon" && factory.binding == some .imported &&
      props.name == "tablerIconProps" && props.binding == some .imported
  | _ => false

def main (args : List String) : IO Unit := do
  let [editor, icons, caller, provider] := args |
    throw (IO.userError "usage: icon_initializer_source_runner STOCK_EDITOR STOCK_ICONS CANDIDATE_EDITOR CANDIDATE_ICONS")
  let editorText ← IO.FS.readFile editor
  let iconsText ← IO.FS.readFile icons
  let stock ← IO.ofExcept (NativeJs.resolveSource editorText)
  let #[site] := (Array.range stock.program.body.size).filter (fun i => plusPromoIcon stock.program.body[i]!) |
    throw (IO.userError "expected one stock PlusPromoIcon declaration")
  let (callerModule, providerModule) ← IO.ofExcept
    (InitializerSource.renderModules editorText iconsText iconsRequest helper stock site)
  IO.ofExcept do
    InitializerSource.checkModules editorText providerModule iconsRequest helper site stock
      (← NativeJs.resolveSource iconsText) (← NativeJs.resolveSource callerModule) (← NativeJs.resolveSource providerModule)
  IO.FS.writeFile caller callerModule
  IO.FS.writeFile provider providerModule
