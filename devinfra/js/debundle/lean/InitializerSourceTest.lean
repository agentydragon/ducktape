module

import EsmSplit.ESTree.InitializerSource
import NativeJs.Input

public section

open ESTree.InitializerSource

private def units (source : String) : Except String (Array ESTree.TopLevel) := do
  ESTreeUnits.nodes (← NativeJs.resolveSource source).program

private def exercise : Except String Unit := do
  let source := "/* 😀 */ var a = 1, item /* = */ = make((x) => /* exact */ x, 2), b = 3;"
  let #[_, original, _] ← units source | throw "expected three declarators"
  let (callerText, providerText) ← render (← ESTree.OutputCheck.original source []) original "makeItem"
  for invalid in ["default", "item", "call(); extra"] do
    if (render (← ESTree.OutputCheck.original source []) original invalid).isOk then
      throw s!"accepted invalid helper name {invalid}"
  let callerModule := "import {makeItem} from './owner.mjs'; " ++ callerText
  let #[_, caller] ← units callerModule | throw "expected import and caller"
  let verify (caller : ESTree.TopLevel) (providerText : String) := do
    let #[provider] ← units providerText | throw "expected one provider"
    check source original caller provider providerText "makeItem"
  verify caller providerText
  for edited in [providerText.replace "exact" "changed", providerText.replace "x, 2" "x, 3",
      providerText.replace "() =>" "async () =>", providerText.replace "() =>" "(arg) =>"] do
    if (verify caller edited).isOk then throw s!"accepted changed initializer: {edited}"
  for edited in [callerModule.replace "makeItem();" "makeItem(1);", callerModule.replace "var item" "let item",
      callerModule.replace "var item" "var other"] do
    let #[_, wrong] ← units edited | throw "expected import and caller"
    if (verify wrong providerText).isOk then throw s!"accepted changed caller: {edited}"
  let #[unbound] ← units callerText | throw "expected one caller"
  if (verify unbound providerText).isOk then throw "accepted a global instead of the imported helper"
  let #[anon] ← units "const named = () => 1;" | throw "expected one anonymous function initializer"
  if (render (← ESTree.OutputCheck.original "const named = () => 1;" []) anon "helper").isOk then
    throw "factored a function whose inferred name comes from its declaration"

def main : IO Unit := IO.ofExcept exercise

end
