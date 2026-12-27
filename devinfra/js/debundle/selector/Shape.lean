module

public import ESTree.Syntax
public import Selector.Alpha

@[expose] public section

namespace Selector.Match

inductive Category where
  | expression | statement | pattern | property | classMember | declarator | other
  deriving Repr, BEq, Hashable, Inhabited

inductive ListField where
  | declarations | elements | properties | params | body | consequent | cases
  | block | finalizer | arguments | expressions | quasis
  deriving BEq, Hashable

inductive OptionField where
  | id | superClass | value | init | test | argument | label | alternate
  | handler | finalizer | update | param | options
  deriving BEq, Hashable

/-- The invariant part of a projected node, shared by subjects, patterns and
posting lists. Children belong to the generic alignment, never to this key. -/
inductive Shape where
  | list (field : ListField)
  | option (field : OptionField) (present : Bool)
  | statementWindow
  | elision | arrayPattern | objectPattern | restElement | assignmentPattern | memberTarget
  | patternProperty | restProperty | privateName (name : String) | computedKey
  | member (optional : Bool) | spreadElement
  | property (kind : ESTree.PropertyKind) (method : Bool) | spreadProperty
  | functionBody (async generator : Bool) | arrow (async : Bool)
  | functionExpr | functionDecl | classExpr | classDecl | classBody
  | constructor | method (kind : ESTree.MethodKind) (static : Bool)
  | classProp (static : Bool) | staticBlock
  | declarator | variable (kind : ESTree.VariableKind)
  | switchCase | block | expressionStmt (directive : Option String)
  | empty | debugger | return_ | labeled | break_ | continue_ | if_ | switch
  | throw | try_ | while_ | doWhile | for_ | forIn | forOf (await : Bool) | catchClause
  | importSpecifier | import_ | exportDecl | exportNamed | exportDefault | exportDefaultDecl | exportAll
  | this_ | super | array | object | template | taggedTemplate | call (optional : Bool) | new
  | unary (op : ESTree.UnaryOperator)
  | update (op : ESTree.UpdateOperator) (prefix_ : Bool)
  | binary (op : ESTree.BinaryOperator)
  | logical (op : ESTree.LogicalOperator)
  | assign (op : ESTree.AssignmentOperator)
  | conditional | sequence | yield (delegate : Bool) | await | chain | importCall | metaProperty
  deriving BEq, Hashable

def Shape.category : Shape → Category
  | .member _ | .spreadElement | .arrow _ | .functionExpr | .classExpr
  | .this_ | .super | .array | .object | .template | .taggedTemplate | .call _ | .new
  | .unary _ | .update .. | .binary _ | .logical _ | .assign _ | .conditional
  | .sequence | .yield _ | .await | .chain | .importCall | .metaProperty => .expression
  | .functionDecl | .classDecl | .variable _ | .block | .expressionStmt _ | .empty
  | .debugger | .return_ | .labeled | .break_ | .continue_ | .if_ | .switch
  | .throw | .try_ | .while_ | .doWhile | .for_ | .forIn | .forOf _ => .statement
  | .arrayPattern | .objectPattern | .restElement | .assignmentPattern | .memberTarget => .pattern
  | .patternProperty | .restProperty | .property .. | .spreadProperty => .property
  | .constructor | .method .. | .classProp _ | .staticBlock => .classMember
  | .declarator => .declarator
  | .list _ | .option .. | .statementWindow | .elision | .privateName _ | .computedKey
  | .functionBody .. | .classBody | .switchCase | .catchClause | .importSpecifier
  | .import_ | .exportDecl | .exportNamed | .exportDefault | .exportDefaultDecl | .exportAll => .other

def Shape.frame : Shape → Option Alpha.FrameKind
  | .functionBody .. | .arrow _ | .constructor => some .function_
  | .functionExpr | .classExpr | .block | .switch | .for_ | .forIn | .forOf _ => some .lexical
  | .catchClause => some .catch_
  | _ => none

/-- Stop a surrounding var declaration from hoisting bindings out of a
nested function or class expression. -/
def Shape.inVar (shape : Shape) (outer : Bool) : Bool :=
  match shape with
  | .variable kind => kind == .var
  | .functionBody .. | .arrow _ | .constructor | .functionExpr | .classExpr => false
  | _ => outer

end Selector.Match

end
