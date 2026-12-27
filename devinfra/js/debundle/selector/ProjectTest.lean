module

import NativeJS.Parser
import NativeJS.Resolve
import Selector.Match
import Selector.Project

public section

open ESTree
open Selector.Match

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def failed {α : Type} (result : Except String α) : Bool :=
  match result with
  | .error _ => true
  | .ok _ => false

private def parseProgram (source : String) : IO Program :=
  IO.ofExcept (NativeJS.parse source)

private def firstTop (program : Program) : IO TopLevel := do
  match program.body[0]? with
  | some topLevel => pure topLevel
  | none => throw (IO.userError "expected a top-level item")

private def resolvedSubject (program : Program) : IO Subject := do
  let resolved ← IO.ofExcept (NativeJS.resolve program)
  IO.ofExcept (Selector.Project.subject (← firstTop resolved.program))

private def projectMatch (patternSource subjectSource : String) : IO (Option Selector.Alpha.State) := do
  let patternProgram ← parseProgram patternSource
  let subjectProgram ← parseProgram subjectSource
  let pattern ← IO.ofExcept (Selector.Project.pattern (← firstTop patternProgram))
  let subject ← IO.ofExcept (Selector.Project.subject (← firstTop subjectProgram))
  let resolved ← IO.ofExcept (bindAnchors pattern [])
  IO.ofExcept (Selector.Match.matchTree resolved subject .alpha {})

private partial def hasReference (subject : Subject) (name : String) : Bool :=
  match subject with
  | .identifier .reference actual _ => actual == name
  | .node _ children => children.any (hasReference · name)
  | _ => false

def main : IO Unit := do
  check (Selector.Project.holeKind? "STMT_LIST_rows" == some .stmtList)
    "STMT_LIST suffix was classified as STMT instead of STMT_LIST"
  check (Selector.Project.holeKind? "STMT_rows" == some .stmt)
    "suffixed STMT hole was not recognized"
  let some _ ← projectMatch "const selected = EXPR_value;" "const selected = 1;" |
    throw (IO.userError "suffixed EXPR hole did not match")
  let some _ ← projectMatch "function selected() { STMT_LIST_rows; }" "function target() { log(); return 1; }" |
    throw (IO.userError "suffixed STMT_LIST hole did not match a statement run")
  for (pattern, target) in [
      ("const selected = fn(ARGS_calls);", "const target = fn(a, b);"),
      ("const selected = [head, ARRAY_ELEMENTS_tail];", "const target = [a, b, c];"),
      ("let first = 1, DECLARATORS_tail;", "let a = 1, b = 2;"),
      ("const selected = (head, SEQ_EXPRS_tail);", "const target = (a, b, c);"),
      ("switch (x) { case CASE_REST_tail: }", "switch (x) { case 0: break; case 1: break; }"),
      ("function selected() { STMT_tail; }", "function target() { log(); }")] do
    let some _ ← projectMatch pattern target |
      throw (IO.userError s!"allowed selector hole did not match: {pattern}")
  for hole in ["STMT_LIST", "ARRAY_ELEMENTS", "CASE_REST", "DECLARATORS", "SEQ_EXPRS", "ARGS", "STMT"] do
    let invalid ← parseProgram s!"const selected = {hole}_suffix;"
    check (failed (Selector.Project.pattern (← firstTop invalid)))
      s!"{hole} was accepted in an expression position"
  let invalidExpr ← parseProgram "const selected = STMT_LIST_suffix;"
  let exprError ← match Selector.Project.pattern (← firstTop invalidExpr) with
    | .error message => pure message
    | .ok _ => throw (IO.userError "STMT_LIST suffix was accepted in an expression position")
  check (exprError == "selector hole STMT_LIST is not supported in expression position")
    s!"expression hole diagnostic lost its canonical keyword: {exprError}"
  let invalidList ← parseProgram "const selected = fn(ARRAY_ELEMENTS_tail);"
  let listError ← match Selector.Project.pattern (← firstTop invalidList) with
    | .error message => pure message
    | .ok _ => throw (IO.userError "ARRAY_ELEMENTS suffix was accepted in an argument list")
  check (listError == "selector hole ARRAY_ELEMENTS is invalid in this list")
    s!"list hole diagnostic lost its canonical keyword: {listError}"

  for (pattern, target) in [
      ("obj?.open();", "obj.open?.();"),
      ("class C { static get size() {} }", "class C { get size() {} }"),
      ("const a = { get x() {} };", "const b = { x() {} };"),
      ("const a = async () => 1;", "const b = () => 1;"),
      ("function* f() {}", "function f() {}"),
      ("++x;", "x++;"), ("x += y;", "x -= y;"), ("x && y;", "x || y;")] do
    check (← projectMatch pattern target).isNone s!"lost structural distinction: {pattern} vs {target}"

  let some _ ← projectMatch "EXPR;" "call(value);" |
    throw (IO.userError "expression-statement EXPR did not match an expression")
  let mismatch ← projectMatch "EXPR;" "if (true) call();"
  check mismatch.isNone "expression-statement EXPR matched a non-expression statement"
  let some _ ← projectMatch
      "const selected = fn(ARGS);"
      "const target = fn(first, second);" |
    throw (IO.userError "ARGS did not align with call arguments")

  let some _ ← projectMatch
      "function readable(value) { STMT_LIST; return value; }"
      "function minified(x) { log('extra'); return x; }" |
    throw (IO.userError "STMT_LIST did not align with a function body")

  let some _ ← projectMatch
      "const selected = STR_LITERAL_MATCHING_RE('^asset-[0-9]+$');"
      "const target = 'asset-42';" |
    throw (IO.userError "compiled string regex did not match a decoded literal")

  let some _ ← projectMatch
      "const selected = AST_CONTAINS_STRING('needle');"
      "const target = wrap({value: 'needle'});" |
    throw (IO.userError "AST_CONTAINS_STRING did not find a nested string literal")

  let some _ ← projectMatch
      "const selected = AST_CONTAINS_STRING('needle');"
      "const target = wrap(`needle`);" |
    throw (IO.userError "AST_CONTAINS_STRING did not search cooked template text")

  let mismatch ← projectMatch "const selected = STR_LITERAL_MATCHING_RE('needle');"
      "const target = `needle`;"
  check mismatch.isNone "STR_LITERAL_MATCHING_RE incorrectly matched template text"

  let mismatch ← projectMatch
      "const selected = AST_CONTAINS_STRING('needle');"
      "const target = {'needle': 0};"
  check mismatch.isNone "AST_CONTAINS_STRING incorrectly counted a quoted property key"

  let some _ ← projectMatch "const selected = {x: EXPR};" "const target = {'x': value};" |
    throw (IO.userError "quoted and unquoted property names did not normalize")
  let some _ ← projectMatch "const selected = {1: EXPR};" "const target = {'1': value};" |
    throw (IO.userError "numeric and string property names did not normalize")

  let mismatch ← projectMatch "const selected = 1;" "const target = 1.0;"
  check mismatch.isNone "numeric literal raw forms were not kept distinct"

  let some _ ← projectMatch "const selected = /asset-[0-9]+/i;"
      "const target = /asset-[0-9]+/i;" |
    throw (IO.userError "regular-expression literal tags were not projected")
  let overflow ← projectMatch "const selected = 1e400;" "const target = 'Infinity';"
  check overflow.isNone "overflowing numeric literal matched the string Infinity"
  check (failed (Selector.Project.literalValue { key := some (.illFormed [0xd800]), value := some (.string "�") }))
    "isolated surrogate was projected as the JSON replacement character"
  let bigintMismatch ← projectMatch "const selected = 1n;" "const target = 0x1n;"
  check bigintMismatch.isNone "bigint literal raw forms were not kept distinct"

  let some _ ← projectMatch "function selected() { return selected; }"
      "function target() { return target; }" |
    throw (IO.userError "recursive function declaration name did not bind in its outer scope")

  let some _ ← projectMatch
      "function selected() { { let x = 0; use(x); } { let x = 1; use(x); } }"
      "function target() { { let a = 0; use(a); } { let b = 1; use(b); } }" |
    throw (IO.userError "sibling lexical scopes shared identifier mappings")

  let some _ ← projectMatch
      "for (let x in first) use(x); for (let x of second) use(x);"
      "for (let a in first) use(a); for (let b of second) use(b);" |
    throw (IO.userError "ForIn and ForOf sibling scopes shared identifier mappings")

  let some _ ← projectMatch
      "switch (tag) { case 0: let x = 0; use(x); } switch (tag) { case 0: let x = 1; use(x); }"
      "switch (tag) { case 0: let a = 0; use(a); } switch (tag) { case 0: let b = 1; use(b); }" |
    throw (IO.userError "sibling Switch scopes shared identifier mappings")

  let some _ ← projectMatch
      "class Selected { method() { return Selected; } }"
      "class Target { method() { return Target; } }" |
    throw (IO.userError "class declaration name did not bind in its surrounding scope")

  let some _ ← projectMatch
      "const selected = class Inner extends Base { method() { return Inner; } };"
      "const target = class Self extends Base { method() { return Self; } };" |
    throw (IO.userError "named class expression did not receive its lexical self-name frame")

  let assignmentScope ← projectMatch
      "function selected() { { missing = 1; } use(missing); }"
      "function target() { { absent = 1; } use(other); }"
  check assignmentScope.isNone "assignment target did not share the function-scope reference mapping"

  let some _ ← projectMatch
      "function update(input) { let x, rest; ({ANYTHING, key: x, ...rest} = input); return x; }"
      "function f(o) { let a, b; ({extra: b, key: a, ...b} = o); return a; }" |
    throw (IO.userError "object assignment lost its property gap or identifier correspondence")

  let declarators ← projectMatch "let first = 1, DECLARATORS;" "let a = 1, b, c = 3;"
  check declarators.isSome "DECLARATORS did not match a run without initializers"

  let wildcardDeclarator ← projectMatch "let first = 1, ANYTHING;" "let a = 1, b = 2, c;"
  check wildcardDeclarator.isSome "ANYTHING without an initializer did not match declarators"
  let some _ ← projectMatch "let ANYTHING = ANYTHING.value;"
      "let before = 0, actual = object.value, after = 1;" |
    throw (IO.userError "informative ANYTHING declarator did not float among declarations")
  let some _ ← projectMatch "let first = 1, ANYTHING = EXPR;" "let a = 1, b = 2, c;" |
    throw (IO.userError "ANYTHING initialized by EXPR did not match a declarator run")

  let some _ ← projectMatch "const selected = { ANYTHING };" "const target = {a: 1, b: 2};" |
    throw (IO.userError "ANYTHING did not match object property runs")

  let some _ ← projectMatch "const selected = [head, ARRAY_ELEMENTS];"
      "const target = [first, second, third];" |
    throw (IO.userError "ARRAY_ELEMENTS did not match array expression runs")

  let some _ ← projectMatch
      "class Selected extends Base { ANYTHING; method(arg) { return arg; } }"
      "class Target extends Base { field; method(value) { return value; } }" |
    throw (IO.userError "class run or superclass projection failed")

  let selectedWindow ← parseProgram "const first = 1; STMT_LIST; const last = 2;"
  let subjectWindow ← parseProgram "const a = 1; log(); const b = 2;"
  let windowPattern ← IO.ofExcept (Selector.Project.patternWindow selectedWindow.body)
  let windowSubject ← IO.ofExcept (Selector.Project.subjectWindow subjectWindow.body)
  let resolvedWindow ← IO.ofExcept (bindAnchors windowPattern.toPattern [])
  let some _ ← IO.ofExcept (Selector.Match.matchTree resolvedWindow windowSubject .alpha {}) |
    throw (IO.userError "top-level STMT_LIST window did not align")

  let arrayHole ← parseProgram "const [ARRAY_ELEMENTS] = value;"
  check (failed (Selector.Project.pattern (← firstTop arrayHole)))
    "ARRAY_ELEMENTS was accepted in an array binding pattern position"
  let some _ ← projectMatch "const [ANYTHING, selected] = value;"
      "const [{x}, target] = value;" |
    throw (IO.userError "ANYTHING did not match an array binding element")
  let mismatch ← projectMatch "const [ANYTHING, selected] = value;"
      "const [a, b, c] = value;"
  check mismatch.isNone "array binding ANYTHING matched multiple elements"

  let actualNameProgram ← parseProgram "EXPR();"
  let actualName ← IO.ofExcept (Selector.Project.subject (← firstTop actualNameProgram))
  check (hasReference actualName "EXPR") "subject projection interpreted source name EXPR as a hole"

  let bindingSource ← parseProgram "const selected = AST_CONTAINS_BINDING(Anchor);"
  let bindingPattern ← IO.ofExcept (Selector.Project.pattern (← firstTop bindingSource))
  check (bindingAnchors bindingPattern == #["Anchor"])
    "AST_CONTAINS_BINDING did not expose its unresolved anchor"
  check (failed (bindAnchors bindingPattern []))
    "unsettled AST_CONTAINS_BINDING anchor was accepted"
  let boundPattern ← IO.ofExcept (bindAnchors bindingPattern [("Anchor", "q")])
  let referencedProgram ← parseProgram "const actual = wrap(() => q, r);"
  let unresolved ← IO.ofExcept (Selector.Project.subject (← firstTop referencedProgram))
  let unchecked ← IO.ofExcept (Selector.Match.matchTree boundPattern unresolved .alpha { free := ["Anchor"] })
  check unchecked.isNone "a spelling with no resolution metadata satisfied the binding guard"
  let shadow ← resolvedSubject (← parseProgram "const actual = wrap(q => q);")
  let localOnly ← IO.ofExcept (Selector.Match.matchTree boundPattern shadow .alpha { free := ["Anchor"] })
  check localOnly.isNone "a parameter satisfied a guard for an outer binding"
  let referenced ← resolvedSubject referencedProgram
  let some boundResult ← IO.ofExcept (Selector.Match.matchTree boundPattern referenced .alpha
      { free := ["Anchor"] }) | throw (IO.userError "settled binding did not match its reference")
  check (boundResult.seen.lookup "Anchor" == some (some "q"))
    "settled AST_CONTAINS_BINDING did not retain the anchor binding"
  let unrelatedProgram ← parseProgram "const actual = wrap(() => r);"
  let unrelated ← resolvedSubject unrelatedProgram
  let mismatch ← IO.ofExcept (Selector.Match.matchTree boundPattern unrelated .alpha
    { free := ["Anchor"] })
  check mismatch.isNone "settled binding guard chose an unrelated subject reference"
  let .error duplicate := bindAnchors bindingPattern [("Anchor", "q"), ("Anchor", "r")] |
    throw (IO.userError "a duplicate anchor binding was accepted")
  check (duplicate.contains "multiple" && duplicate.contains "Anchor") "missing duplicate anchor diagnostic"
  let nested : PendingPattern := .listContainsBinding "Outer" bindingPattern
  check (bindingAnchors nested == #["Outer", "Anchor"])
    "anchor discovery skipped a nested guard"
  let .error missing := bindAnchors nested [("Outer", "existing")] |
    throw (IO.userError "binding only the outer guard succeeded")
  check (missing.contains "Anchor") "missing inner anchor name"
  let bound ← IO.ofExcept (bindAnchors nested [("Outer", "existing"), ("Anchor", "q")])
  let .listContainsBinding outer inner := bound |
    throw (IO.userError "binding a nested guard dropped its list wrapper")
  check (outer.name == "Outer" && outer.binding == "existing") "wrong outer binding"
  let some _ ← IO.ofExcept (Selector.Match.matchTree inner referenced .alpha { free := ["Anchor"] })
    | throw (IO.userError "binding a nested deferred guard did not resolve its inner predicate")

  let listSource ← parseProgram "function selected() { setup(); AST_CONTAINS_BINDING(Anchor); }"
  let listPattern ← IO.ofExcept (Selector.Project.pattern (← firstTop listSource))
  let listBound ← IO.ofExcept (bindAnchors listPattern [("Anchor", "q")])
  let listSubjectProgram ← parseProgram "function actual() { setup(); call(() => q); tail(); }"
  let listSubject ← resolvedSubject listSubjectProgram
  let some listResult ← IO.ofExcept (Selector.Match.matchTree listBound listSubject .alpha
      { free := ["Anchor"] }) | throw (IO.userError "settled statement-list binding guard did not match")
  check (listResult.seen.lookup "Anchor" == some (some "q"))
    "statement-list guard did not preserve the anchor correspondence"
  let listMismatchProgram ← parseProgram "function actual() { setup(); call(() => r); tail(); }"
  let listMismatchSubject ← resolvedSubject listMismatchProgram
  let listMismatch ← IO.ofExcept (Selector.Match.matchTree listBound listMismatchSubject .alpha
    { free := ["Anchor"] })
  check listMismatch.isNone "statement-list guard accepted a different free binding"

  for malformed in [
      "const selected = AST_CONTAINS_BINDING();",
      "const selected = AST_CONTAINS_BINDING(\"q\");",
      "const selected = AST_CONTAINS_BINDING(Anchor, \"q\");",
      "const selected = AST_CONTAINS_BINDING(Anchor, Other);" ] do
    let malformedProgram ← parseProgram malformed
    check (failed (Selector.Project.pattern (← firstTop malformedProgram)))
      s!"malformed AST_CONTAINS_BINDING was accepted: {malformed}"

  let candidatesProgram ← parseProgram "import { value } from './dependency.mjs'; export { value }; function usable() {}"
  let candidates := Selector.Project.subjectCandidates candidatesProgram
  check (candidates.size == 3) "subject projection did not preserve each top-level candidate"
  check (candidates.all (fun candidate => !failed candidate.result))
    "import/export candidate projection failed"

  let unsupportedTop : TopLevel := ⟨none, .statement (.unknown "UnsupportedStatement" none #[])⟩
  let withUnsupported := { candidatesProgram with body := #[unsupportedTop, candidatesProgram.body[2]!] }
  let partialCandidates := Selector.Project.subjectCandidates withUnsupported
  check (failed (partialCandidates[0]?.getD default |>.result))
    "unsupported candidate did not retain its local error"
  check (!failed (partialCandidates[1]?.getD default |>.result))
    "unsupported candidate hid its projectable sibling"

end
