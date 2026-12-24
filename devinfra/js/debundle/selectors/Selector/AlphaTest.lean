module

import Selector.Alpha

public section

open Selector.Alpha

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  let initial : State := { free := ["external"] }
  let some outer := binding initial "x" "a" .alpha | throw (IO.userError "outer binding")
  check ((reference outer "x" "a" .alpha).isSome) "visible binding rejected"
  check ((reference outer "x" "b" .alpha).isNone) "inconsistent reference accepted"
  check ((binding outer "other" "a" .alpha).isNone) "bijection violated"
  let inner := push outer .lexical
  let some shadow := binding inner "x" "b" .alpha | throw (IO.userError "shadow")
  check ((reference shadow "x" "b" .alpha).isSome) "shadowed binding not visible"
  check ((reference (pop shadow) "x" "a" .alpha).isSome) "outer binding did not return"
  let some hoisted := binding { inner with inVar := true } "v" "c" .alpha |
    throw (IO.userError "var declaration")
  check ((reference (pop hoisted) "v" "c" .alpha).isSome) "var did not hoist"
  let some known := prebind initial "external" "k" | throw (IO.userError "prebind")
  check ((reference known "external" "k" .alpha).isSome) "prebound identifier was rejected"
  check ((reference initial "x" "a" .alpha).isSome) "alpha-renamed identifier was rejected"
  let first := push initial .function_
  let some first := reference first "external" "a" .alpha | throw (IO.userError "free reference")
  let second := push (pop first) .function_
  let some second := reference second "external" "b" .alpha | throw (IO.userError "second free reference")
  check ((freeBindings second).isEmpty) "inconsistent free binding was reported"

end
