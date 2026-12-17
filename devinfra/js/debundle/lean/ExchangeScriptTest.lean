module

import EsmSplit.CoreJS.ExchangeScript

open CoreJS CoreJS.ExchangeScript

private def unit (id : Nat) : LinkedUnit :=
  (id, .expr .null, {vars := [], this := .undef})

public def main : IO Unit := do
  let before := [unit 10, unit 20, unit 30]
  -- A suffix with duplicate IDs cannot supply a missing prefix occurrence.
  let tail := [unit 20, unit 10, unit 20]
  for target in [before.reverse, before, before.tail, [unit 20, unit 20, unit 10]] do
    unless scriptFor (before ++ tail) (target ++ tail) == scriptFor before target do
      throw (IO.userError "the common tail changed the insertion script")
  -- Refuse (10,20). The next pair (10,30) is accepted only with 20
  -- already ahead of it. Its swap then exposes (20,30) for refusal.
  let replay := diagnoseWith (fun pre a b =>
    pre.map LinkedUnit.id == [20] && a.id == 10 && b.id == 30) before
  unless replay [0, 1, 0] == some (3, #[(10, 20), (20, 30)]) do
    throw (IO.userError "wrong refusal order or prefix after a refused exchange")
  unless replay [] == some (0, #[]) do
    throw (IO.userError "empty script should have an empty inventory")
  for script in [[2], [3], [0, 2]] do
    unless (replay script).isNone do
      throw (IO.userError "invalid pair produced a partial inventory")
