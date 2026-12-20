module

import EsmSplit.CoreJS.Machine.Machine

open CoreJS

private abbrev raising : World where
  σ := Nat
  init := 0
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun _ s => (.throw (.prim (.str "peer")), s + 1)

/-- The low-fuel premise of the read-window exchange matters even when a peer
never returns. Three ticks expose the throw only in peer-first order. Four
ticks let the discarded read finish; both orders then expose the same throw
with the peer's allocation region and its one host interaction. -/
private def throwingPeer : IO Unit := do
  let env : Env := { vars := [("live", ⟨1, 0⟩)], this := .undef }
  let s : State raising := { initialState raising 2 [] with cells := #[#[], #[⟨some (.bool true), true⟩], #[]] }
  let read : LinkedUnit := (0, .expr (.var "live"), env)
  let peer : LinkedUnit := (1, .opaque 0 [] [] [] .world, env)
  let .fuel := Machine.runUnits 3 [read, peer] s | throw (IO.userError "expected the read to exhaust")
  let check (fuel : Nat) (units : List LinkedUnit) : IO Unit := do
    let .throw (.str "peer") t := Machine.runUnits fuel units s | throw (IO.userError "expected the peer to throw")
    let calls : Nat := t.world.state
    unless calls == 1 && t.region == peer.id + 1 && t.cells == s.cells && t.heap.map Array.size == s.heap.map Array.size do
      throw (IO.userError "wrong throw state after exchanging the read")
  check 3 [peer, read]
  check 4 [read, peer]
  check 4 [peer, read]

/-- Finish the seed first: at low fuel it would otherwise mask the two
statements whose order is being compared. -/
private def afterSeed : IO Unit := do
  let data : RegExpData := ⟨"a", ""⟩
  let p := Program.single [.decl .const "seed" (.num 7), .expr (.var "seed"), .decl .const "token" (.regexp data)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [seed, read, alloc] := unitsOf linked | throw (IO.userError "expected three linked rows")
  let .ok () s := Machine.runUnits 4 [seed] ready | throw (IO.userError "seed did not finish")
  for rows in [[read, alloc], [alloc, read]] do
    for fuel in [2, 3] do
      let .fuel := Machine.runUnits fuel rows s | throw (IO.userError "crossing finished below four ticks")
    let .ok () t := Machine.runUnits 4 rows s | throw (IO.userError "crossing exhausted at four ticks")
    let .ok (.num 7) _ := readVar read.env "seed" t | throw (IO.userError "lost the seeded value")
    let .ok (.obj a) _ := readVar alloc.env "token" t | throw (IO.userError "missing allocation")
    unless t.region == 0 && a.region == alloc.id + 1 && (t.objAt a).bind Obj.regexp == some data do
      throw (IO.userError "wrong allocation after crossing")

/-- Start after the seed so its own budget cannot mask the reader's. Each
observed throw records the peer's single world interaction and its region. -/
private def mixedWindow : IO Unit := do
  let p := Program.single [.decl .const "seed" (.num 7), .expr (.var "seed"),
    .expr (.seq (.num 0) (.var "seed")), .opaque 0 [] [] [] .world]
  let .ok linked ready := link p (initialState raising p.regions []) | throw (IO.userError "link failed")
  let [seed, bare, padded, peer] := unitsOf linked | throw (IO.userError "missing mixed rows")
  let .ok () s := Machine.runUnits 4 [seed] ready | throw (IO.userError "seed did not finish")
  let .ok (.num 7) _ := readVar bare.env "seed" s | throw (IO.userError "seed is not live")
  let exhaust (n : Nat) (rows : List LinkedUnit) : IO Unit := do
    let .fuel := Machine.runUnits n rows s | throw (IO.userError "expected a reader to exhaust")
  let checkThrow (n : Nat) (rows : List LinkedUnit) : IO Unit := do
    let .throw (.str "peer") t := Machine.runUnits n rows s | throw (IO.userError "expected the peer throw")
    let calls : Nat := t.world.state
    unless calls == 1 && t.region == peer.id + 1 && t.cells == s.cells && t.heap.map Array.size == s.heap.map Array.size do
      throw (IO.userError "wrong effects at the peer throw")
  for order in [[bare, padded], [padded, bare]] do
    for n in [:7] do exhaust n (order ++ [peer])
    for n in [3, 4, 6, 7] do checkThrow n (peer :: order)
    checkThrow 7 (order ++ [peer])
  for n in [4, 6] do checkThrow n [bare, bare, peer]

public def main : IO Unit := do
  throwingPeer
  afterSeed
  mixedWindow
