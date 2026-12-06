import EsmSplit.ESTreeUnits
import EsmSplit.Lower

/-!
# Source-unit index for selector resolution

Use the same `ESTreeUnits.nodes` split as Operations. Preserve each unit's
original top-level statement index as well as its ordinal: multi-statement
selector windows use the former, while ownership uses the latter.
-/

namespace Selector.Source

structure SourceUnit where
  statement : Nat
  declared : List String
  deriving Repr, BEq, Inhabited

structure Index where
  units : Array SourceUnit
  /-- A top-level binding may have multiple declarations, in source order. -/
  declarations : Std.HashMap String (Array Nat)
  /-- Import locals also shadow names that otherwise denote JS globals. -/
  shadowed : Std.HashSet String
  deriving Inhabited

private def importName : ESTree.ImportSpecifier → String
  | .default id | .namespace id => id.name
  | .named _ id => id.name

/-- Index the parsed chunk once, without rewriting its AST or reparsing it. -/
def index (program : ESTree.Program) : Except String Index := do
  unless program.sourceType == .module do throw "selector input is not a module"
  let mut units : Array SourceUnit := #[]
  let mut declarations : Std.HashMap String (Array Nat) := {}
  let mut shadowed : Std.HashSet String := {}
  for (statement, statementIndex) in program.body.zipIdx do
    if let .import_ declaration := statement.item then
      for specifier in declaration.specifiers do
        shadowed := shadowed.insert (importName specifier)
    let pieces ← ESTreeUnits.nodes { program with body := #[statement] }
    for piece in pieces do
      let names := Lower.topDefs piece.item
      let ordinal := units.size
      units := units.push { statement := statementIndex, declared := names }
      for name in names do
        shadowed := shadowed.insert name
        declarations := declarations.insert name ((declarations.getD name #[]).push ordinal)
  return { units, declarations, shadowed }

end Selector.Source
