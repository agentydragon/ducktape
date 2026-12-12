module

import EsmSplit.ESTree.Map
import EsmSplit.ESTree.OutputCheck
import NativeJs.Input

public section

open ESTree ESTree.OutputCheck

private def mapIdentifiers (f : Identifier → Identifier) (program : Program) : Program :=
  { program with body := program.body.map fun unit =>
      { unit with item := Id.run <| Map.moduleItem { identifier := f, function := pure, taggedQuasi := pure } unit.item } }

private def checkBinderIdentity : IO Unit := do
  let source := "((value) => ((value) => value)(2))(3); ((value) => value)(5);"
  let planned := (← IO.ofExcept (NativeJs.resolveSource source (identifierSpans := true))).program
  let input ← IO.ofExcept (original source [])
  let renumbered := mapIdentifiers (fun id => { id with binder := id.binder.map (· + 10) }) planned
  discard <| IO.ofExcept (compare input planned renumbered)
  let #[{ item := .statement (.expression (.call (.arrow outer) _ _ _) _), .. },
    { item := .statement (.expression (.call (.arrow other) _ _ _) _), .. }] := planned.body |
    throw (IO.userError "expected two arrow calls")
  let #[.identifier { binder := some outerBinder, .. }] := outer.params |
    throw (IO.userError "expected an outer parameter")
  let .expression (.call (.arrow inner) _ _ _) := outer.body |
    throw (IO.userError "expected the inner call")
  let .expression (.identifier { span := some site, .. }) := inner.body |
    throw (IO.userError "expected a parameter reference")
  let captured := mapIdentifiers (fun id =>
    if id.span == some site then { id with binder := some outerBinder } else id) planned
  let .error "nested binding resolution differs" := compare input planned captured |
    throw (IO.userError "expected refusal of a same-spelling reference to a different binder")
  let #[.identifier { binder := some otherBinder, .. }] := other.params |
    throw (IO.userError "expected a parameter in the second unit")
  let merged := mapIdentifiers (fun id =>
    if id.binder == some otherBinder then { id with binder := some outerBinder } else id) planned
  let .error "nested binding resolution differs" := compare input planned merged |
    throw (IO.userError "expected refusal of one binder shared by separate units")
  return ()

private def checkRereadUnits : IO Unit := do
  let source := "const a = 1; const b = x => x;"
  let emitted := "const a = 1, b = x => x;"
  let planned := (← IO.ofExcept (NativeJs.resolveSource source)).program
  let observed := (← IO.ofExcept (NativeJs.resolveSource emitted)).program
  let input ← IO.ofExcept (original source [])
  let checked ← IO.ofExcept (compare input planned observed)
  let #[first, second] := checked.body | throw (IO.userError "expected two declaration units")
  unless checked.sourceText == some emitted && first.span.isSome && first.span == second.span do
    throw (IO.userError "lost the physical statement range or reread text")
  let .error "missing reread source text" := compare input planned { observed with sourceText := none } |
    throw (IO.userError "accepted a reread without physical text")
  let .error "module header differs" := compare input planned { observed with hashbang := some "#!other" } |
    throw (IO.userError "accepted a different hashbang")
  return ()

def main : IO Unit := do
  -- The prefix exercises UTF-16 offsets, and moving a callable's offset preserves its text.
  let source := "/* 😀 */ export function f() { return 7; }"
  let planned := (← IO.ofExcept (NativeJs.resolveSource source)).program
  let input ← IO.ofExcept (original source [])
  let shifted := (← IO.ofExcept (NativeJs.resolveSource ("\n" ++ source))).program
  discard <| IO.ofExcept (compare input planned shifted)
  -- This edit changes Function.prototype.toString() without changing syntax.
  let edited := (← IO.ofExcept (NativeJs.resolveSource (source.replace "return 7" "return  7"))).program
  let .error "callable source text differs" := compare input planned edited |
    throw (IO.userError "expected refusal of changed callable text")
  checkBinderIdentity
  checkRereadUnits

end
