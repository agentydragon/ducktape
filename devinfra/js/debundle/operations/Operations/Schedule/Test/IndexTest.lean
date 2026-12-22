module

public import Operations.Schedule.Index

public section

open ScheduleFrontier

/-- A downstream consumer can use coverage as a proof. It must still
supply the current-prefix exchange rule and the initial schedule property. -/
theorem ScheduleFrontier.indexedTransfer {x : ScheduleIndex} {effect : Nat → Effect}
    {P : List Nat → Prop} (ok : x.validate effect = true)
    (step : x.Coverage → Closed effect x.rank P) (start : P x.source) : P x.target := by
  obtain ⟨cover, scanned⟩ := ScheduleIndex.checked ok
  exact transferOfScan cover.perm cover.ordered scanned (step cover) start

private def sparse (i : Nat) := 2 ^ 100 + 3001 * i

private def effects (code i : Nat) : Effect :=
  match code / 5 ^ i % 5 with
  | 0 => none
  | 1 => some ⟨[], []⟩
  | 2 => some ⟨[0], []⟩
  | 3 => some ⟨[], [0]⟩
  | _ => some ⟨[0], [0]⟩

private def orders : Nat → List (List Nat)
  | 0 => [[]]
  | n+1 => (orders n).flatMap fun xs => (List.range (n+1)).map fun j =>
    xs.take j ++ n :: xs.drop j

/-- Quadratic construction only for generating small test inputs. -/
private def fixture (ids : List Nat) : ScheduleIndex :=
  let src := List.range ids.length
  ⟨(src.map sparse).toArray, (ids.map sparse).toArray,
    (src.map fun i => ids.idxOf i).toArray, ids.toArray⟩

private def controls : IO Unit := do
  let swap := ScheduleIndex.ofKeys [sparse 0, sparse 1] [sparse 1, sparse 0]
  let identical := fun _ : Nat => some (Access.mk [0] [])
  unless (fixture []).validate identical && (fixture [0]).validate identical &&
      swap.validate identical do throw (IO.userError "sparse keys or identical reads")
  let keys := swap.sourceKeys
  let bad : List ScheduleIndex := [
    ScheduleIndex.ofKeys [sparse 0, sparse 1] [sparse 0, sparse 2],
    {swap with targetKeys := #[sparse 1]},
    {swap with targetKeys := #[sparse 1, sparse 1]},
    {swap with targetKeys := keys},
    {swap with forward := #[0, 1]},
    {swap with inverse := #[1, 1]},
    {swap with forward := #[2, 2], inverse := #[2, 2]},
    {swap with forward := #[], inverse := #[]},
    ⟨#[1, 1], #[1, 1], #[1, 0], #[1, 0]⟩]
  for x in bad do
    if x.validate identical then throw (IO.userError "bad identity or slot witness")

private def differential : IO Unit := do
  let mut total := 0
  let mut passed := 0
  for n in [:5] do
    for ids in orders n do
      let x := ScheduleIndex.ofKeys ((List.range n).map sparse) (ids.map sparse)
      unless x.forward == (fixture ids).forward && x.inverse == ids.toArray do
        throw (IO.userError "wrong slot permutations")
      for code in [:5^n] do
        let effect := effects code
        let got := x.validate effect
        let want := validate effect x.rank (List.range n) ids
        unless got == want do throw (IO.userError s!"differential: {ids} {code}")
        total := total + 1
        if got then passed := passed + 1
  unless total == 15806 do throw (IO.userError s!"unexpected count: {total}")
  IO.println s!"differential: {total} schedules, {passed} accepted"

/-- Group alternating owners. Each row reads a common seed and writes a
distinct key. A read of row 2's key by row 1 must block their reversal. -/
private def grouped (n : Nat) : IO Unit := do
  let src := List.range n
  let half := n / 2
  let inverse := src.map fun j => if j < half then 2*j else 2*(j-half)+1
  let forward := src.map fun i => i/2 + (i%2)*half
  let x : ScheduleIndex := ⟨(src.map sparse).toArray, (inverse.map sparse).toArray,
    forward.toArray, inverse.toArray⟩
  let effect := fun i => some (Access.mk [0] [i+1])
  unless x.validate effect do throw (IO.userError "independent rows")
  let hazard := fun i => if i == 1 then some (Access.mk [3] []) else effect i
  if x.validate hazard then throw (IO.userError "crossed read of row 2's write")

def main : IO Unit := do
  controls
  differential
  for n in [256, 512, 1024] do grouped n

end
