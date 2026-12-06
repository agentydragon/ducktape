import Selector.Match

open Selector.Match Selector.Alpha Selector.Align

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def pattern := Pattern.node .statement "call" [] none none false #[
  .item (.identifier .reference "fn"), .gap, .item (.identifier .reference "arg"),
  .item (.identifier .reference "arg")]

private def subject := Subject.node .statement "call" [] #[
  .identifier .reference "f", .identifier .reference "x", .identifier .reference "y",
  .identifier .reference "y"]

def main : IO Unit := do
  let some result := matchTree pattern subject .alpha { free := ["fn", "arg"] } |
    throw (IO.userError "matching with gap failed")
  check (result.seen.lookup "fn" == some (some "f")) "callee not recorded"
  check (result.seen.lookup "arg" == some (some "y")) "backtracking binding not recorded"
  check ((matchTree pattern subject .exact {}).isNone) "exact mode alpha-renamed"
  let hole := Pattern.any .expression
  check ((matchTree hole (.node .statement "return" [] #[]) .alpha {}).isNone)
    "expression hole matched a statement"
  let literal := Pattern.identifier .literal "open"
  check ((matchTree literal (.identifier .literal "close") .alpha {}).isNone)
    "property name alpha-renamed"
