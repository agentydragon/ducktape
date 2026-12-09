module

import EditorInit.Deployment
import EditorInit.Page
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def objectCtor : Expr := .prim (.globalRef "Object") []
private def basePrototype : Expr := .get (.var "Base") (.str "prototype")
private def childPrototype : Expr := .get (.var "Child") (.str "prototype")
private def prototypeOf (value : Expr) : Expr := .prim .getPrototypeOf [value]

private def expect (actual expected : Expr) (label : String) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def base : Stmt :=
  .decl .const "Base" (.derived (.fixed "Base") false objectCtor
    [.field false (.str "initialized") (.bool true),
      .field true (.str "marker") (.str "base")] none)

private def derivedInstance : Program := .single [
  base,
  .decl .const "Child" (.derived (.fixed "Child") false (.var "Base") [] none),
  .decl .const "argument" (.obj [.init (.str "argumentOnly") (.bool true)]),
  .decl .const "instance" (.new (.var "Child") [.var "argument"]),
  expect (prototypeOf (.var "Base")) objectCtor "Base lost its constructor parent",
  expect (prototypeOf basePrototype) (.get objectCtor (.str "prototype"))
    "Base.prototype lost Object.prototype",
  expect (prototypeOf (.var "instance")) childPrototype "super construction lost the new target",
  expect (prototypeOf childPrototype) basePrototype "Child.prototype lost the base prototype",
  expect (.get (.var "instance") (.str "argumentOnly")) .undef "Object returned the argument",
  expect (.get (.var "instance") (.str "initialized")) (.bool true) "derived field was skipped",
  expect (.get (.var "Child") (.str "marker")) (.str "base") "class lost an inherited static field"]

def main : IO Unit := do
  let world := EditorInit.page "https://example.test" {}
  match runProgram world [] 1000 derivedInstance with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Object heritage evaluation did not complete")
  let inheritedStatic := Program.single [base, .expr (.get (.var "Base") (.str "keys"))]
  match runProgram world [] 1000 inheritedStatic with
  | .unknown (.model "property lookup reaches the host Object constructor") _ => pure ()
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "inherited host static lookup did not stop")

end
