module

public import Std
public import EsmSplit.ESTreeUnits
public import EsmSplit.Lower

@[expose] public section

/-!
# Source-unit index for selector resolution

Use the same `ESTreeUnits.nodes` split as Operations. Preserve each unit's
original top-level statement index as well as its ordinal: multi-statement
selector windows use the former, while ownership uses the latter.
-/

namespace Selector.Source

structure StatementIndex where
  value : Nat
  deriving Repr, BEq, Hashable, Inhabited

def StatementIndex.toNat : StatementIndex → Nat
  | ⟨value⟩ => value

instance (n : Nat) : OfNat StatementIndex n where
  ofNat := ⟨n⟩

structure SourceUnitOrdinal where
  value : Nat
  deriving Repr, BEq, Hashable, Inhabited

def SourceUnitOrdinal.toNat : SourceUnitOrdinal → Nat
  | ⟨value⟩ => value

instance (n : Nat) : OfNat SourceUnitOrdinal n where
  ofNat := ⟨n⟩

structure SourceUnit where
  statement : StatementIndex
  declared : List String
  deriving Repr, BEq, Inhabited

structure Index where
  units : Array SourceUnit
  byStatement : Array (Array ESTree.TopLevel)
  /-- Import local names and the ordinals of their import statements. -/
  imports : Std.HashMap String SourceUnitOrdinal
  /-- A top-level binding may have multiple declarations, in source order. -/
  declarations : Std.HashMap String (Array SourceUnitOrdinal)
  /-- Import locals also shadow names that otherwise denote JS globals. -/
  shadowed : Std.HashSet String
  deriving Inhabited

def importName : ESTree.ImportSpecifier → String
  | .default id | .namespace id => id.name
  | .named _ id => id.name

/-- An anonymous claim moves a whole statement. A control-flow statement
can contain hoisted `var` bindings, but a declaration itself needs a named
selector. Imports and exports are module items, not anonymous statements. -/
def isAnonymousStatement (node : ESTree.TopLevel) : Bool :=
  match node.item with
  | .statement (.declaration _) | .statement (.unknown ..) => false
  | .statement _ => true
  | _ => false

/-- Index the parsed chunk once, without rewriting its AST or reparsing it. -/
def index (program : ESTree.Program) : Except String Index := do
  unless program.sourceType == .module do throw "selector input is not a module"
  let byStatement ← ESTreeUnits.byStatement program
  let mut units : Array SourceUnit := #[]
  let mut imports : Std.HashMap String SourceUnitOrdinal := {}
  let mut declarations : Std.HashMap String (Array SourceUnitOrdinal) := {}
  let mut shadowed : Std.HashSet String := {}
  for (statement, statementIndex) in program.body.zipIdx do
    if let .import_ declaration := statement.item then
      for specifier in declaration.specifiers do
        let name := importName specifier
        shadowed := shadowed.insert name
        if !imports.contains name then
          imports := imports.insert name ⟨units.size⟩
    for piece in byStatement[statementIndex]! do
      let names := Lower.topDefs piece.item
      let ordinal : SourceUnitOrdinal := ⟨units.size⟩
      units := units.push { statement := ⟨statementIndex⟩, declared := names }
      for name in names do
        shadowed := shadowed.insert name
        declarations := declarations.insert name ((declarations.getD name #[]).push ordinal)
  return { units, byStatement, imports, declarations, shadowed }

end Selector.Source

end
