module

import Checker.Machine.Compose
import Checker.Startup.Transfer
import Checker.Schedule
import Checker.Schedule.Prepare
import EsmSplit.CoreJS.ExchangeScript

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def prior : Nat × Stmt := (0,.decl .const "first" (.num 7))
private def r : Nat × Stmt := (1,.decl .const "r" (.obj [.init (.str "x") (.num 3)]))
private def m : Nat × Stmt := (2,.decl .const "marker" (.bool true))
private def names := [("first","first"),("r","r"),("marker","marker")]
private def source (p : Nat × Stmt) := Program.mk "entry" [⟨"entry",[],[p,r,m],names⟩]
private def target (p : Nat × Stmt) := Program.mk "entry" [
  ⟨"provider",[],[p,m],[("first","first"),("marker","marker")]⟩,
  ⟨"entry",[⟨"provider",[("first","first"),("marker","marker")]⟩],[r],names⟩]

/-- A reordered allocation and read must agree at the cut. The opaque
conditional can branch, and two independent writes after it can move. -/
private def mixedCut (rhs : Expr) : IO Unit := do
  let get := (3,Stmt.decl .const "snapshot" rhs)
  let barrier := (4,Stmt.ite (.var "marker") (.expr (.num 1)) (.expr (.num 2)))
  let a := (5,Stmt.decl .const "a" (.num 7))
  let b := (6,Stmt.decl .const "b" (.num 8))
  let program := fun body => Program.mk "entry" [⟨"entry",[],body,names ++ [("a","a"),("snapshot","snapshot")]⟩]
  let p := program [prior,r,get,m,barrier,a,b]
  let q := program [prior,m,r,get,barrier,b,a]
  let bad := program [prior,m,get,r,barrier,b,a]
  for (x,y) in [(p,q),(q,p)] do
    let pair ← IO.ofExcept (checkProbePair x y)
    let .exchanged _ none verdict@(.machine cert) ← IO.ofExcept (checkLinkedMove [] pair true)
      | throw (IO.userError "lost computed prefix across opaque row")
    unless verdict.strength == .allOutcomes do throw (IO.userError "mixed cut received preview evidence")
    have _all := cert.run
    let .ok () _ := Machine.runProgram World.probe [] 64 x | throw (IO.userError "mixed cut did not finish")
  let changed ← IO.ofExcept (checkProbePair p bad)
  if (checkLinkedMove [] changed true).isOk then throw (IO.userError "read moved before its allocation")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 64 bad
    | throw (IO.userError "expected uninitialized receiver")

/-- The alias still reads the lexical cell established after the branch,
even when another declaration separates the read from its writer. -/
private def reachedBindings : IO Unit := do
  for branch in [false,true] do
    for addPad in [false,true] do
      let barrier := (1,Stmt.ite (.var "flag") (.expr (.num 1)) (.expr (.num 2)))
      let pre : List (Nat × Stmt) := [(0,.decl .const "flag" (.bool true))] ++
        (if branch then [barrier] else []) ++ [(2,.decl .const "seed" (.num 7))] ++
        (if addPad then [(3,.decl .const "pad" (.num 0))] else [])
      for (rhs,peer) in [(Expr.var "seed", Expr.num 42),(.arr [.var "seed"],.arr [.var "seed"]),
          (.arr [.var "seed"],.num 42)] do
        let a := (4,Stmt.decl .const "alias" rhs)
        let b := (5,Stmt.decl .const "spare" peer)
        let program := fun tail => Program.mk "entry" [⟨"entry",[],pre ++ tail,[("alias","alias"),("spare","spare")]⟩]
        for reverse in [false,true] do
          let x := program (if reverse then [b,a] else [a,b])
          let y := program (if reverse then [a,b] else [b,a])
          let pair ← IO.ofExcept (checkProbePair x y)
          let .ok () left := Machine.runProgram World.probe [] 64 x | throw (IO.userError "source failed")
          let .ok () right := Machine.runProgram World.probe [] 64 y | throw (IO.userError "candidate failed")
          unless (StateMatch.probe left right).isSome do throw (IO.userError "state mismatch")
          let .exchanged _ none (.machine _) ← IO.ofExcept (checkLinkedMove [] pair true)
            | throw (IO.userError "missing machine proof for independent reads")
        let late := program [b,a]
        let early : Program := ⟨"entry",[⟨"entry",[],a :: pre ++ [b],[("alias","alias"),("spare","spare")]⟩]⟩
        let pair ← IO.ofExcept (checkProbePair late early)
        if (checkLinkedMove [] pair true).isOk then throw (IO.userError "crossed the alias supplier")
        let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 64 early
          | throw (IO.userError "missing TDZ failure")

/-- The exact fold reaches the conditional at different positions. Only
the complete permutation of the two declarations can leave the residual. -/
private def asymmetricCut : IO Unit := do
  let extra := (3,Stmt.decl .const "copy" (.var "first"))
  let missing := Stmt.expr (.get (.obj []) (.str "missing"))
  let branch := (4,Stmt.ite (.var "marker") missing missing)
  let program := fun tail => Program.mk "entry" [⟨"entry",[],prior :: tail,names⟩]
  let a := program [r,m,extra,branch]
  let b := program [m,r,branch,extra]
  for (x,y) in [(a,b),(b,a)] do
    let pair ← IO.ofExcept (checkProbePair x y)
    let rows := OrderedMachine.scheduleRows pair
    let some cuts := Compose.scanPair [] pair.before.ready rows.before.units rows.after.units false
      | throw (IO.userError "missing aligned cut")
    for pending in [cuts.left.rest,cuts.right.rest] do
      unless (pending.map LinkedUnit.id).mergeSort == [3,4] do
        throw (IO.userError "lost an occurrence pending on only one side")
    let .ok () left := Machine.runProgram World.probe [] 64 x | throw (IO.userError "source failed")
    let .ok () right := Machine.runProgram World.probe [] 64 y | throw (IO.userError "candidate failed")
    unless (StateMatch.probe left right).isSome do throw (IO.userError "cut changed state")

/-- The large permutation and the two allocations share a single input
cell. A dependency inside the second interval must still be checked. -/
private def mixedIntervals : IO Unit := do
  let start : List (Nat × Stmt) := [(0,.decl .const "flag" (.bool true)),
    (1,.ite (.var "flag") (.expr (.num 1)) (.expr (.num 2))), (2,.decl .const "seed" (.num 7))]
  let copies := (List.range 128).map fun i => (i+5,Stmt.decl .const s!"copy{i}" (.var "seed"))
  let a := (3,Stmt.decl .const "a" (.arr [.var "seed"]))
  let program := fun tail => Program.mk "entry" [⟨"entry",[],start ++ tail,[("b","b")]⟩]
  for name in ["seed","a"] do
    let b := (4,Stmt.decl .const "b" (.arr [.var name]))
    let p := program (copies ++ [a,b])
    let q := program (copies.reverse ++ [b,a])
    for (x,y) in [(p,q),(q,p)] do
      let pair ← IO.ofExcept (checkProbePair x y)
      let exact := match checkLinkedMove [] pair true with
        | .ok (.exchanged _ none (.machine _)) => true
        | _ => false
      unless exact == (name == "seed") do throw (IO.userError "incorrect mixed allocation dependency")

/-- One reached read across an allocation, alone and inside a longer
rotation. Its own receiver is never an independent neighbor. -/
private def negatedField : IO Unit := do
  let box := (0,Stmt.decl .const "box" (.obj [.init (.str "flag") (.bool true)]))
  let copy := (1,Stmt.decl .const "copy" (.var "box"))
  let invert := (2,Stmt.decl .const "inverted" (.unary .not (.get (.var "copy") (.str "flag"))))
  let other := (3,Stmt.decl .const "other" (.obj []))
  let tail := (4,Stmt.decl .const "tail" (.num 0))
  let program := fun rest => Program.mk "entry" [⟨"entry",[],box :: rest,[("inverted","inverted")]⟩]
  for peers in [[other],[other,tail]] do
    let p := program (copy :: invert :: peers)
    let q := program (copy :: peers ++ [invert])
    for (a,b) in [(p,q),(q,p)] do
      let _ ← IO.ofExcept (MachineFamily.check a b)
    let bad := program (invert :: copy :: peers)
    let pair ← IO.ofExcept (checkProbePair p bad)
    if (checkLinkedMove [] pair true).isOk then throw (IO.userError "negation read before its receiver")
    let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 64 bad
      | throw (IO.userError "expected uninitialized alias")

/-- Equal IDs before a barrier need not mean equal stores or budgets. A
promised read costs more than the following literal. A failed comparison
must leave each scan with its own value, threshold and world requirement. -/
private def partialAgreement : IO Unit := do
  let program (host : Bool) := Program.single [
    .decl .const "angle" (if host then .get (.prim (.globalRef "Math") []) (.str "PI") else .num 7),
    .decl .const "flag" (.bool true),
    -- No budget covers an inherited lookup.
    .ite (.var "flag") (.expr (.get (.obj []) (.str "missing"))) (.expr (.num 2))]
  let world := HostPremises.ecmascript.specialize World.probe
  for (left,right) in [(true,true),(true,false),(false,true)] do
    let pair ← IO.ofExcept (checkProbePair (program left) (program right))
    let rows := OrderedMachine.scheduleRows pair
    let ready := pair.before.ready
    let some cuts := Compose.scanPair [.ecmascript] ready rows.before.units rows.after.units false
      | throw (IO.userError "missing partial budgets")
    let check {us} (front : Compose.Front (Compose.Budget [.ecmascript]) ready us) (host : Bool) : IO Unit := do
      unless front.done.map LinkedUnit.id == [0,1] && front.rest.map LinkedUnit.id == [2] do
        throw (IO.userError "lost the conditional at the partial cut")
      if (Compose.prefix? [.ecmascript] ready us).isSome then
        throw (IO.userError "accepted an incomplete prefix as a full budget")
      let ⟨used,budget⟩ := front.budget
      unless used == host do throw (IO.userError "wrong host requirement at the partial cut")
      let start := linkState world [] ready
      let .fuel := Machine.runUnits (budget.threshold - 1) front.done start
        | throw (IO.userError "partial budget overestimated the fuel threshold")
      let .ok () reached := Machine.runUnits budget.threshold front.done start
        | throw (IO.userError "partial budget underestimated the fuel threshold")
      let some cell := front.done.head?.bind (·.env.vars.lookup "angle") | throw (IO.userError "no angle binding")
      let expected := if host then StableIntrinsic.standardMathPI.property.value.val else Val.num 7
      unless (reached.cellAt cell).bind Binding.value == some expected &&
          (budget.next.cellAt cell).bind Binding.value == some expected do
        throw (IO.userError "partial budget used the other order's store")
    check cuts.left left
    check cuts.right right

/-- The exact prefix stops at a conditional. A later swap can use the
binding established after it, but cannot read the registry before its
initializer. The setter call stays in the common suffix. -/
private def interruptedRegistry : IO Unit := do
  let flag := (0, Stmt.decl .const "flag" (.bool true))
  -- The prototype lookup keeps the branch outside the host-free law.
  let barrier := (1, Stmt.ite (.var "flag") (.expr (.get (.obj []) (.str "missing"))) (.expr (.num 2)))
  let seed := (2, Stmt.decl .const "seed" (.num 7))
  let registry : List (Nat × Stmt) := [
    (3,.decl .let_ "cell" .null),
    (4,.funDecl (.mk (.fixed "set") .normal false ["x"] [.expr (.assign (.var "cell") (.var "x"))])),
    (5,.funDecl (.mk (.fixed "get") .normal false [] [.ret (.var "cell")]))]
  let call := (6, Stmt.expr (.call (.var "set") [.num 1]))
  let pad := (List.range 256).map fun i => (i+10, Stmt.decl .const s!"pad{i}" (.bool false))
  for early in [true,false] do
    let pre := [flag] ++ (if early then barrier :: pad else pad ++ [barrier]) ++ [seed]
    let program := fun body => Program.mk "entry" [⟨"entry",[],pre ++ body ++ [call],[("get","get")]⟩]
    for key in ["seed","cell"] do
      let copy := (7, Stmt.decl .const "copy" (.var key))
      let p := program (registry ++ [copy])
      let q := program (copy :: registry)
      let pair ← IO.ofExcept (checkProbePair p q)
      let rows := OrderedMachine.scheduleRows pair
      let some cuts := Compose.scanPair [] pair.before.ready rows.before.units rows.after.units false
        | throw (IO.userError "missing interrupted prefix")
      for front in [cuts.left.rest,cuts.right.rest] do
        unless front.head?.map LinkedUnit.id == some 1 do
          throw (IO.userError "the conditional must be the first pending row")
      let result := checkLinkedMove [] pair true
      if key == "seed" then
        let .ok (.exchanged _ none (.machine _)) := result
          | throw (IO.userError "lost the initialized binding after the conditional")
      else if result.isOk then
        throw (IO.userError "accepted a read before registry initialization")

public def main : IO Unit := do
  partialAgreement
  interruptedRegistry
  negatedField
  mixedIntervals
  asymmetricCut
  reachedBindings
  let member := Expr.get (.var "r") (.str "x")
  mixedCut member
  mixedCut (.binary .add member (.num 3))
  let check (width : Nat) (p q : Program) : IO Unit := do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let plan := ExchangeScript.scriptFor rows.before.units rows.after.units
    unless plan == some [width] do
      throw (IO.userError "unexpected record exchange position")
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral (.machine _) := checked.proof
      | throw (IO.userError "nonempty-prefix record exchange lost its unconditional machine route")
    let work := MachineFamily.prepare pair rows
    let ⟨empty,_,exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    let some saved := Compose.check? work boundary | throw (IO.userError "missing prefix witness")
    have _ := saved.checked.before World.probe trivial []
    if (Compose.check? work (Thunk.mk fun _ => none)).isSome then throw (IO.userError "lost boundary gate")
    if width != 1 then return
    have same := (Res.ok.inj ((link_from_probe pair.before World.probe []).symm.trans pair.before.equation)).2
    for us in [work.left,work.right] do
      let [head,_,_] := us | throw (IO.userError "wrong prefix length")
      let some cell := head.env.vars.lookup "first" | throw (IO.userError "missing prefix destination")
      let .fuel := Machine.runUnits 3 [head] pair.before.ready | throw (IO.userError "prefix finished too early")
      let .ok () mid := Machine.runUnits 4 [head] pair.before.ready | throw (IO.userError "prefix failed")
      let some budget := MachinePrefix.prefixBudget? pair.before.ready [head]
        | throw (IO.userError "missing prefix budget")
      let other := linkState World.probe [] budget.next
      let .isTrue cost := decEq budget.threshold 4 | throw (IO.userError "wrong prefix budget")
      have _first : Machine.runUnits 4 [head] pair.before.ready = .ok () other := by
        simpa [same, cost, other] using budget.run 4 World.probe trivial []
      let .fuel := Machine.runUnits 11 us pair.before.ready | throw (IO.userError "early full run")
      let .ok () last := Machine.runUnits 12 us pair.before.ready | throw (IO.userError "full run failed")
      for state in [mid,other,last] do
        unless (state.cellAt cell).bind Binding.value == some (.num 7) do throw (IO.userError "lost prefix write")
  check 1 (source prior) (target prior)
  check 1 (target prior) (source prior)
  let refused (p q : Program) := do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    -- Exercise the cut before the standalone check can reject changed captures.
    if (Compose.compareOrders? [] pair.before.ready rows.before.units rows.after.units).isSome then
      throw (IO.userError "shared a changed or unfinished declaration")
    let work := MachineFamily.prepare pair rows
    let ⟨empty,_,exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    if (Compose.check? work boundary).isSome then throw (IO.userError "accepted mismatched prefix")
  refused (source prior) (target (0,.decl .const "first" (.num 8)))
  let late : Nat × Stmt := (0,.decl .const "first" (.var "marker"))
  refused (source late) (target late)

  -- Each module sees a different scope; the common declarations still write
  -- the same cells. Vary the displacement so no fixed head count can pass.
  for width in [2,4] do
    let pre : List (Nat × Stmt) := (List.range width).map fun i =>
      (i+10, .decl .const s!"seed{i}" (.str "seed"))
    let exports := [("r","r"),("marker","marker")]
    let single : Program := ⟨"entry",[⟨"entry",[],pre ++ [r,m],exports⟩]⟩
    let extracted : Program := ⟨"entry",[
      ⟨"provider",[],pre ++ [m],[("marker","marker")]⟩,
      ⟨"entry",[⟨"provider",[("marker","marker")]⟩],[r],exports⟩]⟩
    check width single extracted
    check width extracted single

  -- After a long shared prefix, move the allocation past three rows.
  -- Replacing just one of them with a read of r must block the move.
  let pad : List (Nat × Stmt) := (List.range 100).map fun i => (i+10, .decl .const s!"pad{i}" (.num 1))
  let long := fun tail => Program.mk "entry" [⟨"entry",[],pad ++ [prior] ++ tail,names⟩]
  for (rhs, safe) in [(Expr.bool false, true), (.var "r", false)] do
    let peers : List (Nat × Stmt) := [m, (3,.decl .const "n" rhs), (4,.decl .const "z" (.num 3))]
    let pair ← IO.ofExcept (checkProbePair (long (r :: peers)) (long (peers ++ [r])))
    let rows := OrderedMachine.scheduleRows pair
    let us := rows.before.units
    let vs := rows.after.units
    unless (Compose.compare? pair.before.ready us vs).isSome == safe do
      throw (IO.userError "wrong verdict after the common prefix")
    unless (MachineExchange.checkStepsFor (LinkedExchange.step? pair.before.ready) us vs
        (some [101,102,103])).isOk == safe do
      throw (IO.userError "wrong crossing after the common prefix")

  -- All 24 permutations mix a fresh record, array, literal and a live
  -- multiplication. Exactly half preserve the supplier in both directions.
  let array : Nat × Stmt := (2, .decl .const "array" (.arr [.str "a"]))
  let product : Nat × Stmt := (3, .decl .const "product" (.binary .mul (.num 2) (.var "first")))
  let choices := [prior, r, array, product]
  let program := fun body => Program.mk "entry" [⟨"entry",[],body,[("product","product")]⟩]
  for a in choices do
    for b in choices.filter (·.1 != a.1) do
      for c in choices.filter (fun c => c.1 != a.1 && c.1 != b.1) do
        let some d := choices.find? (fun d => ![a.1,b.1,c.1].contains d.1)
          | throw (IO.userError "missing remaining declaration")
        let order := [a,b,c,d]
        let ids := order.map Prod.fst
        let safe := ids.idxOf 0 < ids.idxOf 3
        for (p,q) in [(program choices,program order),(program order,program choices)] do
          let pair ← IO.ofExcept (checkProbePair p q)
          let rows := OrderedMachine.scheduleRows pair
          let left := rows.before.units
          let right := rows.after.units
          let some slots := Schedule.inventory? left right | throw (IO.userError "missing inventory")
          let some expected := ExchangeScript.scriptFor left right | throw (IO.userError "missing reference word")
          for base in [0,17] do
            let word := slots.plan base
            unless word.toList == expected.map (base + ·) do
              throw (IO.userError s!"different crossing order at {ids}, offset {base}")
            unless (SuspendExchange.outstanding base word).toList == expected do
              throw (IO.userError s!"lost an outstanding crossing at {ids}, offset {base}")
          let hit := Compose.inferRuns? [.ecmascript] pair.before.ready rows.before.units rows.after.units
          if hit.any (·.fst) then throw (IO.userError "unrelated promises restricted pure arithmetic")
          unless hit.isSome == safe do throw (IO.userError s!"wrong mixed permutation {ids}")
          if safe && ids != [0,1,2,3] then
            let accepted ← IO.ofExcept (checkLinkedMove [] pair true)
            let .behavioral (.machine _) := accepted.proof
              | throw (IO.userError s!"lost machine family at {ids}")
