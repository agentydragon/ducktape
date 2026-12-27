module

import CoreJS.Machine.Basic

open CoreJS

/-- The middle module spells its import `seed`, but reads the allocation's
cell. Looking only at the first and last read would move the allocation
across a temporal-dead-zone throw. -/
public def main : IO Unit := do
  let read := Stmt.expr (.var "seed")
  let data : RegExpData := ⟨"a", ""⟩
  let outer : Module := ⟨"outer", [], [(0, .decl .const "seed" (.num 7)), (1, read),
    (3, read), (4, .decl .const "token" (.regexp data))],
    [{ publicName := "token", localName := "token" }]⟩
  let inner : Module := ⟨"inner", [⟨"outer", [{ imported := "token", localName := "seed" }]⟩], [(2, read)], []⟩
  let p : Program := ⟨"inner", [inner, outer]⟩
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [seed, first, last, pivot, middle] := unitsOf linked | throw (IO.userError "missing linked rows")
  let some dest := pivot.env.vars.lookup "token" | throw (IO.userError "missing allocation cell")
  unless middle.env.vars.lookup "seed" == some dest && first.env.vars.lookup "seed" != some dest do
    throw (IO.userError "expected the middle import alone to point at token")

  let source (m : LinkedUnit) := [seed, first, m, last, pivot]
  let moved (m : LinkedUnit) := [seed, pivot, first, m, last]
  let .throw (.error .reference _) stopped := Machine.runUnits 8 (source middle) ready
    | throw (IO.userError "expected the middle read to throw a reference error")
  unless stopped.region == middle.id + 1 && stopped.cellAt dest == some ⟨none, false⟩ do
    throw (IO.userError "expected an uninitialized token at the throw site")
  let check (rows : List LinkedUnit) : IO Unit := do
    let .ok () s := Machine.runUnits 8 rows ready | throw (IO.userError "expected normal completion")
    let .ok (.num 7) _ := readVar first.env "seed" s | throw (IO.userError "lost the live seed")
    let .ok (.obj a) _ := readVar middle.env "seed" s | throw (IO.userError "import missed the allocation")
    unless a.region == pivot.id + 1 && (s.objAt a).bind Obj.regexp == some data do
      throw (IO.userError "unexpected token allocation")
  check (moved middle)

  -- Change only the middle row's environment; both schedules now finish.
  let same : LinkedUnit := (middle.id, middle.stmt, first.env)
  check (source same)
  check (moved same)

  -- The bare head finishes at four ticks; the later padded read needs seven.
  -- The uninitialized import throws as soon as it runs, so the order matters.
  let padded : LinkedUnit := (last.id, .expr (.seq (.num 0) (.var "seed")), last.env)
  let checkThrow (n : Nat) (rows : List LinkedUnit) : IO Unit := do
    let .throw (.error .reference _) t := Machine.runUnits n rows ready
      | throw (IO.userError "expected the uninitialized import to throw")
    unless t.region == middle.id + 1 && t.cellAt dest == some ⟨none, false⟩ do
      throw (IO.userError "expected the middle import's throw state")
  for n in [4, 5, 6] do
    let .fuel := Machine.runUnits n [seed, first, padded, middle] ready
      | throw (IO.userError "expected the later padded read to exhaust")
    checkThrow n [seed, first, middle]
    checkThrow n [seed, middle, first, padded]
  checkThrow 7 [seed, first, padded, middle]
  checkThrow 7 [seed, middle, first, padded]
