module

import NativeJs.Parser
import NativeJs.Resolve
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
  IO.ofExcept (NativeJs.parse source)

private def firstTop (program : Program) : IO TopLevel := do
  match program.body[0]? with
  | some topLevel => pure topLevel
  | none => throw (IO.userError "expected a top-level item")

private def resolvedSubject (program : Program) : IO Subject := do
  let resolved ← IO.ofExcept (NativeJs.resolve program)
  IO.ofExcept (Selector.Project.subject (← firstTop resolved.program))

private def projectMatch (patternSource subjectSource : String) : IO (Option Selector.Alpha.State) := do
  let patternProgram ← parseProgram patternSource
  let subjectProgram ← parseProgram subjectSource
  let pattern ← IO.ofExcept (Selector.Project.pattern (← firstTop patternProgram))
  let subject ← IO.ofExcept (Selector.Project.subject (← firstTop subjectProgram))
  IO.ofExcept (Selector.Match.matchTree pattern subject .alpha {})

private partial def hasReference (subject : Subject) (name : String) : Bool :=
  match subject with
  | .identifier .reference actual _ => actual == name
  | .node _ _ _ children => children.any (hasReference · name)
  | _ => false

private def methodSubsets : IO Unit := do
  let extras := String.intercalate " " ((List.range 100).map fun i => "extra" ++ toString i ++ "() { return " ++ toString i ++ "; }")
  let pattern := "class Selected { ANY_METHODS; open(value) { return value; } close(other) { return other; } }"
  let large := "class Target { " ++ extras ++ " close(last) { return last; } field = 1; open(input) { return input; } }"
  check (← projectMatch pattern large).isSome "reordered methods did not match amid 100 incidental methods"

  -- Keep the return expression fixed while varying one part of the signature.
  let one := "class Selected { ANY_METHODS; open(value) { return value; } }"
  for head in ["open(x, y)", "open(x = 1)", "open(...x)", "static open(x)", "async open(x)",
      "*open(x)", "set open(x)", "['open'](x)"] do
    let subject := "class Target { " ++ head ++ " { return x; } }"
    check (← projectMatch one subject).isNone s!"ANY_METHODS ignored the signature of {head}"
  check (← projectMatch one "class T { open(x) { return 0; } }").isNone "ignored a method body"
  check (← projectMatch one "class T { 'open'(x) { return x; } [key]() {} }").isSome
    "quoted method names or extra computed methods broke subset matching"
  check (← projectMatch one "class T { field = true; static open(x) {} another = 0; open(x) { return x; } }").isSome
    "static and instance methods with the same name were treated as ambiguous"
  check (← projectMatch one "class T { field = true; renamedOpen(x) { return x; } }").isNone
    "a class field edit made a renamed method key match"

  let accessors := "class K { ANY_METHODS; get size() { return 1; } set size(v) { STMT_LIST; } static size() {} }"
  check (← projectMatch accessors "class T { static size() {} set size(x) { save(x); } get size() { return 1; } }").isSome
    "getter, setter and static method with the same name must remain distinct"
  check (← projectMatch accessors "class T { static size() {} set size(x) {} size() { return 1; } }").isNone
    "an ordinary method satisfied a getter"

  for members in ["ANY_METHODS;", "open() {} ANY_METHODS;", "ANY_METHODS; ANY_METHODS; open() {}",
      "static ANY_METHODS; open() {}", "ANY_METHODS; ANYTHING; open() {}", "ANY_METHODS; field;",
      "ANY_METHODS; [key]() {}", "ANY_METHODS; ['open']() {}", "ANY_METHODS; #open() {}",
      "ANY_METHODS; constructor() {}", "ANY_METHODS; open() {} 'open'(x) {}"] do
    let source ← parseProgram ("class K { " ++ members ++ " }")
    check (failed (Selector.Project.pattern (← firstTop source))) s!"invalid class selector projected: {members}"

  let ordered := "class K { ANYTHING; open() {} ANYTHING; close() {} ANYTHING; }"
  check (← projectMatch ordered "class T { close() {} open() {} }").isNone
    "ordinary class run holes lost their source order"

def main : IO Unit := do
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

  methodSubsets

  let selectedWindow ← parseProgram "const first = 1; STMT_LIST; const last = 2;"
  let subjectWindow ← parseProgram "const a = 1; log(); const b = 2;"
  let windowPattern ← IO.ofExcept (Selector.Project.patternWindow selectedWindow.body)
  let windowSubject ← IO.ofExcept (Selector.Project.subjectWindow subjectWindow.body)
  let some _ ← IO.ofExcept (Selector.Match.matchTree windowPattern windowSubject .alpha {}) |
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
  check (Selector.Project.bindingAnchors bindingPattern == #["Anchor"])
    "AST_CONTAINS_BINDING did not expose its unresolved anchor"
  check (failed (Selector.Project.bindAnchors bindingPattern []))
    "unsettled AST_CONTAINS_BINDING anchor was accepted"
  check (failed (Selector.Match.matchTree bindingPattern (.literal (.string "q")) .alpha
      { free := ["Anchor"] }))
    "matcher treated an unresolved binding guard as a normal match"
  let boundPattern ← IO.ofExcept (Selector.Project.bindAnchors bindingPattern [("Anchor", "q")])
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
  check (failed (Selector.Project.bindAnchors bindingPattern [("Anchor", "q"), ("Anchor", "r")]))
    "duplicate settled values let AST_CONTAINS_BINDING choose an arbitrary anchor binding"
  let mixedPattern := Selector.Match.Pattern.listContainsBinding "AlreadyBound" "existing" bindingPattern
  check (Selector.Project.bindingAnchors mixedPattern == #["Anchor"])
    "anchor discovery skipped a deferred guard inside an already-bound list guard"
  let mixedBound ← IO.ofExcept (Selector.Project.bindAnchors mixedPattern [("Anchor", "q")])
  let .listContainsBinding outerAnchor outerBinding inner := mixedBound
    | throw (IO.userError "binding a nested deferred guard dropped its already-bound list wrapper")
  check (outerAnchor == "AlreadyBound" && outerBinding == "existing")
    "binding a nested deferred guard failed to preserve its already-bound list wrapper"
  let some _ ← IO.ofExcept (Selector.Match.matchTree inner referenced .alpha { free := ["Anchor"] })
    | throw (IO.userError "binding a nested deferred guard did not resolve its inner predicate")

  let listSource ← parseProgram "function selected() { setup(); AST_CONTAINS_BINDING(Anchor); }"
  let listPattern ← IO.ofExcept (Selector.Project.pattern (← firstTop listSource))
  let listBound ← IO.ofExcept (Selector.Project.bindAnchors listPattern [("Anchor", "q")])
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
