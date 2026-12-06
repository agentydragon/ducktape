import OrderedPlan.CoreJS.Declaration.Group
import EsmSplit.CoreJS.FromESTree

/-! Read declaration groups directly from an annotated ESTree module, before splitting.
The executable comparison checks that compiling those groups gives the statements of the checker. -/

namespace CoreJS.DeclarationInput

private def declKind : ESTree.VariableKind → Except String DeclKind
  | .var => return .var
  | .let_ => return .let_
  | .const => return .const
  | kind => throw s!"unsupported declaration {kind.toString}"

private def optionalInit : Option ESTree.Expr → Except String (Option Expr)
  | none => pure none
  | some e => some <$> FromESTree.expr e

private def decodeInit : (kind : DeclKind) → Option ESTree.Expr → Except String kind.Initializer
  | .var, e => optionalInit e
  | .let_, e => optionalInit e
  | .const, none => throw "const declaration needs an initializer"
  | .const, some e => FromESTree.expr e

private def declarator (kind : DeclKind) (d : ESTree.VariableDeclarator) : Except String (Declarator kind) := do
  let .identifier id := d.id | throw "expected an identifier"
  let name ← FromESTree.moduleBinding id
  let init ← decodeInit kind d.init
  return { name, init }

private def group (item : ESTree.ModuleItem) : Except String DeclarationGroup := do
  let (declaration, exported) ←
    match item with
    | .exportNamed e =>
      if e.source.isSome then
        throw "re-export from another module"
      unless e.specifiers.isEmpty do
        throw "expected an inline declaration export"
      match e.declaration with
      | some (.variable d) => pure (d, true)
      | some d => throw s!"expected a variable declaration, got {(ESTree.Node.ofDeclaration d).type}"
      | none => throw "expected a variable declaration, got null"
    | .statement (.declaration (.variable d)) => pure (d, false)
    | item => throw s!"expected a variable declaration, got {(ESTree.Node.ofModuleItem item).type}"
  let kind ← declKind declaration.kind
  let first :: rest := declaration.declarations.toList | throw "expected at least one declarator"
  let first ← declarator kind first
  let rest ← rest.mapM (declarator kind)
  return { kind, first, rest, exported }

/-- Accept modules made of ordinary declaration statements, including inline named exports. -/
def decode (program : ESTree.Program) : Except String (List DeclarationGroup) := do
  unless program.sourceType == .module do
    throw "expected an ESTree module Program"
  program.body.toList.zipIdx.mapM fun (statement, i) =>
      (group statement.item).mapError fun why => s!"statement {i}: {why}"

private inductive InitializerExpr where
  | undef
  | null
  | bool (b : Bool)
  | num (n : Float)
  | str (s : JSString)
  | var (x : Name)
  | not (arg : InitializerExpr)
  | negNum (n : Float)
  deriving DecidableEq

private def InitializerExpr.toExpr : InitializerExpr → Expr
  | .undef => .undef
  | .null => .null
  | .bool b => .bool b
  | .num n => .num n
  | .str s => .str s
  | .var x => .var x
  | .not arg => .unary .not arg.toExpr
  | .negNum n => .unary .neg (.num n)

private def initializerExpr : (e : Expr) → Option { p : InitializerExpr // p.toExpr = e }
  | .undef => some ⟨.undef, rfl⟩
  | .null => some ⟨.null, rfl⟩
  | .bool b => some ⟨.bool b, rfl⟩
  | .num n => some ⟨.num n, rfl⟩
  | .str s => some ⟨.str s, rfl⟩
  | .var x => some ⟨.var x, rfl⟩
  | .unary .not arg =>
    (initializerExpr arg).map fun ⟨p, h⟩ => ⟨.not p, congrArg (Expr.unary .not) h⟩
  | .unary .neg (.num n) => some ⟨.negNum n, rfl⟩
  | _ => none

private inductive Declaration where
  | varDecl (x : Name)
  | decl (kind : DeclKind) (x : Name) (init : InitializerExpr)
  deriving DecidableEq

private def Declaration.toStmt : Declaration → Stmt
  | .varDecl x => .varDecl x
  | .decl kind x init => .decl kind x init.toExpr

private def declaration : (s : Stmt) → Option { d : Declaration // d.toStmt = s }
  | .varDecl x => some ⟨.varDecl x, rfl⟩
  | .decl kind x init =>
    (initializerExpr init).map fun ⟨v, h⟩ => ⟨.decl kind x v, congrArg (Stmt.decl kind x) h⟩
  | _ => none

def stmtMatches (expected actual : Stmt) : Bool :=
  match declaration expected, declaration actual with
  | some e, some a => decide (e.val = a.val)
  | _, _ => false

theorem stmtMatches_sound {expected actual : Stmt} (h : stmtMatches expected actual = true) :
    expected = actual := by
  unfold stmtMatches at h
  split at h
  next e a _ _ =>
    exact
      e.property.symm.trans ((congrArg Declaration.toStmt (of_decide_eq_true h)).trans a.property)
  next => contradiction

private def stmtsMatch : List Stmt → List Stmt → Bool
  | [], [] => true
  | e :: es, a :: as => stmtMatches e a && stmtsMatch es as
  | _, _ => false

private theorem stmtsMatch_sound {expected actual : List Stmt}
    (h : stmtsMatch expected actual = true) : expected = actual := by
  induction expected generalizing actual with
  | nil =>
    cases actual with
    | nil => rfl
    | cons => simp [stmtsMatch] at h
  | cons e es ih =>
    cases actual with
    | nil => simp [stmtsMatch] at h
    | cons a rest =>
      simp only [stmtsMatch, Bool.and_eq_true] at h
      rw [stmtMatches_sound h.1, ih h.2]

/-- Check the complete statements in their source order. Group compilation assigns dense identities from zero. -/
def matchesStatements (groups : List DeclarationGroup) (actual : List Stmt) : Bool :=
  stmtsMatch ((DeclarationGroup.compileGroups 0 groups).map Prod.snd) actual

theorem matches_sound {groups : List DeclarationGroup} {actual : List Stmt}
    (h : matchesStatements groups actual = true) :
    (DeclarationGroup.compileGroups 0 groups).map Prod.snd = actual :=
  stmtsMatch_sound h

end CoreJS.DeclarationInput
