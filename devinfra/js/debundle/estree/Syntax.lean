module

public import Lean.Data.Json
public import Std.Data.TreeMap

@[expose] public section

/-!
# The annotated ESTree, as Lean data

`estree/acorn/scope_metadata.mjs` (`annotateProgram`) writes acorn's ESTree for one module with scope annotations;
`Decode.lean` reads it into these types once, at the input boundary, and `Encode.lean` writes them back. The types
cover every node acorn emits for a module. A node type outside them decodes to `Expr.unknown` or `Stmt.unknown`, which
keeps its type name, its span and the identifiers below it, so a consumer can refuse it or treat every name in it as a
reference.

Where the producer omits a field, the field is optional here:

* `start`/`end` (`Span`) appear only on the module's top-level statements, on their variable declarators and on the
  nodes whose source text a printer copies (functions, classes, methods and accessor or method properties).
* A legacy (unversioned) snapshot gives a `Literal` only its `lit` key. Lean-built glue gives one only its `value`.
* `k`, `b` and `d` (`Identifier.binding`, `.binder`, `.declares`) appear only where eslint-scope resolved the
  identifier, and `opaqueCaptures` only when the dumper ran with `--opaque-captures`.

ESTree's `BlockStatement` around a function body, a `try` block or a `catch` body, and the `ClassBody` around class
members, are folded into their parents as arrays. Constructor names follow the ESTree type names; one that would be a
Lean keyword ends in `_`.
-/

namespace ESTree

/-- A UTF-16 code-unit range in the module's source text. -/
structure Span where
  start : Nat
  stop : Nat
  deriving Repr, BEq, Hashable, Inhabited

/-- Where eslint-scope resolved an identifier (the `k` annotation). -/
inductive Resolution where
  /-- `T`: a binding of the module scope. -/
  | module
  /-- `L`: a binding of any scope nested in the module (function, block, class, catch). -/
  | nested
  /-- `G`: a global, or no binding at all. -/
  | global
  /-- `V`: a binding an `import` declaration creates. -/
  | imported
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

structure Identifier where
  name : String
  binding : Option Resolution := none
  /-- `b`: the dense number of a nested binding, shared by all its references. -/
  binder : Option Nat := none
  /-- `d`: this identifier declares a module-scope binding that an import does not create. -/
  declares : Bool := false
  /-- Collected on demand for source-preserving identifier edits. -/
  span : Option Span := none
  deriving Repr, BEq, Hashable, Inhabited

/-- The `value` field of a `Literal`. A regular expression's value is `null`; a bigint and a non-finite number arrive
as their decimal strings. -/
inductive LiteralValue where
  | null
  | bool (b : Bool)
  | number (n : Lean.JsonNumber)
  | string (s : String)
  deriving Repr, BEq, Hashable, Inhabited

structure RegExp where
  pattern : String
  flags : String
  deriving Repr, BEq, Hashable, Inhabited

/-- The dumper's lossless `lit` annotation. Numbers carry their canonical JS
decimal spelling; `illFormed` keeps code points including isolated surrogates
which JSON's string representation cannot preserve. -/
inductive LiteralKey where
  | null
  | bool (value : Bool)
  | number (decimal : String)
  | bigint (value : Nat)
  | string (text : String)
  | illFormed (points : List Nat)
  | regex (value : RegExp)
  deriving Repr, BEq, Hashable, Inhabited

structure Literal where
  key : Option LiteralKey := none
  raw : Option String := none
  value : Option LiteralValue := none
  regex : Option RegExp := none
  bigint : Option String := none
  /-- Kept only for the specifier of an `import()`, which a move can rewrite inside a callable printed
  verbatim (`OutputCheck.Original.renderSlice`). -/
  span : Option Span := none
  deriving Repr, BEq, Hashable, Inhabited

/-- The text of a string literal: its `lit` key without the `s:` tag, or the value of Lean-built glue. `none` for any
other literal, and for a string that is not well formed (`s16:`). The decoder admits only string literals as module
requests and as quoted import or export names. -/
def Literal.string? (l : Literal) : Option String :=
  match l.key, l.value with
  | some (.string text), _ => some text
  | none, some (.string s) => some s
  | _, _ => none

/-- One quasi of a template literal. A malformed escape is legal in a tagged template and leaves `cooked` empty. -/
structure TemplateElement where
  raw : String
  cooked : Option String
  tail : Bool
  /-- `false` when the cooked text has an isolated surrogate, which a Lean `String` cannot hold. `cooked` then lists
  its code points in hexadecimal, as an `s16:` literal key does. -/
  cookedWellFormed : Bool := true
  rawWellFormed : Bool := true
  deriving Repr, BEq, Hashable, Inhabited

inductive UnaryOperator where
  | minus | plus | not | bitNot | typeof | void | delete
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

inductive UpdateOperator where
  | increment | decrement
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

inductive BinaryOperator where
  | eq | ne | strictEq | strictNe | lt | le | gt | ge | shl | shr | ushr
  | add | sub | mul | div | mod | exp | bitOr | bitXor | bitAnd | in_ | instanceof
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

inductive LogicalOperator where
  | or | and | nullish
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

/-- `=`, or a compound assignment with its binary or logical operator. -/
inductive AssignmentOperator where
  | assign
  | binary (op : BinaryOperator)
  | logical (op : LogicalOperator)
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

def UnaryOperator.toString : UnaryOperator → String
  | .minus => "-" | .plus => "+" | .not => "!" | .bitNot => "~" | .typeof => "typeof" | .void => "void"
  | .delete => "delete"

def BinaryOperator.toString : BinaryOperator → String
  | .eq => "==" | .ne => "!=" | .strictEq => "===" | .strictNe => "!==" | .lt => "<" | .le => "<=" | .gt => ">"
  | .ge => ">=" | .shl => "<<" | .shr => ">>" | .ushr => ">>>" | .add => "+" | .sub => "-" | .mul => "*"
  | .div => "/" | .mod => "%" | .exp => "**" | .bitOr => "|" | .bitXor => "^" | .bitAnd => "&" | .in_ => "in"
  | .instanceof => "instanceof"

def LogicalOperator.toString : LogicalOperator → String
  | .or => "||" | .and => "&&" | .nullish => "??"

def AssignmentOperator.toString : AssignmentOperator → String
  | .assign => "="
  | .binary op => op.toString ++ "="
  | .logical op => op.toString ++ "="

inductive VariableKind where
  | var | let_ | const | using | awaitUsing
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

def VariableKind.toString : VariableKind → String
  | .var => "var" | .let_ => "let" | .const => "const" | .using => "using" | .awaitUsing => "await using"

inductive PropertyKind where
  | init | get | set
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

inductive MethodKind where
  | constructor | method | get | set
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

/-- A callable's identity in the linked decoder: its source unit, its lexical ordinal within the unit, and whether a
recorded replay scripts its body. -/
structure CallableSite where
  unit : Nat
  part : Nat
  scripted : Bool
  /-- The ordinal came from unique source ranges, not traversal fallback. -/
  ranged : Bool := false
  deriving BEq, Hashable

/-- An identifier or a string literal naming an import, an export or an import attribute. -/
inductive ModuleExportName where
  | identifier (id : Identifier)
  | string (lit : Literal)
  deriving Repr, BEq, Hashable, Inhabited

mutual

inductive Expr where
  | identifier (id : Identifier)
  | literal (lit : Literal)
  | this_
  /-- `super`: only the callee of a call or the object of a member access. -/
  | super
  /-- `ArrayExpression`. `none` is a hole. -/
  | array (elements : Array (Option Element))
  | object (members : Array ObjectMember)
  | function_ (f : Function)
  | arrow (f : Function)
  | class_ (c : Class)
  | template (t : TemplateLiteral)
  | taggedTemplate (tag : Expr) (quasi : TemplateLiteral)
  | member (m : MemberExpression)
  | call (callee : Expr) (arguments : Array Element) (optional : Bool)
  | new (callee : Expr) (arguments : Array Element)
  | unary (operator : UnaryOperator) (argument : Expr)
  | update (operator : UpdateOperator) (prefix_ : Bool) (argument : Expr)
  | binary (operator : BinaryOperator) (left right : Expr)
  /-- `#name in right`: a `BinaryExpression` whose left side is a `PrivateIdentifier`. -/
  | privateIn (name : String) (right : Expr)
  | logical (operator : LogicalOperator) (left right : Expr)
  | assign (operator : AssignmentOperator) (left : Pattern) (right : Expr)
  | conditional (test consequent alternate : Expr)
  | sequence (expressions : Array Expr)
  | yield (argument : Option Expr) (delegate : Bool)
  | await (argument : Expr)
  /-- The root of an optional chain `a?.b`. -/
  | chain (expression : Expr)
  /-- `import(source, options)`. -/
  | importCall (source : Expr) (options : Option Expr)
  /-- `import.meta` and `new.target`. -/
  | metaProperty (meta_ property : Identifier)
  /-- A node type outside this model, with every identifier below it in field-name order. -/
  | unknown (type : String) (span : Option Span) (identifiers : Array Identifier)
  deriving BEq, Hashable

/-- A call argument or array element. -/
inductive Element where
  | expr (e : Expr)
  | spread (argument : Expr)
  deriving BEq, Hashable

structure MemberExpression where
  object : Expr
  property : MemberProperty
  optional : Bool
  deriving BEq, Hashable

inductive MemberProperty where
  /-- `o.name` -/
  | identifier (id : Identifier)
  /-- `o.#name` -/
  | privateName (name : String)
  /-- `o[e]` -/
  | computed (e : Expr)
  deriving BEq, Hashable

/-- The key of an object property, a class member or an object pattern property. -/
inductive PropertyKey where
  | identifier (id : Identifier)
  | literal (lit : Literal)
  | privateName (name : String)
  | computed (e : Expr)
  deriving BEq, Hashable

inductive ObjectMember where
  | property (p : Property)
  | spread (argument : Expr)
  deriving BEq, Hashable

/-- A property of an object literal. A method, getter or setter has a `function_` value. -/
structure Property where
  span : Option Span
  key : PropertyKey
  value : Expr
  kind : PropertyKind
  method : Bool
  shorthand : Bool
  deriving BEq, Hashable

structure TemplateLiteral where
  quasis : Array TemplateElement
  expressions : Array Expr
  /-- The binding of the template object of the tagged template whose quasi this is: set by `LinkedInput`'s site
  numbering, never by the dumper. -/
  templateBinding : Option String := none
  deriving BEq, Hashable

/-- What a function, a method and an arrow share. A function body is a block, except an arrow's expression body. -/
structure Function where
  span : Option Span
  id : Option Identifier
  params : Array Pattern
  body : FunctionBody
  generator : Bool
  async : Bool
  /-- The live lexical cells an opaque body closes over, when the dumper was asked for them. -/
  opaqueCaptures : Option (Array String)
  /-- Set by `LinkedInput`'s site numbering, never by the dumper. -/
  site : Option CallableSite := none
  deriving BEq, Hashable

inductive FunctionBody where
  | block (body : Array Stmt)
  | expression (e : Expr)
  deriving BEq, Hashable

structure Class where
  span : Option Span
  id : Option Identifier
  superClass : Option Expr
  body : Array ClassMember
  deriving BEq, Hashable

inductive ClassMember where
  | method (m : MethodDefinition)
  | property (p : PropertyDefinition)
  | staticBlock (body : Array Stmt)
  deriving BEq, Hashable

structure MethodDefinition where
  span : Option Span
  key : PropertyKey
  kind : MethodKind
  static : Bool
  value : Function
  deriving BEq, Hashable

structure PropertyDefinition where
  key : PropertyKey
  value : Option Expr
  static : Bool
  deriving BEq, Hashable

inductive Pattern where
  | identifier (id : Identifier)
  | object (properties : Array PatternProperty)
  /-- `none` is a hole. -/
  | array (elements : Array (Option Pattern))
  /-- `...argument` in an array pattern or a parameter list. -/
  | rest (argument : Pattern)
  /-- `left = right`: a default. -/
  | assign (left : Pattern) (right : Expr)
  /-- A member access as an assignment target. -/
  | member (m : MemberExpression)
  deriving BEq, Hashable

inductive PatternProperty where
  /-- `key: value`, or `key` alone when `shorthand`. -/
  | property (key : PropertyKey) (value : Pattern) (shorthand : Bool)
  | rest (argument : Pattern)
  deriving BEq, Hashable

structure VariableDeclaration where
  kind : VariableKind
  declarations : Array VariableDeclarator
  deriving BEq, Hashable

structure VariableDeclarator where
  span : Option Span
  id : Pattern
  init : Option Expr
  deriving BEq, Hashable

inductive Declaration where
  | variable (d : VariableDeclaration)
  | function_ (f : Function)
  | class_ (c : Class)
  deriving BEq, Hashable

inductive Stmt where
  /-- `directive` is the string of a prologue directive such as `"use strict"`. -/
  | expression (expression : Expr) (directive : Option String)
  | block (body : Array Stmt)
  | empty
  | debugger
  | declaration (d : Declaration)
  | return_ (argument : Option Expr)
  | labeled (label : Identifier) (body : Stmt)
  | break_ (label : Option Identifier)
  | continue_ (label : Option Identifier)
  | if_ (test : Expr) (consequent : Stmt) (alternate : Option Stmt)
  | switch (discriminant : Expr) (cases : Array SwitchCase)
  | throw (argument : Expr)
  | try_ (block : Array Stmt) (handler : Option CatchClause) (finalizer : Option (Array Stmt))
  | while_ (test : Expr) (body : Stmt)
  | doWhile (body : Stmt) (test : Expr)
  | for_ (init : Option ForInit) (test update : Option Expr) (body : Stmt)
  | forIn (left : ForLeft) (right : Expr) (body : Stmt)
  | forOf (await : Bool) (left : ForLeft) (right : Expr) (body : Stmt)
  /-- A node type outside this model, with every identifier below it in field-name order. -/
  | unknown (type : String) (span : Option Span) (identifiers : Array Identifier)
  deriving BEq, Hashable

structure SwitchCase where
  /-- `none` for `default:` -/
  test : Option Expr
  consequent : Array Stmt
  deriving BEq, Hashable

structure CatchClause where
  param : Option Pattern
  body : Array Stmt
  deriving BEq, Hashable

inductive ForInit where
  | variable (d : VariableDeclaration)
  | expr (e : Expr)
  deriving BEq, Hashable

inductive ForLeft where
  | variable (d : VariableDeclaration)
  | pattern (p : Pattern)
  deriving BEq, Hashable

end

instance : Inhabited Expr := ⟨.this_⟩
instance : Inhabited Stmt := ⟨.empty⟩
instance : Inhabited Pattern := ⟨.array #[]⟩
instance : Inhabited Function := ⟨{ span := none, id := none, params := #[], body := .block #[], generator := false, async := false, opaqueCaptures := none }⟩
instance : Inhabited Class := ⟨⟨none, none, none, #[]⟩⟩
instance : Inhabited VariableDeclaration := ⟨⟨.var, #[]⟩⟩
instance : Inhabited Declaration := ⟨.variable default⟩

inductive ImportSpecifier where
  | default (local_ : Identifier)
  | namespace (local_ : Identifier)
  | named (imported : ModuleExportName) (local_ : Identifier)
  deriving BEq, Hashable, Inhabited

structure ImportAttribute where
  key : ModuleExportName
  value : Literal
  deriving BEq, Hashable, Inhabited

structure ImportDeclaration where
  specifiers : Array ImportSpecifier
  source : Literal
  attributes : Array ImportAttribute
  deriving BEq, Hashable, Inhabited

structure ExportSpecifier where
  /-- A string only when the declaration re-exports from `source`. -/
  local_ : ModuleExportName
  exported : ModuleExportName
  deriving BEq, Hashable, Inhabited

/-- `export const x = …`, `export { a as b }` or `export { a } from "m"`. -/
structure ExportNamedDeclaration where
  declaration : Option Declaration
  specifiers : Array ExportSpecifier
  source : Option Literal
  attributes : Array ImportAttribute
  deriving BEq, Hashable, Inhabited

/-- A function or class declaration here may be anonymous. -/
inductive DefaultExport where
  | function_ (f : Function)
  | class_ (c : Class)
  | expression (e : Expr)
  deriving BEq, Hashable, Inhabited

structure ExportAllDeclaration where
  exported : Option ModuleExportName
  source : Literal
  attributes : Array ImportAttribute
  deriving BEq, Hashable, Inhabited

inductive ModuleItem where
  | statement (s : Stmt)
  | import_ (d : ImportDeclaration)
  | exportNamed (d : ExportNamedDeclaration)
  | exportDefault (declaration : DefaultExport)
  | exportAll (d : ExportAllDeclaration)
  deriving BEq, Hashable, Inhabited

/-- A top-level statement with the span the dumper keeps for it. -/
structure TopLevel where
  span : Option Span
  item : ModuleItem
  deriving BEq, Hashable, Inhabited

inductive SourceType where
  | module
  | script
  deriving Repr, BEq, Hashable, DecidableEq, Inhabited

structure Program where
  body : Array TopLevel
  sourceType : SourceType
  /-- The module text the spans index, when the dumper supplied it. -/
  sourceText : Option String := none
  annotationVersion : Option Nat := none
  /-- The `#!` line of an emitted entry module. -/
  hashbang : Option String := none
  deriving BEq, Inhabited

/-- Parsed modules by path. -/
abbrev Files :=
  Std.TreeMap String Program

end ESTree

end
