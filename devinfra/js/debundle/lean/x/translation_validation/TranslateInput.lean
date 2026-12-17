module

public import EsmSplit.ESTreeUnits
public import EsmSplit.Lower
public import Std.Data.HashMap

@[expose] public section

open ESTree

namespace TranslateInput

/-- A module's ordered imports, including imports for side effects. -/
structure Import where
  source : String
  specs : Array (String × String)
  deriving Inhabited

structure Module where
  units : Array Stmt := #[]
  imports : Array Import := #[]
  exports : Array (String × String) := #[]
  deriving Inhabited

structure Bundle where
  units : Array Stmt
  imports : Std.HashMap String (String × String)
  exports : Array (String × String)

def stringName (l : Literal) : Except String String := do
  let some key := l.key | throw "expected a string literal in import or export"
  let some text := key.dropPrefix? "s:" | throw "expected a string literal in import or export"
  return text.toString

def specName : ModuleExportName → Except String String
  | .identifier id => pure id.name
  | .string l => stringName l

def importSpec : ImportSpecifier → Except String (String × String)
  | .default l => pure (l.name, "default")
  | .namespace l => pure (l.name, "*")
  | .named imported l => return (l.name, ← specName imported)

/-- Translation certificates number executable body units. Import declarations and export lists supply
linkage, while inline named exports also contribute a body unit for each declaration. -/
def readModule (program : Program) : Except String Module := do
  let nodes ← ESTreeUnits.nodes program
  let mut result : Module := {}
  for node in nodes do
    match node.item with
    | .import_ d =>
      let source ← stringName d.source
      let specs ← d.specifiers.mapM importSpec
      result := { result with imports := result.imports.push { source, specs } }
    | .exportNamed d =>
      if d.source.isSome then
        throw "unsupported ExportNamedDeclaration with a source"
      match d.declaration with
      | none =>
        let exps ←
          d.specifiers.mapM fun sp => do
              return (← specName sp.exported, ← specName sp.local_)
        result := { result with exports := result.exports ++ exps }
      | some decl =>
        let names := Lower.declarationDefs decl
        result :=
          { result with
            units := result.units.push (.declaration decl)
            exports := names.foldl (fun acc name => acc.push (name, name)) result.exports }
    | .exportDefault _ =>
      throw "unsupported ExportDefaultDeclaration"
    | .exportAll _ =>
      throw "unsupported ExportAllDeclaration with a source"
    | .statement s =>
      result := { result with units := result.units.push s }
  return result

def bundle (program : Program) : Except String Bundle := do
  let m ← readModule program
  let imports :=
    m.imports.foldl
      (fun acc d =>
        d.specs.foldl (fun acc (localName, imported) => acc.insert localName (d.source, imported))
          acc)
      ({} : Std.HashMap String (String × String))
  return { units := m.units, imports, exports := m.exports }

end TranslateInput

end
