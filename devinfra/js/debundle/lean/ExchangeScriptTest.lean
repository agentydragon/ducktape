module

import EsmSplit.CoreJS.ExchangeScript

open CoreJS CoreJS.ExchangeScript

private def unit (id : Nat) : LinkedUnit :=
  (id, .expr .null, {vars := [], this := .undef})

private def checkPlan (p : Plan) (expected : List Nat) : IO Unit := do
  unless p.toList == expected && p.length == expected.length do
    throw (IO.userError s!"wrong exchange sequence, expected {expected}")
  for n in [:expected.length + 2] do
    unless p.take n == expected.take n && (p.drop n).toList == expected.drop n do
      throw (IO.userError s!"wrong lookahead or remainder at {n} in {expected}")

private def storedEntries : Plan → Nat
  | .ofList indices => indices.length
  | .run _ _ tail => 1 + storedEntries tail

private def checkFirstExchange : IO Unit := do
  -- Stop at the first pair after two positions of lookahead. The unvisited
  -- 8,127 positions should still occupy only 127 insertion runs.
  let units := (List.range 128).map unit
  let some p := planFor units units.reverse
    | throw (IO.userError "refused a reversal")
  let some (i, rest) := p.uncons
    | throw (IO.userError "missing first exchange")
  unless p.take 2 == [126, 125] && i == 126 && rest.length == 8127 && storedEntries rest == 127 do
    throw (IO.userError "wrong or expanded remainder after first exchange")

public def main : IO Unit := do
  let before := [unit 10, unit 20, unit 30]
  checkFirstExchange
  let rotated := [unit 30, unit 10, unit 20]
  let repeated := [unit 10, unit 20, unit 10]
  for (src, dst, expected) in [(before, rotated, [1, 0]), (rotated, before, [0, 1]),
      (before, before.reverse, [1, 0, 1]), (before, before, []),
      (repeated, [unit 10, unit 10, unit 20], [1])] do
    let some p := planFor src dst
      | throw (IO.userError "refused an ID permutation")
    checkPlan p expected
  for dst in [before.tail, before ++ [unit 10], repeated, [unit 30, unit 20, unit 20]] do
    unless (planFor before dst).isNone do
      throw (IO.userError "accepted mismatched ID multiplicities")
  -- Supplied positions remain unchecked until replay.
  checkPlan (.ofList [9, 0, 9]) [9, 0, 9]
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
