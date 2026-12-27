module

public import ESTree.Syntax

@[expose] public section

namespace ESTree

/-- An imported module binding, with distinct names for its source export and local binding. -/
structure ImportBinding where
  imported : String
  localName : String
  deriving DecidableEq, Repr

/-- An exported module binding, with distinct public and local names. -/
structure ExportBinding where
  publicName : String
  localName : String
  deriving DecidableEq, Repr

/-- Module requests and quoted export names carry their strings in ESTree's value field.
Synthesized glue supplies this syntax directly. -/
def Literal.moduleString (l : Literal) : Except String String := do
  unless l.bigint.isNone && l.regex.isNone do
    throw "expected a string literal"
  let some (.string value) := l.value | throw "expected a string literal"
  if let some key := l.key then
    unless key == .string value do
      throw "string literal differs from its annotation"
  return value

def Expr.isImportMeta : Expr → Bool
  | .metaProperty { name := "import", .. } { name := "meta", .. } => true
  | _ => false

/-- The path loaded by `import.meta.require("/<path>")`. -/
def Expr.absoluteRequire? : Expr → Option String
  | .call (.member { object := receiver, property := .identifier p, optional := false }) #[.expr (.literal l)] false => do
    guard (receiver.isImportMeta && p.name == "require")
    let path ← l.moduleString.toOption
    guard (path.startsWith "/")
    return path
  | _ => none

end ESTree

end
