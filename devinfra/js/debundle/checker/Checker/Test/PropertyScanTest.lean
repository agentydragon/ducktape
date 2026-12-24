module

import Checker.JointDecision

open CoreJS CoreJS.LinkedBehavior Debundle.Checker MachineLiveBindings

variable {ps : List HostPromise} {s : State World.probe} {us vs : List LinkedUnit}

/-- Accepted, with whether the proof relies on a promise, or refused at a pair of units. -/
private abbrev Verdict := Except (List Nat) Bool

private def verdict (got : Except ExactProjectedSwap.ExchangeRefusal (JointDecision.Exact ps s us vs)) : Verdict :=
  match got with
  | .ok proof => .ok proof.1
  | .error refused => .error refused.units

/-- The same laws, one adjacent swap at a time. -/
private def replay (ps : List HostPromise) (s : State World.probe) (pre us vs : List LinkedUnit)
    (slots : Schedule.Inventory) :
    Except ExactProjectedSwap.ExchangeRefusal (JointDecision.Exact ps s (pre ++ us) (pre ++ vs)) :=
  let laws := JointDecision.exactLaws ps s
  MachineExchange.foldPositions (R := fun a b => JointDecision.Exact ps s (pre ++ a) (pre ++ b))
    (S := fun a b => JointDecision.Exact ps s (pre ++ a) (pre ++ b))
    (fun ordered => laws.lift false fun w _ d n => MachineExchange.afterPrefix _ _ _ _ _
      fun mid _ => congrFun (ordered.runs w n) mid)
    laws.trans (fun front a b tail => by
      rw [← List.append_assoc, ← List.append_assoc]
      exact laws.pair (pre ++ front) a b tail
        (Thunk.mk fun _ => LinkedExchange.checkpoint ps (linkedCut s (pre ++ front)))) us vs (slots.plan 0)

/-- The comparison of the whole interval, the driver and replay must agree on
the verdict and on the use of promises. The driver and replay must also name
the same refused pair. -/
private def check (name : String) (ps : List HostPromise) (s : State World.probe)
    (pre rows target : List LinkedUnit) (expected : Verdict) (replayed := true) : IO Unit := do
  let some slots := Schedule.inventory? rows target | throw (IO.userError s!"{name}: not a permutation")
  let render : Verdict → String := fun
    | .ok used => s!"accepted, promise used: {used}"
    | .error units => s!"refused at {units}"
  let agree (what : String) (got : Verdict) : IO Unit := do
    let same := match got, expected with
      | .ok a, .ok b => a == b
      | .error a, .error b => a == b
      | _, _ => false
    unless same do throw (IO.userError s!"{name}: {what} {render got}, expected {render expected}")
  let whole := (LinkedExchange.checkpoint ps (linkedCut s pre)).known.get.compare? rows target
    (fun _ => target.map (⟨·, none⟩)) fun _ _ => by simp [Function.comp_def]
  match whole, expected with
  | some ⟨used, _⟩, _ => agree "the interval comparison" (.ok used)
  | none, .error _ => pure ()
  | none, .ok _ => throw (IO.userError s!"{name}: the interval comparison refused")
  agree "the driver" (verdict (JointDecision.close (JointDecision.exactLaws ps s) pre rows target slots))
  if replayed then agree "replay" (verdict (replay ps s pre rows target slots))

private def linkRows (body : List Stmt) : IO (State World.probe × List LinkedUnit) := do
  let p := Program.single body
  let .ok scope s := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  return (s, unitsOf scope)

private def put (name key : String) (v : Expr) :=
  Stmt.expr (.assign (.member (.var name) (.str (.text key))) v)

private def read (base : Expr) (key : String) := Expr.get base (.str (.text key))
private def record (keys : List String) : Expr := .obj (keys.map fun k => .init (.str (.text k)) (.num 0))
private def const (name : String) (v : Expr) := Stmt.decl .const name v

private def aliases : IO Unit := do
  let (s, rows) ← linkRows [
    const "obj" (.obj [.init (.str "x") (.num 1), .init (.str "y") (.num 3)]),
    .decl .var "alias" (.var "obj"),
    const "other" (.obj [.init (.str "x") (.num 9)]),
    const "holder" (.obj [.init (.str "child") .undef]),
    put "holder" "child" (.var "obj"),
    put "alias" "x" (.num 2),
    put "obj" "y" (.num 4),
    put "other" "x" (.num 5),
    const "snap" (read (.var "obj") "x"),
    const "side" (read (.var "obj") "y"),
    const "peer" (read (.var "other") "x"),
    put "obj" "y" (read (.var "obj") "x"),
    put "obj" "x" (.num 8),
    const "nested" (read (read (.var "holder") "child") "x"),
    put "holder" "child" (.var "other"),
    .decl .var "alias" (.var "other")]
  let [obj,alias,other,holder,attach,x,y,z,snap,side,peer,copy,again,nested,redirect,rebind] := rows
    | throw (IO.userError "alias rows")
  let pre := [obj,alias,other,holder,attach]
  check "three writes" [] s pre [x,y,z] [z,y,x] (.ok false)
  check "a write and two reads" [] s pre [x,side,peer] [peer,side,x] (.ok false)
  for (a,b,safe) in [(x,y,true),(x,z,true),(x,side,true),(x,peer,true),(x,snap,false),
      (x,copy,false),(x,again,false),(x,rebind,false),(x,nested,false),(y,nested,true),
      (redirect,nested,false)] do
    for (a,b) in [(a,b),(b,a)] do
      check s!"units {a.id} and {b.id}" [] s pre [a,b] [b,a] (if safe then .ok false else .error [a.id,b.id])
  -- The refusal names the two units that meet, not the ends of the interval.
  check "a conflict inside" [] s pre [z,x,again,side] [side,again,x,z] (.error [x.id,again.id])

/-- Two writes to one receiver. The order of new keys is observable, a setter
runs code, and a write to a frozen object throws. -/
private def receivers : IO Unit := do
  let setter := PropDef.setter (.str (.text "x")) (.mk (.fixed "x") .normal false ["v"] [] none)
  for (name, receiver, first, second, safe) in [
      ("existing keys", record ["x","y"], "x", "y", true), ("same key", record ["x","y"], "x", "x", false),
      ("two new keys", record [], "x", "y", false),
      ("setter", .obj [setter, .init (.str (.text "y")) (.num 0)], "x", "y", false)] do
    let (s, rows) ← linkRows [const "obj" receiver, const "alias" (.var "obj"),
      put "obj" first (.num 1), put "alias" second (.num 2), const "peer" (.arr [.num 3])]
    let [obj,alias,a,b,peer] := rows | throw (IO.userError "receiver rows")
    check name [] s [obj,alias] [a,b] [b,a] (if safe then .ok false else .error [a.id,b.id])
    if safe then check s!"{name} beside an array" [] s [obj,alias] [a,b,peer] [peer,b,a] (.ok false)
  let (s, rows) ← linkRows [const "obj" (record ["x","y"]), put "obj" "x" (.num 1), put "obj" "y" (.num 2)]
  let [obj,a,b] := rows | throw (IO.userError "frozen rows")
  let .ok () reached := Machine.runUnits 64 [obj] s | throw (IO.userError "frozen prefix")
  let .ok (.obj address) _ := readVar a.env "obj" reached | throw (IO.userError "frozen address")
  check "before freezing" [] reached [] [a,b] [b,a] (.ok false)
  let freeze := fun (o : Obj) => {o with
    extensible := false
    props := o.props.map fun (key, _) => (key, .data (.num 0) false true false)}
  let .ok () frozen := modifyObj address freeze reached | throw (IO.userError "freeze")
  check "frozen" [] frozen [] [a,b] [b,a] (.error [a.id,b.id])

/-- A result that used a promise stays conditional on it. -/
private def promises : IO Unit := do
  let (s, rows) ← linkRows [const "obj" (record ["x","y"]), put "obj" "x" (.num 1),
    const "pi" (.get (.prim (.globalRef "Math") []) (.str (.text "PI"))), put "obj" "y" (.num 2), const "list" (.arr [.num 3])]
  let [obj,x,pi,y,list] := rows | throw (IO.userError "promise rows")
  check "a promised read" [.ecmascript] s [obj] [x,pi,y,list] [list,y,pi,x] (.ok true)
  check "an unused promise" [.ecmascript] s [obj] [x,y,list] [list,y,x] (.ok false)
  check "after a promised read" [.ecmascript] s [obj,pi] [x,y] [y,x] (.ok true)
  check "a missing promise" [] s [obj] [x,pi] [pi,x] (.error [x.id,pi.id])

/-- A long literal gets a summary sized to it. The write blocks the scan of
the whole interval. -/
private def longLiteral : IO Unit := do
  let (s, rows) ← linkRows [const "obj" (record ["x"]), put "obj" "x" (.num 1),
    const "big" (.arr (List.replicate 20000 (.num 1))), const "one" (.num 1)]
  let [obj,x,big,one] := rows | throw (IO.userError "literal rows")
  check "long literal" [] s [obj] [x,big,one] [one,x,big] (.ok false)

/-- Past the cap there is no summary. The refusal has to blame the literal. -/
private def tooLarge : IO Unit := do
  let (s, rows) ← linkRows [const "obj" (record ["x"]), put "obj" "x" (.num 1),
    const "big" (.arr (List.replicate 270000 (.num 1))), const "one" (.num 1)]
  let [obj,x,big,one] := rows | throw (IO.userError "large rows")
  let some slots := Schedule.inventory? [x,big,one] [one,x,big] | throw (IO.userError "large slots")
  match JointDecision.close (JointDecision.exactLaws [] s) [obj] [x,big,one] [one,x,big] slots with
  | .ok _ => throw (IO.userError "accepted a literal past the cap")
  | .error refused =>
    unless refused.units == [big.id,one.id] && JointDecision.tooLarge? s rows refused == some big.id do
      throw (IO.userError s!"large literal: {refused.reason}")

/-- 8,128 inversions, with all receivers aliased. A write to the first key at
the far end of the block conflicts with the first write. Replaying the safe
block pair by pair takes about a minute, so only the driver runs here. -/
private def reversal : IO Unit := do
  let keys := (List.range 128).map fun i => s!"p{i}"
  let (s, rows) ← linkRows ([const "obj" (record keys), const "alias" (.var "obj")] ++
    keys.map (fun k => put "alias" k (.num 1)) ++ [put "obj" "p0" (.num 2)])
  let obj :: alias :: body := rows | throw (IO.userError "reversal rows")
  let some first := body.head? | throw (IO.userError "first write")
  let some last := body.getLast? | throw (IO.userError "last write")
  let writes := body.dropLast
  check "reversal" [] s [obj,alias] writes writes.reverse (.ok false) (replayed := false)
  check "reversal with a conflict" [] s [obj,alias] body body.reverse (.error [first.id,last.id])
    (replayed := false)

public def main : IO Unit := do
  aliases
  receivers
  promises
  longLiteral
  tooLarge
  reversal
