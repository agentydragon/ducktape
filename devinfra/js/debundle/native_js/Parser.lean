module

public import ESTree.Syntax

import NativeJS.Lexer

public section

/-! Parse ECMAScript modules directly into the checker’s typed syntax. Source ranges use
the checker’s UTF-16 convention. The lexer also tracks byte positions for diagnostics. -/

namespace NativeJS

open ESTree

private structure Goal where
  inOperator : Bool := true
  returnStmt : Bool := false
  awaitExpr : Bool := true
  yieldExpr : Bool := false
  breakStmt : Bool := false
  continueStmt : Bool := false
  labels : List (String × Bool) := []
  newTarget : Bool := false
  superProperty : Bool := false
  superCall : Bool := false
  forbidArguments : Bool := false

private structure ParseState where
  cursor : Cursor
  /-- Lookahead at the current cursor. A slash token depends on the regexp lexical goal. -/
  cached : Option (Bool × Token × Cursor) := none
  /-- One-token lookahead scanned with the division lexical goal. -/
  cachedNext : Option (Nat × Token × Cursor) := none
  last : Nat := 0
  goal : Goal := {}
  identifierSpans : Bool := false
  constructorOffsets : Option (Array Nat) := none
  allowUninitializedDeclarator : String → Bool := fun _ => false

private abbrev P := ExceptT String (StateM ParseState)

private def peekAt (regexp : Bool) : P (Token × Cursor) := do
  let state ← get
  if let some (oldGoal, token, next) := state.cached then
    if oldGoal == regexp then return (token, next)
  let (token, next) ← scan state.cursor regexp
  modify fun state => { state with cached := some (regexp, token, next) }
  return (token, next)

private def look (regexp := false) : P Token := do
  return (← peekAt regexp).1

private def take (regexp := false) : P Token := do
  let (token, cursor) ← peekAt regexp
  let promoted := match (← get).cachedNext with
    | some (offset, nextToken, nextCursor) =>
      if offset == cursor.byteOffset then some (false, nextToken, nextCursor) else none
    | none => none
  modify fun state => { state with cursor, cached := promoted, cachedNext := none, last := token.span.stop }
  return token

private def tokenName (t : Token) : String :=
  match t.kind with
  | .word w | .punct w => w
  | .privateName w => "#" ++ w
  | .literal l => l.raw.getD "literal"
  | .quasi _ => "template"
  | .eof => "end of input"

private def atToken (t : Token) (s : String) : Bool :=
  match t.kind with
  | .word w => !t.escaped && w == s
  | .punct p => p == s
  | _ => false

private def atText (s : String) : P Bool := do return atToken (← look) s

private def failAt (t : Token) (msg : String) : P α :=
  let excerpt := (tokenName t).take 80
  throw s!"byte {t.byteStart}: {msg} (found {excerpt})"

private def failHere (msg : String) : P α := do failAt (← look) msg

private def eat (s : String) : P Bool := do
  if ← atText s then
    discard take
    return true
  return false

private def need (s : String) : P Unit := do
  unless ← eat s do failHere s!"expected '{s}'"

private def peekNext : P Token := do
  let (_, cursor) ← peekAt false
  if let some (offset, token, _) := (← get).cachedNext then
    if offset == cursor.byteOffset then return token
  let (token, next) ← scan cursor false
  modify fun state => { state with cachedNext := some (cursor.byteOffset, token, next) }
  return token

private def start : P Nat := do return (← look).span.start

private def rangeFrom (beginning : Nat) : P (Option Span) := do
  return some ⟨beginning, (← get).last⟩

private def withGoal (f : Goal → Goal) (action : P α) : P α := do
  let old := (← get).goal
  modify fun s => { s with goal := f old }
  let result ← action
  modify fun s => { s with goal := old }
  return result

private def probe (action : P α) : P (Option α) := do
  let original ← get
  let (outcome, attempted) := action.run.run original
  match outcome with
  | .ok result =>
    set attempted
    return some result
  | .error _ =>
    let cached :=
      if attempted.cursor.byteOffset == original.cursor.byteOffset then attempted.cached else original.cached
    set { original with cached, cachedNext := attempted.cachedNext }
    return none

private def reserved (word : String) : Bool :=
  ["await", "break", "case", "catch", "class", "const", "continue", "debugger",
   "default", "delete", "do", "else", "enum", "export", "extends", "false",
   "finally", "for", "function", "if", "implements", "import", "in", "instanceof",
   "interface", "let", "new", "null", "package", "private", "protected", "public",
   "return", "static", "super", "switch", "this", "throw", "true", "try",
   "typeof", "var", "void", "while", "with", "yield"].contains word

private def identifierAt (t : Token) (name : String) : P Identifier := do
  return { name, span := if (← get).identifierSpans then some t.span else none }

private def identifierName : P Identifier := do
  let t ← take
  match t.kind with
  | .word name => identifierAt t name
  | _ => failAt t "expected identifier name"

private def identifier (binding := false) : P Identifier := do
  let t ← take
  match t.kind with
  | .word name =>
    if reserved name || (binding && (name == "eval" || name == "arguments")) then
      failAt t "reserved identifier in a strict module"
    identifierAt t name
  | _ => failAt t "expected identifier"

private def stringLiteral : P Literal := do
  let t ← take
  match t.kind with
  | .literal l =>
    if l.string?.isSome then return l
    failAt t "expected a well-formed string literal"
  | _ => failAt t "expected a string literal"

private def nameLiteral : P ModuleExportName := do
  match (← look).kind with
  | .literal _ => return .string (← stringLiteral)
  | _ => return .identifier (← identifierName)

private partial def attachment (e : Expr) : Bool :=
  match e with
  | .member m => m.optional || attachment m.object
  | .call f _ optional => optional || attachment f
  | _ => false

private def closeChain (e : Expr) : Expr := if attachment e then .chain e else e

/-- Parsing erases grouping. For a literal import argument, retain just the
token range so rebasing leaves its enclosing parentheses and trivia intact. -/
private partial def withSpecifierSpan (e : Expr) (start : Cursor) : Except String Expr := do
  let .literal l := e | return e
  let (token, next) ← scan start true
  if atToken token "(" then return ← withSpecifierSpan e next
  return .literal { l with span := some token.span }

private def booleanLiteral (value : Bool) : Expr :=
  let spelling := if value then "true" else "false"
  .literal { key := some (.bool value), raw := some spelling, value := some (.bool value) }

private def unaryOp : String → Option UnaryOperator
  | "-" => some .minus | "+" => some .plus | "!" => some .not | "~" => some .bitNot
  | "typeof" => some .typeof | "void" => some .void | "delete" => some .delete
  | _ => none

private inductive Infix where
  | binary (op : BinaryOperator)
  | logical (op : LogicalOperator)

private def infixOp : String → Option (Nat × Infix)
  | "??" => some (4, .logical .nullish)
  | "||" => some (4, .logical .or)
  | "&&" => some (5, .logical .and)
  | "|" => some (6, .binary .bitOr)
  | "^" => some (7, .binary .bitXor)
  | "&" => some (8, .binary .bitAnd)
  | "==" => some (9, .binary .eq)
  | "!=" => some (9, .binary .ne)
  | "===" => some (9, .binary .strictEq)
  | "!==" => some (9, .binary .strictNe)
  | "<" => some (10, .binary .lt)
  | "<=" => some (10, .binary .le)
  | ">" => some (10, .binary .gt)
  | ">=" => some (10, .binary .ge)
  | "in" => some (10, .binary .in_)
  | "instanceof" => some (10, .binary .instanceof)
  | "<<" => some (11, .binary .shl)
  | ">>" => some (11, .binary .shr)
  | ">>>" => some (11, .binary .ushr)
  | "+" => some (12, .binary .add)
  | "-" => some (12, .binary .sub)
  | "*" => some (13, .binary .mul)
  | "/" => some (13, .binary .div)
  | "%" => some (13, .binary .mod)
  | "**" => some (15, .binary .exp)
  | _ => none

private def assignmentOp (s : String) : Option AssignmentOperator := do
  if s == "=" then return .assign
  let op ← s.dropSuffix? "="
  match ← (infixOp op.toString).map Prod.snd with
  | .binary b =>
    if [".", "==", "!=", "===", "!==", "<", ">", "in", "instanceof"].contains op.toString then none
    else some (.binary b)
  | .logical l => some (.logical l)

private def updateOp : String → Option UpdateOperator
  | "++" => some .increment
  | "--" => some .decrement
  | _ => none

private def lexicalText (t : Token) : String :=
  if t.escaped then "" else tokenName t

/-- Punctuation erased by ESTree may rule out a later conversion to a pattern.
Keep the first such diagnostic only along potential assignment-target edges. -/
private abbrev PatternError := Option (Token × String)
private abbrev Cover := Expr × PatternError

private def checkPattern (error : PatternError) : P Unit := do
  if let some (t, why) := error then failAt t why

private partial def asPattern (e : Expr) (simple := false) : P Pattern := do
  match e with
  | .identifier id =>
    if ["eval", "arguments"].contains id.name then failHere "assignment to a strict-mode restricted identifier"
    return .identifier id
  | .member m =>
    if attachment e then failHere "optional chain is not an assignment target"
    return .member m
  | .array items =>
    if simple then failHere "expected a simple assignment target"
    let mut patterns := #[]
    for index in [:items.size] do
      match items[index]! with
      | none => patterns := patterns.push none
      | some (.expr item) => patterns := patterns.push (some (← asPattern item))
      | some (.spread item) =>
        unless index + 1 == items.size do failHere "rest element must be last in a pattern"
        patterns := patterns.push (some (.rest (← asPattern item)))
    return .array patterns
  | .object items =>
    if simple then failHere "expected a simple assignment target"
    let mut properties := #[]
    for (item, index) in items.toList.zipIdx do
      match item with
      | .spread item =>
        unless index + 1 == items.size do failHere "rest property must be last in a pattern"
        properties := properties.push (.rest (← asPattern item true))
      | .property p =>
        if p.method || p.kind != .init then failHere "method in an assignment pattern"
        properties := properties.push (.property p.key (← asPattern p.value) p.shorthand)
    return .object properties
  | .assign .assign p rhs =>
    if simple then failHere "expected a simple assignment target"
    return .assign p rhs
  | _ => failHere "invalid assignment target"

private def semi : P Unit := do
  if ← eat ";" then return
  let next ← look
  unless next.lineBreak || atToken next "}" || (match next.kind with | .eof => true | _ => false) do
    failAt next "expected semicolon or automatic semicolon insertion"

private def functionGoal (async generator : Bool) : Goal :=
  { returnStmt := true, awaitExpr := async, yieldExpr := generator, newTarget := true }

private def atAsyncFunction : P Bool := do
  if !(← atText "async") then return false
  let next ← peekNext
  return !next.lineBreak && atToken next "function"

private def methodKind : PropertyKind → MethodKind
  | .init => .method | .get => .get | .set => .set

private def keyWord (key : PropertyKey) (s : String) : Bool :=
  match key with
  | .identifier id => id.name == s
  | .literal l => l.string? == some s
  | _ => false

private def newLiteral (raw : String) (value : LiteralValue) (key : LiteralKey) : Expr :=
  .literal { raw := some raw, value := some value, key := some key }

private structure MethodHead where
  key : PropertyKey
  kind : PropertyKind
  isAsync : Bool
  isGenerator : Bool

mutual

private partial def expr (minimum : Nat := 1) (logical : Option Bool := none) : P Expr := do
  return (← coverExpr minimum logical).1

private partial def coverExpr (minimum : Nat) (logical : Option Bool := none) : P Cover := do
  if minimum ≤ 2 then
    if let some (beginning, params, async) ← probe arrowHead then
      return (← sequenceTail minimum (.arrow (← arrowBody beginning params async)), none)
    if ← atText "yield" then
      let t ← take
      unless (← get).goal.yieldExpr do failAt t "yield outside a generator"
      let next ← look
      let bare := next.lineBreak || [")", "]", "}", ";", ":", ","].any (atToken next)
        || (match next.kind with | .eof => true | _ => false)
      if bare then return (← sequenceTail minimum (.yield none false), none)
      let delegate ← eat "*"
      return (← sequenceTail minimum (.yield (some (← expr 2)) delegate), none)
  -- PrivateIdentifier `in` ShiftExpression is a RelationalExpression, never a
  -- unary operand. Parentheses start a fresh expression at the lowest precedence.
  let t ← look true
  if let .privateName name := t.kind then
    if minimum > 10 then failAt t "private brand requires relational precedence"
    unless (← get).goal.inOperator do failAt t "private name outside an in-expression"
    discard take
    need "in"
    return ← exprTail minimum (.privateIn name (← expr 11)) false logical
  let (left, unary, issue) ← prefixExpr
  exprTail minimum left unary logical issue

private partial def sequenceTail (minimum : Nat) (left : Expr) : P Expr := do
  if minimum > 1 then return left
  unless ← eat "," do return left
  let mut parts := #[left, ← expr 2]
  while ← eat "," do parts := parts.push (← expr 2)
  return .sequence parts

private partial def exprTail (minimum : Nat) (left : Expr) (unary : Bool) (logical : Option Bool)
    (issue : PatternError := none) : P Cover := do
  let t ← look
  let op := lexicalText t
  if op == "," && minimum == 1 then return (← sequenceTail minimum left, none)
  if minimum ≤ 2 then
    if let some operator := assignmentOp op then
      discard take
      checkPattern issue
      let target ← asPattern left (operator != .assign)
      if let .assign .. := target then failAt t "default pattern is not an assignment target"
      return (← sequenceTail minimum (.assign operator target (← expr 2)), none)
  if minimum ≤ 3 && op == "?" then
    discard take
    let yes ← withGoal (fun g => { g with inOperator := true }) (expr 2)
    need ":"
    let no ← expr 2
    return (← sequenceTail minimum (.conditional left yes no), none)
  let some (priority, operator) := infixOp op | return (left, issue)
  if priority < minimum || (op == "in" && !(← get).goal.inOperator) then return (left, issue)
  if unary && op == "**" then failAt t "unparenthesized unary expression before exponentiation"
  let logical ← match operator with
    | .binary _ => pure logical
    | .logical kind =>
      let coalesce := kind == .nullish
      if logical.any (· != coalesce) then
        failAt t "nullish coalescing and boolean logic require parentheses"
      pure (some coalesce)
  discard take
  let right ← expr (if op == "**" then priority else priority + 1) logical
  let combined := match operator with
    | .binary b => .binary b left right
    | .logical l => .logical l left right
  exprTail minimum combined false logical

private partial def prefixExpr : P (Expr × Bool × PatternError) := do
  let t ← look true
  let op := lexicalText t
  if let some u := unaryOp op then
    discard take
    let (argument, _, _) ← prefixExpr
    if u == .delete then
      if let .identifier _ := argument then failAt t "deleting an identifier in a strict module"
    return (.unary u argument, true, none)
  if op == "await" then
    unless (← get).goal.awaitExpr do failAt t "await outside an async function or module body"
    discard take
    let (argument, _, _) ← prefixExpr
    return (.await argument, true, none)
  if let some update := updateOp op then
    discard take
    let (argument, _, _) ← prefixExpr
    discard (asPattern argument true)
    return (.update update true argument, false, none)
  if t.kind matches .privateName _ then failAt t "private brand requires relational precedence"
  let (left, issue) ← coverLeftHand true
  let next ← look
  if !next.lineBreak then
    if let some update := updateOp (lexicalText next) then
      discard take
      discard (asPattern left true)
      return (.update update false left, false, none)
  return (left, false, issue)

private partial def leftHand (calls : Bool) : P Expr := do
  return (← coverLeftHand calls).1

private partial def coverLeftHand (calls : Bool) : P Cover := do
  let t ← look true
  let (base, issue) ← match t.kind with
    | .punct "(" => do
      discard take
      let inside ← withGoal (fun g => { g with inOperator := true }) (expr 1)
      need ")"
      let issue : PatternError := match inside with
        | .array _ | .object _ | .assign .. => some (t, "parenthesized pattern")
        | _ => none
      pure (inside, issue)
    | .punct "[" => discard take *> arrayExpr
    | .punct "{" => discard take *> objectExpr
    | _ => do pure (← primary calls, none)
  let result ← suffixes base calls
  -- A member access targets the property, not the object that produced it.
  return (closeChain result, if result matches .member .. then none else issue)

private partial def suffixes (base : Expr) (calls : Bool) : P Expr := do
  if ← eat "." then
    let property ← memberProperty false
    return ← suffixes (.member ⟨base, property, false⟩) calls
  if ← eat "[" then
    let property ← withGoal (fun g => { g with inOperator := true }) (expr 1)
    need "]"
    return ← suffixes (.member ⟨base, .computed property, false⟩) calls
  if calls then
    if ← eat "(" then return ← suffixes (.call base (← arguments) false) calls
  if ← eat "?." then
    unless calls do failHere "optional chain in a new-expression callee"
    if ← eat "(" then
      return ← suffixes (.call base (← arguments) true) calls
    let property ← memberProperty true
    return ← suffixes (.member ⟨base, property, true⟩) calls
  if ← eat "`" then
    if attachment base then failHere "tagged template in an optional chain"
    let quasi ← templateLiteral true
    return ← suffixes (.taggedTemplate base quasi) calls
  return base

private partial def memberProperty (computed : Bool) : P MemberProperty := do
  if computed then
    if ← eat "[" then
      let key ← withGoal (fun g => { g with inOperator := true }) (expr 1)
      need "]"
      return .computed key
  if let .privateName name := (← look).kind then
    discard take
    return .privateName name
  return .identifier (← identifierName)

private partial def arguments : P (Array Element) :=
  withGoal (fun g => { g with inOperator := true }) do
    let mut args := #[]
    unless ← eat ")" do
      repeat
        let spread ← eat "..."
        let value ← expr 2
        args := args.push (if spread then .spread value else .expr value)
        if ← eat ")" then break
        need ","
        if ← eat ")" then break
    return args

private partial def primary (calls : Bool) : P Expr := do
  let t ← look true
  match t.kind with
  | .literal l =>
    discard (take true)
    return .literal l
  | .word w =>
    if w == "arguments" && (← get).goal.forbidArguments then
      failAt t "arguments in a class initializer"
    if t.escaped then return .identifier (← identifier)
    match w with
    | "true" | "false" => discard take; return booleanLiteral (w == "true")
    | "null" => discard take; return newLiteral "null" .null .null
    | "this" => discard take; return .this_
    | "super" =>
      discard take
      let next ← look
      let goal := (← get).goal
      if !(if atToken next "(" then calls && goal.superCall
           else (atToken next "." || atToken next "[") && goal.superProperty) then
        failAt t "super outside an allowed member access or constructor call"
      return .super
    | "function" => return .function_ (← functionExpr false false)
    | "class" => return .class_ (← classExpr false)
    | "async" =>
      if ← atAsyncFunction then return .function_ (← functionExpr true false)
      return .identifier (← identifier)
    | "import" =>
      discard take
      if ← eat "." then
        need "meta"
        return .metaProperty { name := "import" } { name := "meta" }
      unless calls do failAt t "dynamic import in a new-expression callee"
      need "("
      let argumentStart := (← get).cursor
      let arg ← withGoal (fun g => { g with inOperator := true }) (expr 2)
      let option ← if ← eat "," then
          if ← atText ")" then pure none
          else
            let value ← withGoal (fun g => { g with inOperator := true }) (expr 2)
            discard (eat ",")
            pure (some value)
        else pure none
      need ")"
      return .importCall (← withSpecifierSpan arg argumentStart) option
    | "new" =>
      discard take
      if ← eat "." then
        unless (← get).goal.newTarget do failAt t "new.target outside a callable or class initializer"
        need "target"
        return .metaProperty { name := "new" } { name := "target" }
      if (← get).constructorOffsets.isSome then
        modify fun s => { s with constructorOffsets := s.constructorOffsets.map (·.push t.span.start) }
      let callee ← leftHand false
      let args ← if ← eat "(" then arguments else pure #[]
      return .new callee args
    | _ => return .identifier (← identifier)
  | .punct "`" =>
    discard take
    return .template (← templateLiteral false)
  | _ => failAt t "expected expression"

private partial def arrayExpr : P Cover :=
  withGoal (fun g => { g with inOperator := true }) do
    let mut values := #[]
    let mut issue : PatternError := none
    while !(← eat "]") do
      if ← eat "," then
        values := values.push none
      else
        let token ← look true
        let spread ← eat "..."
        let (value, nested) ← coverExpr 2
        issue := issue <|> nested
        if spread && (value matches .assign ..) then
          issue := issue <|> some (token, "rest element cannot have a default")
        values := values.push (some (if spread then .spread value else .expr value))
        if ← eat "]" then break
        let comma ← look
        need ","
        if spread then issue := issue <|> some (comma, "comma after rest element")
    return (.array values, issue)

private partial def propertyKey (allowPrivate := false) : P PropertyKey := do
  if ← eat "[" then
    let key ← withGoal (fun g => { g with inOperator := true }) (expr 2)
    need "]"
    return .computed key
  let t ← look
  match t.kind with
  | .privateName name =>
    unless allowPrivate do failAt t "private name outside a class member"
    discard take
    return .privateName name
  | .literal l =>
    discard take
    return .literal l
  | .word name => discard take; return .identifier (← identifierAt t name)
  | _ => failAt t "expected property key"

private partial def methodHead (allowPrivate : Bool) : P MethodHead := do
  let generator ← eat "*"
  let t ← look
  if !generator && atToken t "async" then
    let next ← peekNext
    if !next.lineBreak && ![":", "(", "=", ";", "}", ","].any (atToken next) then
      discard take
      let generator ← eat "*"
      let key ← propertyKey allowPrivate
      return { key := key, kind := .init, isAsync := true, isGenerator := generator }
  if !generator && (atToken t "get" || atToken t "set") then
    let accessor ← probe do
      discard take
      let key ← propertyKey allowPrivate
      unless ← atText "(" do failHere "expected accessor parameters"
      return key
    if let some key := accessor then
      let kind := if atToken t "get" then PropertyKind.get else PropertyKind.set
      return { key := key, kind := kind, isAsync := false, isGenerator := false }
  let key ← propertyKey allowPrivate
  return { key := key, kind := .init, isAsync := false, isGenerator := generator }

private partial def objectExpr : P Cover :=
  withGoal (fun g => { g with inOperator := true }) do
    let mut values := #[]
    let mut issue : PatternError := none
    while !(← eat "}") do
      let beginning ← start
      let spread ← eat "..."
      if spread then
        values := values.push (.spread (← expr 2))
      else
        let { key, kind, isAsync, isGenerator } ← methodHead false
        let paren ← start
        let (value, method, shorthand) ←
          if ← eat "(" then
            let f ← methodBody paren isAsync isGenerator kind
            pure (Expr.function_ f, kind == .init, false)
          else if kind != .init || isAsync || isGenerator then failHere "expected method parameters"
          else if ← eat ":" then
            let (value, nested) ← coverExpr 2
            issue := issue <|> nested
            pure (value, false, false)
          else
            match key with
            | .identifier id =>
              if reserved id.name then failHere "reserved shorthand property name"
              if id.name == "arguments" && (← get).goal.forbidArguments then
                failHere "arguments in a class initializer"
              if ← eat "=" then
                -- The cover grammar uses this only when converted to an assignment pattern.
                pure (.assign .assign (.identifier id) (← expr 2), false, true)
              else pure (.identifier id, false, true)
            | _ => failHere "expected ':' or '(' after property name"
        let span ← if method || kind != .init then rangeFrom beginning else pure none
        values := values.push (.property ⟨span, key, value, kind, method, shorthand⟩)
      if ← eat "}" then break
      let comma ← look
      need ","
      if spread then issue := issue <|> some (comma, "comma after rest property")
    return (.object values, issue)

private partial def templateLiteral (tagged : Bool) : P TemplateLiteral := do
  let mut quasis := #[]
  let mut expressions := #[]
  repeat
    let (t, cursor) ← scanTemplate (← get).cursor
    modify fun s => { s with cursor, cached := none, cachedNext := none, last := cursor.utf16Offset }
    let .quasi part := t.kind | failAt t "expected template segment"
    if !tagged && part.cooked.isNone && part.cookedWellFormed then
      failAt t "malformed escape in an untagged template"
    quasis := quasis.push part
    if part.tail then break
    expressions := expressions.push (← withGoal (fun g => { g with inOperator := true }) (expr 1))
    need "}"
  return { quasis, expressions }

private partial def bindingPattern : P Pattern := do
  if ← eat "[" then
    let mut items := #[]
    while !(← eat "]") do
      if ← eat "," then
        items := items.push none
      else if ← eat "..." then
        items := items.push (some (.rest (← bindingPattern)))
        need "]"
        break
      else
        items := items.push (some (← bindingDefault))
        if ← eat "]" then break
        need ","
    return .array items
  if ← eat "{" then
    let mut properties := #[]
    while !(← eat "}") do
      if ← eat "..." then
        properties := properties.push (.rest (.identifier (← identifier true)))
        need "}"
        break
      let key ← propertyKey
      let (value, shorthand) ←
        if ← eat ":" then pure (← bindingDefault, false)
        else
          match key with
          | .identifier id =>
            if reserved id.name || ["eval", "arguments"].contains id.name then
              failHere "reserved shorthand binding name"
            pure (← withDefault (.identifier id), true)
          | _ => failHere "expected ':' in object binding pattern"
      properties := properties.push (.property key value shorthand)
      if ← eat "}" then break
      need ","
    return .object properties
  return .identifier (← identifier true)

private partial def withDefault (p : Pattern) : P Pattern := do
  if ← eat "=" then
    return .assign p (← withGoal (fun g => { g with inOperator := true }) (expr 2))
  return p

private partial def bindingDefault : P Pattern := do
  withDefault (← bindingPattern)

private partial def paramsAfterOpen : P (Array Pattern) :=
  withGoal (fun g => { g with inOperator := true, awaitExpr := false, yieldExpr := false }) do
    let mut params := #[]
    while !(← eat ")") do
      if ← eat "..." then
        params := params.push (.rest (← bindingPattern))
        need ")"
        break
      params := params.push (← bindingDefault)
      if ← eat ")" then break
      need ","
    return params

private partial def arrowHead : P (Nat × Array Pattern × Bool) := do
  let t ← look
  let async ← if atToken t "async" then do
      let second ← peekNext
      if second.lineBreak || atToken second "=>" then pure false
      else
        match second.kind with
        | .word name =>
          if reserved name then pure false else discard take; pure true
        | .punct "(" => discard take; pure true
        | _ => pure false
    else pure false
  let params ←
    if ← eat "(" then paramsAfterOpen
    else
      -- Most expression heads are identifiers. Check the following token before
      -- entering the parameter grammar.
      if !async && !(atToken (← peekNext) "=>") then failAt t "expected arrow head"
      pure #[.identifier (← identifier true)]
  let next ← look
  if next.lineBreak then failAt next "line break before arrow"
  need "=>"
  return (t.span.start, params, async)

private partial def arrowBody (beginning : Nat) (params : Array Pattern) (async : Bool) : P Function := do
  let g := functionGoal async false
  let outer ← get
  let goal := { g with
    inOperator := outer.goal.inOperator
    newTarget := outer.goal.newTarget
    superProperty := outer.goal.superProperty
    superCall := outer.goal.superCall
    forbidArguments := outer.goal.forbidArguments }
  let body ← withGoal (fun _ => goal) do
    if ← atText "{" then
      let body ← functionBlock
      checkStrictParameters params body
      return .block body
    return .expression (← expr 2)
  return {
    span := ← rangeFrom beginning
    id := none
    params
    body
    generator := false
    async
    opaqueCaptures := none
  }

private partial def functionExpr (async requireName : Bool) : P Function := do
  let beginning ← start
  if async then need "async"
  need "function"
  let generator ← eat "*"
  let id ← if (← atText "(") && !requireName then pure none else some <$> identifier true
  need "("
  let (params, body) ← withGoal (fun _ => functionGoal async generator) do
    let params ← paramsAfterOpen
    return (params, ← functionBlock)
  checkStrictParameters params body
  return {
    span := ← rangeFrom beginning
    id
    params
    body := .block body
    generator
    async
    opaqueCaptures := none
  }

private partial def methodBody (paren : Nat) (async generator : Bool) (kind : PropertyKind)
    (derivedConstructor := false) : P Function := do
  let goal := { functionGoal async generator with superProperty := true, superCall := derivedConstructor }
  let params ← withGoal (fun _ => goal) paramsAfterOpen
  if kind == .get && !params.isEmpty then failHere "getter must have no parameters"
  if kind == .set then
    match params.toList with
    | [.rest _] => failHere "setter cannot have a rest parameter"
    | [_] => pure ()
    | _ => failHere "setter must have one parameter"
  let body ← withGoal (fun _ => goal) functionBlock
  checkStrictParameters params body
  return {
    span := ← rangeFrom paren
    id := none
    params
    body := .block body
    generator
    async
    opaqueCaptures := none
  }

private partial def classExpr (requireName : Bool) : P Class := do
  let beginning ← start
  need "class"
  let id ← if !requireName && ((← atText "extends") || (← atText "{")) then pure none else some <$> identifier true
  let superClass ← if ← eat "extends" then some <$> leftHand true else pure none
  need "{"
  let mut body := #[]
  let mut hasConstructor := false
  let initializerGoal : Goal :=
    { awaitExpr := false, newTarget := true, superProperty := true, forbidArguments := true }
  while !(← eat "}") do
    if ← eat ";" then continue
    let beginning ← start
    let static ← if ← atText "static" then do
        let next ← peekNext
        if ["(", "=", ";", "}"].any (atToken next) then pure false
        else discard take; pure true
      else pure false
    if static && (← atText "{") then
      let block ← withGoal (fun _ => initializerGoal) (blockBody false)
      body := body.push (.staticBlock block)
      continue
    let { key, kind := pkind, isAsync, isGenerator } ← methodHead true
    let paren ← start
    if ← eat "(" then
      if static && keyWord key "prototype" then failHere "static class method called prototype"
      let kind ←
        if !static && keyWord key "constructor" then do
          if hasConstructor || isAsync || isGenerator || pkind != .init then
            failHere "invalid class constructor"
          pure MethodKind.constructor
        else pure (methodKind pkind)
      hasConstructor := hasConstructor || kind == .constructor
      let value ← methodBody paren isAsync isGenerator pkind (kind == .constructor && superClass.isSome)
      body := body.push (.method ⟨← rangeFrom beginning, key, kind, static, value⟩)
    else
      if pkind != .init || isAsync || isGenerator || keyWord key "constructor" ||
          (static && keyWord key "prototype") then failHere "invalid class field"
      let value ← if ← eat "=" then
          some <$> withGoal (fun _ => initializerGoal) (expr 2)
        else pure none
      semi
      body := body.push (.property ⟨key, value, static⟩)
  return { span := ← rangeFrom beginning, id, superClass, body }

private partial def directive? (first : Token) (action : Stmt) : P Stmt := do
  if let .expression (.literal lit) _ := action then
    if let .literal firstLit := first.kind then
      if firstLit == lit then
        if let some raw := lit.raw then
          if lit.string?.isSome then
            return .expression (.literal lit) (some ((raw.drop 1).dropEnd 1).toString)
  return action

private partial def blockBody (directives : Bool) : P (Array Stmt) := do
  need "{"
  let mut prologue := directives
  let mut contents := #[]
  while !(← eat "}") do
    let first ← look
    let next ← statement
    let next ← if prologue then directive? first next else pure next
    if !(next matches .expression _ (some _)) then prologue := false
    contents := contents.push next
  return contents

private partial def functionBlock : P (Array Stmt) := blockBody true

private partial def checkStrictParameters (params : Array Pattern) (body : Array Stmt) : P Unit := do
  if params.any (fun p => !(p matches .identifier _)) &&
      body.any (fun s => s matches .expression _ (some "use strict")) then
    failHere "use strict directive with non-simple parameters"

private partial def varKind : P VariableKind := do
  let t ← take
  match lexicalText t with
  | "var" => return .var
  | "let" => return .let_
  | "const" => return .const
  | "using" => return .using
  | "await" =>
    unless (← get).goal.awaitExpr do failAt t "await using outside an async context"
    need "using"
    return .awaitUsing
  | _ => failAt t "expected variable declaration"

private partial def atVariable : P Bool := do
  let t ← look
  if ["var", "let", "const"].any (atToken t) then return true
  let startsBinding (token : Token) :=
    !token.lineBreak && (match token.kind with | .word n => !reserved n | _ => false)
  if atToken t "using" then return startsBinding (← peekNext)
  if atToken t "await" then
    let (_, afterAwait) ← peekAt false
    let (usingToken, afterUsing) ← scan afterAwait false
    if usingToken.lineBreak || !atToken usingToken "using" then return false
    let (binding, _) ← scan afterUsing false
    return startsBinding binding
  return false

-- Callers parsing a template can explicitly permit special bare declarators.
private partial def allowedUninitializedDeclarator (state : ParseState) (id : Pattern) : Bool :=
  match id with
    | .identifier name => state.allowUninitializedDeclarator name.name
    | _ => false

private partial def variableDecl (forHead : Bool) (keepSpans := false) : P VariableDeclaration := do
  let kind ← varKind
  let mut declarations := #[]
  repeat
    let beginning ← start
    let id ← bindingPattern
    if [VariableKind.using, .awaitUsing].contains kind then
      unless id matches .identifier _ do failHere "using requires a simple binding"
    let hasInit ← eat "="
    let init ← if hasInit then some <$> expr 2 else pure none
    if init.isNone && !forHead then
      if ([VariableKind.const, .using, .awaitUsing].contains kind || !(id matches .identifier _)) &&
          !allowedUninitializedDeclarator (← get) id then
        failHere "declaration requires an initializer"
    let span ← if keepSpans then rangeFrom beginning else pure none
    declarations := declarations.push { span, id, init }
    unless ← eat "," do break
  return { kind, declarations }

private partial def controlExpr : P Expr := do
  need "("
  let test ← expr 1
  need ")"
  return test

private partial def iterationBody : P Stmt :=
  withGoal (fun g => { g with breakStmt := true, continueStmt := true }) substatement

private partial def substatement : P Stmt := do
  let result ← statement
  if let .declaration declaration := result then
    match declaration with
    | .variable d =>
      if d.kind != .var then failHere "lexical declaration requires a block here"
    | _ => failHere "function or class declaration requires a block here"
  return result

private partial def forStatement : P Stmt := do
  let await ← eat "await"
  if await && !(← get).goal.awaitExpr then failHere "for await outside an async context"
  need "("
  let (init, issue) ← withGoal (fun g => { g with inOperator := false }) do
    if ← atText ";" then pure (none, none)
    else if ← atVariable then pure (some (ForInit.variable (← variableDecl true)), none)
    else
      let (value, issue) ← coverExpr 1
      pure (some (ForInit.expr value), issue)
  let isIn ← eat "in"
  let isOf ← if isIn then pure false else eat "of"
  if isIn || isOf then
    if await && isIn then failHere "for await requires 'of'"
    let left ←
      match init with
      | some (.variable v) =>
        unless v.declarations.size == 1 && (v.declarations[0]?.any (·.init.isNone)) do
          failHere "for-in/of requires one uninitialized declaration"
        if isIn && [VariableKind.using, .awaitUsing].contains v.kind then failHere "using in for-in"
        pure (ForLeft.variable v)
      | some (.expr e) =>
        checkPattern issue
        let p ← asPattern e
        if p matches .assign .. then failHere "for-in/of target cannot have a default"
        pure (.pattern p)
      | none => failHere "for-in/of is missing a target"
    let right ← if isIn then expr 1 else expr 2
    need ")"
    let body ← iterationBody
    return if isIn then .forIn left right body else .forOf await left right body
  if await then failHere "for await requires 'of'"
  if let some (.variable v) := init then
    for d in v.declarations do
      if d.init.isNone &&
        ([VariableKind.const, .using, .awaitUsing].contains v.kind || !(d.id matches .identifier _)) &&
        !allowedUninitializedDeclarator (← get) d.id then
        failHere "declaration requires an initializer"
  need ";"
  let test ← if ← atText ";" then pure none else some <$> expr 1
  need ";"
  let update ← if ← atText ")" then pure none else some <$> expr 1
  need ")"
  return .for_ init test update (← iterationBody)

private partial def switchStatement : P Stmt := do
  let test ← controlExpr
  need "{"
  let cases ← withGoal (fun g => { g with breakStmt := true }) do
    let mut cases := #[]
    let mut seenDefault := false
    while !(← eat "}") do
      let test ←
        if ← eat "case" then some <$> expr 1
        else
          need "default"
          if seenDefault then failHere "duplicate default case"
          pure none
      seenDefault := seenDefault || test.isNone
      need ":"
      let mut consequent := #[]
      while !(← atText "case") && !(← atText "default") && !(← atText "}") do
        consequent := consequent.push (← statement)
      cases := cases.push { test, consequent }
    return cases
  return .switch test cases

private partial def tryStatement : P Stmt := do
  let body ← blockBody false
  let handler ← if ← eat "catch" then do
      let param ← if ← eat "(" then
          let pat ← bindingPattern
          need ")"
          pure (some pat)
        else pure none
      pure (some (⟨param, ← blockBody false⟩ : CatchClause))
    else pure none
  let finalizer ← if ← eat "finally" then some <$> blockBody false else pure none
  if handler.isNone && finalizer.isNone then failHere "try requires catch or finally"
  return .try_ body handler finalizer

private partial def transferStatement (isBreak : Bool) : P Stmt := do
  let next ← look
  let label ← if next.lineBreak then pure none else
    match next.kind with
    | .word name => if reserved name then pure none else some <$> identifier
    | _ => pure none
  let goal := (← get).goal
  match label with
  | some id =>
    let some (_, iteration) := goal.labels.find? (fun (name, _) => name == id.name)
      | failAt next "unknown label"
    if !isBreak && !iteration then failAt next "continue target is not an iteration statement"
  | none =>
    unless (if isBreak then goal.breakStmt else goal.continueStmt) do
      failAt next "control transfer outside a loop or switch"
  semi
  return if isBreak then .break_ label else .continue_ label

private partial def labelTargetsLoop : P Bool := do
  let (token, next) ← scan (← get).cursor false
  let mut cursor := next
  let mut t := token
  repeat
    if ["while", "do", "for"].any (atToken t) then return true
    let .word name := t.kind | return false
    if reserved name then return false
    let (colon, next) ← scan cursor false
    if !atToken colon ":" then return false
    let (target, after) ← scan next false
    t := target
    cursor := after
  return false

private partial def statement (topLevel := false) : P Stmt := do
  let t ← look
  match lexicalText t with
  | "{" => return .block (← blockBody false)
  | ";" => discard take; return .empty
  | "debugger" => discard take; semi; return .debugger
  | "return" =>
    discard take
    unless (← get).goal.returnStmt do failAt t "return outside a function"
    let next ← look
    let arg ← if next.lineBreak || atToken next "}" || atToken next ";" ||
        (match next.kind with | .eof => true | _ => false) then pure none else some <$> expr 1
    semi
    return .return_ arg
  | "throw" =>
    discard take
    let next ← look
    if next.lineBreak then failAt next "line break after throw"
    let arg ← expr 1
    semi
    return .throw arg
  | "if" =>
    discard take
    let test ← controlExpr
    let yes ← substatement
    let no ← if ← eat "else" then some <$> substatement else pure none
    return .if_ test yes no
  | "switch" => discard take; switchStatement
  | "try" => discard take; tryStatement
  | "while" =>
    discard take
    return .while_ (← controlExpr) (← iterationBody)
  | "do" =>
    discard take
    let body ← iterationBody
    need "while"
    let test ← controlExpr
    discard (eat ";")
    return .doWhile body test
  | "for" => discard take; forStatement
  | "break" => discard take; transferStatement true
  | "continue" => discard take; transferStatement false
  | "function" => return .declaration (.function_ (← functionExpr false true))
  | "class" => return .declaration (.class_ (← classExpr true))
  | "with" => failAt t "with statement is forbidden in strict modules"
  | _ =>
    if ← atAsyncFunction then return .declaration (.function_ (← functionExpr true true))
    if ← atVariable then
      let d ← variableDecl false topLevel
      semi
      return .declaration (.variable d)
    if let .word name := t.kind then
      if !reserved name && atToken (← peekNext) ":" then
        let id ← identifier
        need ":"
        if (← get).goal.labels.any (fun (name, _) => name == id.name) then failAt t "duplicate label"
        let iteration ← labelTargetsLoop
        let body ← withGoal (fun g => { g with labels := (id.name, iteration) :: g.labels }) substatement
        return .labeled id body
    let e ← expr 1
    semi
    return .expression e none

end

private def attributes : P (Array ImportAttribute) := do
  unless ← eat "with" do return #[]
  need "{"
  let mut entries := #[]
  let mut seen := []
  while !(← eat "}") do
    let key ← nameLiteral
    let name := match key with
      | .identifier id => id.name
      | .string l => l.string?.getD ""
    if seen.contains name then failHere "duplicate import attribute"
    seen := name :: seen
    need ":"
    entries := entries.push ⟨key, ← stringLiteral⟩
    if ← eat "}" then break
    need ","
  return entries

private def importedBindings : P (Array ImportSpecifier) := do
  let mut bindings := #[]
  if !(← atText "{") && !(← atText "*") then
    bindings := bindings.push (.default (← identifier true))
    if !(← eat ",") then return bindings
  if ← eat "*" then
    need "as"
    return bindings.push (.namespace (← identifier true))
  need "{"
  while !(← eat "}") do
    let name ← nameLiteral
    let specifier ←
      if ← eat "as" then pure (ImportSpecifier.named name (← identifier true))
      else
        match name with
        | .identifier id =>
          if reserved id.name || ["eval", "arguments"].contains id.name then failHere "invalid imported binding"
          pure (.named (.identifier { id with binding := some .global }) id)
        | .string _ => failHere "a string import name requires a local identifier"
    bindings := bindings.push specifier
    if ← eat "}" then break
    need ","
  return bindings

private def staticImport : P ModuleItem := do
  need "import"
  let specifiers ← match (← look).kind with
    | .literal _ => pure #[]
    | _ => do
      let names ← importedBindings
      need "from"
      pure names
  let source ← stringLiteral
  let attributes ← attributes
  semi
  return .import_ { specifiers, source, attributes }

private def exportedBindings : P (Array ExportSpecifier) := do
  need "{"
  let mut bindings := #[]
  while !(← eat "}") do
    let local_ ← nameLiteral
    let exported ← if ← eat "as" then nameLiteral else
      pure (match local_ with
        | .identifier id => .identifier { id with binding := some .global }
        | .string _ => local_)
    bindings := bindings.push ⟨local_, exported⟩
    if ← eat "}" then break
    need ","
  return bindings

private def exportDecl : P ModuleItem := do
  need "export"
  if ← eat "default" then
    if ← atText "function" then return .exportDefault (.function_ (← functionExpr false false))
    if ← atAsyncFunction then return .exportDefault (.function_ (← functionExpr true false))
    if ← atText "class" then return .exportDefault (.class_ (← classExpr false))
    let value ← expr 2
    semi
    return .exportDefault (.expression value)
  if ← eat "*" then
    let exported ← if ← eat "as" then some <$> nameLiteral else pure none
    need "from"
    let source ← stringLiteral
    let attributes ← attributes
    semi
    return .exportAll { exported, source, attributes }
  if ← atText "{" then
    let specifiers ← exportedBindings
    let source ← if ← eat "from" then some <$> stringLiteral else pure none
    let attributes ← if source.isSome then attributes else pure #[]
    semi
    return .exportNamed { declaration := none, specifiers, source, attributes }
  let candidate ← statement true
  let .declaration declaration := candidate | failHere "expected an exportable declaration"
  if let .variable v := declaration then
    if [VariableKind.using, .awaitUsing].contains v.kind then failHere "using declarations cannot be exported"
  return .exportNamed { declaration := some declaration, specifiers := #[], source := none, attributes := #[] }

private def moduleItem : P ModuleItem := do
  if ← atText "export" then return ← exportDecl
  if ← atText "import" then
    let next ← peekNext
    if !atToken next "(" && !atToken next "." then return ← staticImport
  return .statement (← statement true)

private def parseModule : P (Array TopLevel) := do
  let mut body := #[]
  let mut prologue := true
  repeat
    let first ← look
    if first.kind matches .eof then break
    let item ← moduleItem
    let item ←
      match item with
      | .statement s =>
        if prologue then ModuleItem.statement <$> directive? first s else pure item
      | _ => pure item
    unless item matches .statement (.expression _ (some _)) do prologue := false
    body := body.push ⟨← rangeFrom first.span.start, item⟩
  return body

private def parseSource (source : String) (identifierSpans : Bool) (allowUninitializedDeclarator : String → Bool)
    (constructorOffsets : Option (Array Nat)) : Except String (Program × Array Nat) := do
  let (result, state) := (parseModule.run).run {
    cursor := Cursor.start source, identifierSpans, allowUninitializedDeclarator, constructorOffsets }
  let body ← result
  let hashbang :=
    if source.startsWith "#!" then
      some (source.takeWhile fun c => !['\n', '\r', '\u2028', '\u2029'].contains c).toString
    else none
  return ({ body, sourceType := .module, sourceText := some source, annotationVersion := some 2, hashbang }, state.constructorOffsets.getD #[])

/-- Parse a source module. Use `resolve` before consuming the binding information. -/
def parse (source : String) (identifierSpans := false)
    (allowUninitializedDeclarator : String → Bool := fun _ => false) : Except String Program :=
  Prod.fst <$> parseSource source identifierSpans allowUninitializedDeclarator none

/-- Start of each syntactic constructor expression in lexical order (UTF-16 code units).
The callee may be arbitrary. In particular this does not identify a realm intrinsic. -/
def parseWithConstructorOffsets (source : String) (identifierSpans := false) :
    Except String (Program × Array Nat) :=
  parseSource source identifierSpans (fun _ => false) (some #[])

end NativeJS

end
