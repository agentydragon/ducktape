module

public import EsmSplit.CoreJS.Syntax
public import EsmSplit.ESTree.Syntax

@[expose] public section

/-! Binding names and module requests read from the typed ESTree. -/

namespace CoreJS.ESTreeName

/-- A source identifier. Generated bindings start with a colon, which cannot begin an ECMAScript identifier. -/
def identifier (id : ESTree.Identifier) : Except String Name := do
  if id.name.startsWith ":" then
    throw "invalid identifier name"
  return id.name

/-- Module requests and quoted export names carry their strings in ESTree's value field.
Synthesized glue supplies this syntax directly. -/
def stringLiteral (l : ESTree.Literal) : Except String String := do
  unless l.bigint.isNone && l.regex.isNone do
    throw "expected a string literal"
  let some (.string value) := l.value | throw "expected a string literal"
  if let some key := l.key then
    unless key == "s:" ++ value do
      throw "string literal differs from its annotation"
  return value

/-- The public side of a named import or export can be an identifier or a quoted name. -/
def moduleExportName : ESTree.ModuleExportName → Except String Name
  | .identifier id => identifier id
  | .string l => stringLiteral l

/-- The public and local names of `export { local as public }`. -/
def exportSpecifier (sp : ESTree.ExportSpecifier) : Except String (Name × Name) := do
  let .identifier l := sp.local_ | throw "expected an identifier"
  return (← moduleExportName sp.exported, ← identifier l)

end CoreJS.ESTreeName

end
