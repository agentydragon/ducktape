module

import Checker.LinkedExchange
import Checker.RecordRotation
import Checker.Startup.Transfer
import Checker.Schedule

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def common : Nat × Stmt :=
  (0, .decl .const "options" (.obj [.init (.str "label") (.str "short")]))
private def label : Nat × Stmt := (1, .decl .const "label" (.get (.var "options") (.str "label")))
private def angle : Nat × Stmt := (2, .decl .const "angle" (.get (.prim (.globalRef "Math") []) (.str "PI")))
private def spacing : Nat × Stmt := (3, .decl .const "spacing" (.num 3))
private def threshold : Nat × Stmt := (4, .decl .const "threshold" (.binary .mul (.num 2) (.var "spacing")))
private def entry (xs : List (Nat × Stmt)) : Program :=
  ⟨"entry", [⟨"entry", [], xs, [("label","label"),("angle","angle"),("threshold","threshold")]⟩]⟩

private def split (receiver : Name) : Program :=
  let outputs := [("label","label"),("angle","angle"),("threshold","threshold")]
  let imports := [(receiver,"options"),("angle","angle"),("threshold","threshold")]
  ⟨"entry", [⟨"constants", [], [common,angle,spacing,threshold],
    [("options","options"),("angle","angle"),("spacing","spacing"),("threshold","threshold")]⟩,
    ⟨"entry", [⟨"constants",imports⟩], [label], outputs⟩]⟩

private def refused (p q : Program) (why : String) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair p q)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  if (Compose.compareFor? [.ecmascript] (fun _ hw => hw) pair.before.ready work.left work.right).isSome then
    throw (IO.userError why)

/-- An equal-valued record at a different address is still a different receiver. -/
private def reachedReceiver : IO Unit := do
  let property := Expr.obj [.init (.str "label") (.str "short")]
  let getter := Func.mk (.fixed "") .normal false [] [.ret (.str "short")] none
  let p := Program.single [
    .decl .const "options" property, .decl .const "copy" property,
    .decl .const "access" (.obj [.getter (.str "label") getter])]
  let linked ← IO.ofExcept (checkLink p)
  let [options,copy,access] := unitsOf linked.linked | throw (IO.userError "missing receiver rows")
  let some ⟨mid,addr,_⟩ := ReachedRecord.build? linked.ready options | throw (IO.userError "missing record")
  let some ⟨afterCopy,other,_⟩ := ReachedRecord.build? mid copy | throw (IO.userError "missing second record")
  let own := ReachedRecord.field? afterCopy
  let some original := own addr options.env "options" "label" | throw (IO.userError "missing original field")
  let some duplicate := own other copy.env "copy" "label" | throw (IO.userError "missing copied field")
  unless original.value == duplicate.value && addr != other do throw (IO.userError "bad redirection control")
  let redirected := afterCopy.assign original.cell (.obj other)
  let read := Expr.get (.var "options") (.str "label")
  let crosses (s : State World.probe) (peer : Stmt) : Bool :=
    (RecordRotation.dependentWrite? [] s (9, peer, access.env) (Thunk.mk fun _ => .none)
      (access.id, .decl .const "access" read, access.env)).isSome
  unless crosses afterCopy (.expr (.num 0)) && crosses redirected (.expr (.num 0)) do
    throw (IO.userError "rotation missed the reached receiver")
  -- The equal value on the other record does not make this write invisible.
  if crosses afterCopy (.expr (.assign (.var "options") (.var "copy"))) then
    throw (IO.userError "field proof followed a different receiver")
  let .ok () endState := Machine.runUnits 64 [access] afterCopy | throw (IO.userError "getter allocation failed")
  let some cell := access.env.vars.lookup "access" | throw (IO.userError "missing accessor binding")
  let some ⟨some (.obj owner),_⟩ := endState.cellAt cell | throw (IO.userError "missing accessor")
  if (ReachedRecord.field? endState owner access.env "access" "label").isSome then
    throw (IO.userError "own accessor passed the descriptor check")

/-- Changing just the imported cell must not pass as an exchange, even
when both records supply the same literal to the projected read. -/
private def importedReceiver : IO Unit := do
  let copy := (4, Stmt.decl .const "copy" (.obj [.init (.str "label") (.str "short")]))
  let program (receiver : Name) (xs : List (Nat × Stmt)) : Program :=
    ⟨"entry", [⟨"records", [], [common,copy], [("options","options"),("copy","copy")]⟩,
      ⟨"entry", [⟨"records",[(receiver,"options")]⟩], xs, [("label","label"),("spacing","spacing")]⟩]⟩
  let source := program "options" [spacing,label]
  let check := fun receiver => checkMoveSchedule [] source (program receiver [label,spacing]) true
  let .ok _ := check "options" | throw (IO.userError "refused the original imported field")
  if (check "copy").isOk then throw (IO.userError "substitution hid the redirected receiver")

public def main : IO Unit := do
  reachedReceiver
  importedReceiver
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let left := [common,label,angle,spacing,threshold]
  let right := [common,angle,spacing,threshold,label]
  let original := entry left
  let rotated := entry right
  -- Keep the same cut and exchange positions ahead of a long unchanged tail.
  let tail := (List.range 64).map fun i => (i+5, Stmt.expr .null)
  for (p,q) in [(original,rotated),(rotated,original),(original,split "options"),(split "options",original),
      (entry (left ++ tail), entry (right ++ tail))] do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
    let some saved := Compose.checkFor? [.ecmascript] (fun _ hw => hw) work boundary
      | throw (IO.userError "missing reached-record exchange")
    if (Compose.check? work boundary).isSome then throw (IO.userError "accepted without Math binding")
    let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
    let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, published.proof⟩
    let a := rows.before.units
    let b := rows.after.units
    unless work.count == 5 do throw (IO.userError "wrong rotation cut")
    let expected := if work.left.map (·.id) == [0,1,2,3,4] then [1,2,3] else [3,2,1]
    let plan := some expected
    let l := pair.before.forWorld w []
    let r := pair.after.forWorld w []
    let raw := (MachineExchange.checkStepsFor (LinkedExchange.step? pair.before.ready) a b plan).isOk
    let exact := (Compose.compareFor? [.ecmascript] (fun _ hw => hw) pair.before.ready work.left work.right).isSome
    let missing := (Compose.compare? pair.before.ready work.left work.right).isSome
    let unpromised := (checkLinkedMove [] pair true).toOption.any (·.proof.strength == .allOutcomes)
    let low := (scheduleBefore? [.ecmascript] l r 3 (some layout) .empty).isSome
    let stripped := (scheduleBefore? [.ecmascript] l r 4 (some layout) .empty).isSome
    let bounded := (checkBeforeJobs admitted l r 4 (some layout)).isOk
    let started := (checkBeforeJobs admitted l r (referenceFuel-8) (some layout)).isOk
    let .behavioral (.conditional family _ steps) := layout.proof
      | throw (IO.userError s!"wrong record startup route: family={layout.checkedFor?.isSome}, exact={exact}")
    have _all (n : Nat) := family.before w admitted [] n
    let steps := steps.materialize
    unless steps == plan && layout.checkedFor?.isSome && !raw && exact && !missing && !unpromised &&
        low && !stripped && bounded && started do
      throw (IO.userError s!"record route: steps={steps}, raw={raw}, exact={exact}, missing={missing}, unpromised={unpromised}, low={low}, stripped={stripped}, bounded={bounded}, startup={started}")
    let some (_,env) := pair.before.linked.find? (·.1.name == "entry") | throw (IO.userError "missing entry")
    let refs := [("label", Val.str "short"),("threshold", Val.num 6),("angle",StableIntrinsic.standardMathPI.property.value.val)]
    let start := linkState w [] pair.before.ready
    have _drained (n : Nat) : Machine.runProgram w [] n p = Machine.runProgram w [] n q :=
      MachineCheckpoint.transfer (saved.checked.before w admitted [] n)
    let .ok () _ := Machine.runProgram w [] referenceFuel p | throw (IO.userError "source did not drain")
    let .ok () _ := Machine.runProgram w [] referenceFuel q | throw (IO.userError "candidate did not drain")
    for us in [rows.before.units, rows.after.units] do
      let .fuel := Machine.runUnits 11 us start | throw (IO.userError "object ended early")
      let .ok () t := Machine.runUnits 12 us start | throw (IO.userError "object failed at twelve")
      for (name,v) in refs do
        let some cell := env.vars.lookup name | throw (IO.userError name)
        unless (t.cellAt cell).bind Binding.value == some v do
          throw (IO.userError name)
  let changed ← IO.ofExcept (checkProbePair (entry (left ++ [(5,.expr .null)]))
    (entry (right ++ [(5,.throw .null)])))
  if (checkLinkedMove [.ecmascript] changed true).isOk then
    throw (IO.userError "used the window with a changed suffix")
  -- Two disjoint reorderings and their inverses; no single rotation explains these.
  let extra : Nat × Stmt := (5, .decl .const "array" (.arr [.str "extra"]))
  let a := entry (left ++ [extra])
  let b := entry [spacing,common,extra,threshold,label,angle]
  for (p,q) in [(a,b),(b,a)] do
    let linked ← IO.ofExcept (checkProbePair p q)
    let move ← IO.ofExcept (checkLinkedMove [.ecmascript] linked true)
    let .behavioral plan := move.proof
      | throw (IO.userError "missing exchange")
    let .machine proof := plan.evidence
      | throw (IO.userError "mixed field permutation missed the machine proof")
    have _ := proof.before w admitted [] 0
  refused original (split "spacing") "accepted a redirected import with the same read syntax"
  let redirected := (1, Stmt.decl .const "label" (.get (.var "options") (.str "other")))
  refused original (entry [common,angle,spacing,threshold,redirected]) "accepted redirected field"
  let getter := (0, Stmt.decl .const "options" (.obj [.getter (.str "label")
    (.mk (.fixed "") .normal false [] [.ret (.str "short")] none)]))
  refused (entry [getter,label,angle,spacing,threshold]) (entry [getter,angle,spacing,threshold,label])
    "accepted getter in place of own data"
  let write := (5, Stmt.expr (.assign (.member (.var "options") (.str "label")) (.str "changed")))
  refused (entry [common,label,write,angle,spacing,threshold]) (entry [common,write,angle,spacing,threshold,label])
    "crossed a conflicting field write"
  refused original (entry [common,angle,threshold,spacing,label]) "moved arithmetic ahead of its supplier"

  -- stable_member_read_test extract [1,2]: the same multiplication is a
  -- number in one order and hits the lexical temporal dead zone in the other.
  let numbers (xs : List (Nat × Stmt)) : Program :=
    ⟨"entry", [⟨"entry", [], xs, [("angle","angle"),("threshold","threshold")]⟩]⟩
  let pair ← IO.ofExcept (checkProbePair (numbers [spacing,angle,threshold]) (numbers [angle,threshold,spacing]))
  let rows := OrderedMachine.scheduleRows pair
  let some ⟨true,source⟩ := Compose.prefix? [.ecmascript] pair.before.ready rows.before.units
    | throw (IO.userError "initialized spacing did not supply a number or missed Math premise")
  if (Compose.prefix? [.ecmascript] pair.before.ready rows.after.units).isSome then
    throw (IO.userError "read spacing in the temporal dead zone")
  have _ := source.run 12 w (fun _ => admitted) []
  let start := linkState w [] pair.before.ready
  let .throw (.error .reference _) _ := Machine.runUnits 12 rows.after.units start
    | throw (IO.userError "candidate did not stop on its uninitialized supplier")
