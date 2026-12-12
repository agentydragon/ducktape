module

public import EsmSplit.ESTree.OutputCheck
public import EsmSplit.ESTreeEmit
public import NativeJs.Lexer

public section

/-! Source realization for a same-site initializer call. The linker must separately
check the provider, captures, schedule, and destination cell before publication. -/

namespace ESTree.InitializerSource

open ESTree

private def readDeclaration (unit : TopLevel) : Except String (VariableKind × Identifier × VariableDeclarator × Expr) := do
  let .statement (.declaration (.variable d)) := unit.item | throw "expected a variable declaration"
  let #[v] := d.declarations | throw "expected one declarator"
  let .identifier id := v.id | throw "expected a binding identifier"
  let some rhs := v.init | throw "expected an initializer"
  unless [.var, .let_, .const].contains d.kind do throw "unsupported variable declaration"
  return (d.kind, id, v, rhs)

private def projection (rhs : Expr) (source : String) : Program :=
  { sourceType := .module, sourceText := some source
    body := #[{ span := none, item := .statement (.expression rhs none) }] }

/-- Authenticate both reread units against the declaration being factored. Dropping
the synthetic arrow for the RHS comparison preserves the existing independent
checks for nested binders and observable source text of original callables.
Import resolution and execution order belong to the linked program check. -/
def check (source : String) (original caller provider : TopLevel) (providerText helper : String) :
    Except String Unit := do
  let (kind, name, _, rhs) ← readDeclaration original
  unless rhs matches .call .. do throw "expected a call initializer"
  let (outKind, outName, _, .call (.identifier callee) #[] false _) ← readDeclaration caller |
    throw "expected a direct zero-argument initializer call"
  unless kind == outKind && name.name == outName.name && callee.name == helper && callee.binding == some .imported do
    throw "initializer destination or imported callee differs"
  let (.const, binding, _, .arrow fn) ← readDeclaration provider | throw "expected a const arrow provider"
  unless binding.name == helper && !fn.async && !fn.generator && fn.params.isEmpty do
    throw "initializer provider differs"
  let .expression body := fn.body | throw "expected an expression-bodied initializer provider"
  discard <| OutputCheck.compare (← OutputCheck.original source []) (projection rhs source) (projection body providerText)

/-- Render the two declarations from a resolved source unit. Taking the original
RHS after the lexed assignment token keeps parentheses, comments, and callable
text even for one declarator of a comma-separated declaration. The module
planner supplies a fresh helper name and owns the import and export lists. -/
def render (source : OutputCheck.Original) (original : TopLevel) (helper : String) : Except String (String × String) := do
  unless EsmSplit.ESTreeEmit.printableBinding helper do throw "invalid initializer helper name"
  let (kind, name, v, rhs) ← readDeclaration original
  if helper == name.name then throw "initializer helper shadows its destination"
  unless rhs matches .call .. do throw "expected a call initializer"
  let some span := v.span | throw "missing declarator source range"
  let text ← source.renderSlice span (.declarator v)
  let (binding, rest) ← NativeJs.scan (.start text) false
  let (equals, _) ← NativeJs.scan rest false
  unless binding.kind == .word name.name && equals.kind == .punct "=" do throw "declarator source differs"
  let value := (String.Pos.Raw.mk equals.byteStop).extract text text.rawEndPos
  return (s!"{kind.toString} {name.name} = {helper}();", s!"const {helper} = () => ({value});")

end ESTree.InitializerSource

end
