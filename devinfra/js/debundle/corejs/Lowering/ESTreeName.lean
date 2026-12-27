module

public import CoreJS.Syntax.Basic
public import ESTree.ModuleRequest

@[expose] public section

/-! Binding names and module requests read from the typed ESTree. -/

namespace CoreJS.ESTreeName

/-- A source identifier. Generated bindings start with a colon, which cannot begin an ECMAScript identifier. -/
def identifier (id : ESTree.Identifier) : Except String Name := do
  if id.name.startsWith ":" then
    throw "invalid identifier name"
  return id.name

def stringLiteral (l : ESTree.Literal) : Except String String := l.moduleString

/-- The public side of a named import or export can be an identifier or a quoted name. -/
def moduleExportName : ESTree.ModuleExportName → Except String Name
  | .identifier id => identifier id
  | .string l => stringLiteral l

/-- The public and local names of `export { local as public }`. -/
def exportSpecifier (sp : ESTree.ExportSpecifier) : Except String ESTree.ExportBinding := do
  let .identifier l := sp.local_ | throw "expected an identifier"
  return { publicName := ← moduleExportName sp.exported, localName := ← identifier l }

end CoreJS.ESTreeName

end
