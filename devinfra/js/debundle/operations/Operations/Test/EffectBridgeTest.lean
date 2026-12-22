module

import Operations.LinkedExchange
import Operations.Machine.Capture
import Operations.Machine.Exchange
import Operations.Machine.Prefix
import Operations.Machine.PropertyFrame

public section

open CoreJS EsmSplit EsmSplit.Approaches.Operations

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw <| IO.userError why

private def row (x : String) (reads : List String := []) : UnitSummary :=
  { src := "", defs := [x], eager := reads }

private def checkVarLiteral : IO Unit := do
  let p := Program.single [.decl .const "a" (.num 1), .decl .var "b" (.num 2)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "var link"
  let [a, b] := unitsOf linked | throw <| IO.userError "var schedule"
  let some dest := b.env.vars.lookup "b" | throw <| IO.userError "var destination"
  let some effect := MachineExchange.effect? 40 s b | throw <| IO.userError "var literal effect"
  require (effect.reads == [dest]) "var assignment depends on its binding"
  require (MachineExchange.checkSchedule? [a, b] [b, a] 40 s).isSome "direct var exchange"
  for stale in [[], [1], [0, 0]] do
    require (MachineExchange.checkSchedule? [a, b] [b, a] 40 s (some stale)).isNone
      "reused exchanges must reach the requested target"
  require (MachineExchange.checkStatic? [a, b] [b, a]).isNone "var requires a reached binding"
  require (MachineExchange.checkFootprintSchedule? [row "a", row "b"] [a, b] [b, a] 40 s).isNone
    "explicit summaries cannot omit the binding read"
  let depends : LinkedUnit := (a.id, .decl .const "a" (.var "b"), a.env)
  require (MachineExchange.checkSchedule? [depends, b] [b, depends] 40 s).isNone
    "moving b changes a from undefined to 2"
  let invalid : LinkedUnit := (b.id, .decl .var "a" (.num 2), a.env)
  require (MachineExchange.effect? 40 s invalid).isNone "uninitialized destination"
  let .ok () reached := Machine.runUnits 48 [a] s | throw <| IO.userError "const prefix"
  require (MachineExchange.effect? 40 reached invalid).isNone "immutable destination"

private def checkObjectFlow : IO Unit := do
  let p := Program.single [.decl .const "box" (.obj [.init (.str "key") (.num 7)]),
    .decl .const "copy" (.var "box"), .decl .const "value" (.get (.var "copy") (.str "key"))]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "object link")
  let [box,copy,read] := unitsOf linked | throw (IO.userError "object rows")
  let some made := MachinePrefix.sharedRow? s box | throw (IO.userError "object initializer")
  let some alias := MachineExchange.effect? 0 made.next copy | throw (IO.userError "object alias")
  let some next := MachinePrefix.sharedRow? made.next copy | throw (IO.userError "copy")
  let some field := MachineDeclaration.update? next.next read | throw (IO.userError "own data read")
  require (field.reads == [alias.cell] && field.value == .num 7) "wrong property source"
  require (MachineExchange.effect? 0 next.next read).isSome "missing property frame"
  require (MachineExchange.effect? 0 made.next read).isNone "read the receiver before its initialization"
  require (MachineExchange.checkSchedule? [copy,read] [read,copy] 40 made.next).isNone
    "crossed the receiver's initialization"

private def checkInversion : IO Unit := do
  let p := Program.single [.decl .const "box" (.obj [.init (.str "flag") (.bool true)]),
    .decl .const "copy" (.var "box"),
    .decl .const "inverted" (.unary .not (.get (.var "copy") (.str "flag"))),
    .decl .const "marker" (.num 1)]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "inversion link")
  let [box,copy,read,marker] := unitsOf linked | throw (IO.userError "inversion rows")
  let .ok () reached := Machine.runUnits 40 [box,copy] s | throw (IO.userError "inversion prefix")
  let some write := MachinePrefix.sharedRow? reached read | throw (IO.userError "negated field budget")
  let some effect := MachineExchange.effect? 40 reached read | throw (IO.userError "negated field effect")
  let some src := copy.env.vars.lookup "copy" | throw (IO.userError "alias binding")
  require (effect.reads == [src]) "lost the receiver binding under negation"
  let some ⟨some (.bool false), _⟩ := write.next.cellAt effect.cell | throw (IO.userError "wrong negation")
  for (a,b) in [(read,marker),(marker,read)] do
    require (MachineExchange.checkSchedule? [a,b] [b,a] 40 reached).isSome "bounded negation exchange"

private def checkLexicalWriters : IO Unit := do
  let p := Program.single [
    .decl .const "seed" (.num 7),
    .expr (.num 0),
    .decl .let_ "copy" (.var "seed"),
    .decl .const "result" (.var "copy"),
    .decl .const "flag" (.bool true)]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "writer link"
  let [seed, discardRow, copy, result, flag] := unitsOf linked
    | throw <| IO.userError "writer schedule"
  let some src := copy.env.vars.lookup "seed" | throw <| IO.userError "missing seed"
  let .ok () live := Machine.runUnits 4 [seed] ready | throw <| IO.userError "seed did not run"
  require ((live.cellAt src).bind Binding.value == some (.num 7)) "seed is not live"
  let selfRead : LinkedUnit := (seed.id, .decl .let_ "seed" (.var "seed"), seed.env)
  require (MachinePrefix.prefixBudget? live [selfRead]).isSome "machine self-read"
  require ((MachineLiveBindings.evidence (MachineLiveBindings.Facts.linked live) selfRead).binding).isNone "row supplied its own input"
  -- A live cell suffices for the machine. A binding frame needs its writer
  -- in this prefix, whether the alias is in the swapped pair or the prefix.
  require (MachinePrefix.prefixBudget? live [copy, result, flag]).isSome "live machine alias"
  require (MachineLiveBindings.linkedStep? live [] copy flag).isNone "pair relied on an earlier run"
  require (MachineLiveBindings.linkedStep? ready [seed] copy flag).isSome "pair with its writer"
  require (MachineLiveBindings.linkedStep? live [copy] result flag).isNone "prefix relied on an earlier run"
  require (MachineLiveBindings.linkedStep? ready [seed, copy] result flag).isSome "chain with both writers"
  -- A second spelling of the input cell defeats a names-only check.
  let shadow : LinkedUnit := (flag.id, flag.stmt, {flag.env with vars := ("flag", src) :: flag.env.vars})
  for (a, b) in [(copy, shadow), (shadow, copy)] do
    require (MachineLiveBindings.linkedStep? ready [seed] a b).isNone "missed the aliased write"
  let some dest := copy.env.vars.lookup "copy" | throw <| IO.userError "missing copy"
  for (pair, expected) in [([copy, shadow], Val.num 7), ([shadow, copy], .bool true)] do
    let .ok () done := Machine.runUnits 48 pair live | throw <| IO.userError "aliased pair"
    require ((done.cellAt dest).bind Binding.value == some expected) "alias did not affect the copied value"
  let mixed := [seed, discardRow, copy]
  require (MachinePrefix.prefixBudget? ready mixed).isSome "machine rejected a discarded literal"
  require (MachineLiveBindings.linkedStep? ready mixed result flag).isNone "barrier retained its earlier writer"

private def checkLexicalScript : IO Unit := do
  for input in ["copy", "left"] do
    let p := Program.single [
      .decl .const "seed" (.num 7),
      .decl .let_ "copy" (.var "seed"),
      .decl .const "left" (.var "copy"),
      .decl .const "marker" (.bool true),
      .decl .const "right" (.var input)]
    let .ok linked ready := link p (initialState World.probe p.regions [])
      | throw <| IO.userError "lexical link"
    let us := unitsOf linked
    let [seed, copy, left, marker, right] := us | throw <| IO.userError "lexical schedule"
    -- Both scripts can cross marker. The second swap is legal only if
    -- right reads the live copy instead of the left binding it crosses.
    let result := MachineExchange.checkStepsFor (LinkedExchange.step? ready)
      us [seed, copy, right, left, marker] (some [3, 2])
    require (LinkedExchange.step? ready [seed, copy, left] marker right).isSome "first exchange"
    require ((LinkedExchange.step? ready [seed, copy] left right).isSome == (input == "copy"))
      "wrong decision at the second exchange"
    if input == "copy" then
      require result.isOk "alias exchange lost the machine replay"
    else
      let .error refusal := result
        | throw <| IO.userError "machine accepted read before initialization"
      require (refusal.units == [2, 4]) "expected the second exchange to fail"
      let some rejected := refusal.exchange | throw <| IO.userError "missing refusal"
      require (rejected.pair == (2,4) && rejected.untested.get == some #[])
        "wrong untested positions"

private def checkCapture : IO Unit := do
  let p := Program.single [.decl .const "marker" (.num 1),
    .decl .var "saved" (.get (.prim (.globalRef "Object") []) (.str "defineProperty"))]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw <| IO.userError "capture link"
  let [marker, saved] := unitsOf linked | throw <| IO.userError "capture schedule"
  let some dest := saved.env.vars.lookup "saved" | throw <| IO.userError "capture destination"
  let alias : LinkedUnit := (marker.id, marker.stmt,
    {marker.env with vars := ("marker", dest) :: marker.env.vars})
  for (a, b) in [(marker, saved), (saved, marker)] do
    require (MachineCapture.crossing? [.ecmascript] s [] a b).isSome "direct capture on original rows"
    require (MachineCapture.crossing? [] s [] a b).isNone "missing promise"
    require (MachineCapture.crossing? [.ecmascript] s [(2, .throw .null, marker.env)] a b).isNone "unreached capture after throw"
  require (MachineCapture.crossing? [.ecmascript] s [] saved alias).isNone "shared destination"
  -- The copy cannot read seed at link time. Its cell is initialized by the
  -- prefix, and changing just that prefix can leave the read in the TDZ.
  let planned := Program.single [.decl .const "seed" (.num 7),
    .decl .const "copy" (.var "seed"), saved.stmt]
  let .ok ready initial := link planned (initialState World.probe planned.regions [])
    | throw <| IO.userError "seed link"
  let [seed, copy, read] := unitsOf ready | throw <| IO.userError "seed schedule"
  for (a, b) in [(copy, read), (read, copy)] do
    let resolve := fun pre => MachineCapture.crossing? [.ecmascript] initial pre a b
    require (resolve [seed]).isSome "lost reached seed"
    require (resolve []).isNone "read seed before initialization"
    let other : LinkedUnit := (seed.id, .decl .const "copy" (.num 7), seed.env)
    require (resolve [other]).isNone "reused an initialization of another binding"

/-- In this family the destinations are distinct, so both orders complete
exactly when every source is already initialized before the pair. Run the
machine in both orders, including cases where only one order throws. -/
private def checkScalarCuts : IO Unit := do
  for k in [DeclKind.let_, .const] do
    for l in [DeclKind.let_, .const] do
      for x in [Expr.num 1, .var "seed", .var "copy", .var "b"] do
        for y in [Expr.bool true, .var "seed", .var "copy", .var "a"] do
          let p := Program.single [.decl .const "seed" (.num 7), .decl .let_ "copy" (.var "seed"),
            .decl k "a" x, .decl l "b" y]
          let .ok linked ready := link p (initialState World.probe p.regions [])
            | throw (IO.userError "scalar link")
          let [seed,copy,a,b] := unitsOf linked | throw (IO.userError "scalar rows")
          for pre in [[], [seed], [seed,copy]] do
            let completes := fun pair => Machine.runUnits 4 (pre ++ pair) ready matches .ok () _
            let safe := completes [a,b] && completes [b,a]
            for (u,v) in [(a,b),(b,a)] do
              let whereAt := s!"after {pre.length} writers, moving {v.id} over {u.id}"
              require ((MachineLiveBindings.linkedStep? ready pre u v).isSome == safe)
                s!"binding evidence disagrees with execution {whereAt}"
              require ((LinkedExchange.step? ready pre u v).isSome == safe)
                s!"pair verdict disagrees with execution {whereAt}"

/-- Check both execution orders at the same linked cut. A property read
only conflicts if changing the order affects the reached state. -/
private def checkOwnWrite : IO Unit := do
  let field := fun name key => Expr.get (.var name) (.str (.text key))
  let put := fun name key v => Stmt.expr (.assign (.member (.var name) (.str (.text key))) v)
  let p := Program.single [
    .decl .const "obj" (.obj [.init (.str "x") (.num 1), .init (.str "y") (.num 3)]),
    .decl .const "alias" (.var "obj"),
    .decl .const "other" (.obj [.init (.str "x") (.num 9)]),
    put "alias" "x" (.num 2),
    .decl .const "snap" (field "obj" "x"),
    .decl .const "side" (field "obj" "y"),
    .decl .const "peer" (field "other" "x"),
    .decl .const "array" (.arr [.num 0]),
    put "obj" "y" (field "obj" "x"),
    put "obj" "x" (.num 4)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "write link")
  let [obj,alias,other,write,snap,side,peer,array,copy,replace] := unitsOf linked
    | throw (IO.userError "write rows")
  let pre := [obj,alias,other]
  let .ok () reached := Machine.runUnits 64 pre ready | throw (IO.userError "write prefix")
  let some row := MachinePrefix.sharedRow? reached write | throw (IO.userError "missing own write")
  let some frame := MachineProperty.frame? reached write | throw (IO.userError "missing property frame")
  require (frame.threshold == row.threshold) "property frame budget"
  let .fuel := Machine.runUnits (row.threshold-1) [write] reached | throw (IO.userError "early write")
  let .ok () changed := Machine.runUnits row.threshold [write] reached | throw (IO.userError "late write")
  require (MachinePrefix.sharedRow? reached copy).isSome "missing RHS property read"
  for (neighbor,safe) in [(snap,false),(side,true),(peer,true),(array,true),(copy,false),(replace,false)] do
    for (a,b) in [(write,neighbor),(neighbor,write)] do
      require ((LinkedExchange.step? ready pre a b).isSome == safe) s!"own write {a.id} vs {b.id}"
  for (s,n) in [(reached,1),(changed,2)] do
    let .ok () t := Machine.runUnits 64 [snap] s | throw (IO.userError "snapshot")
    let .ok (.num x) _ := readVar snap.env "snap" t | throw (IO.userError "snapshot value")
    require (x == Float.ofNat n) "wrong value through alias"
  let .ok (.obj a) _ := readVar write.env "alias" reached | throw (IO.userError "alias address")
  let some o := reached.objAt a | throw (IO.userError "alias receiver")
  let bad : List (String × Obj) := [("absent",{o with props := []}), ("frozen",{o with props :=
      [(.str "x",.data (.num 1) false true true)]}), ("accessor",{o with props :=
      [(.str "x",.accessor .undef .undef true true)]}), ("array",{o with kind := .array}),
      ("proxy",{o with kind := .proxy ⟨a,a,false⟩})]
  for (label,receiver) in bad do
    let .ok () s := modifyObj a (fun _ => receiver) reached | throw (IO.userError "replace receiver")
    require (MachinePrefix.sharedRow? s write).isNone s!"accepted {label} receiver"
    require (MachineProperty.frame? s write).isNone s!"framed {label} receiver"
  let dup := {o with props := o.props ++ o.props}
  let .ok () ambiguous := modifyObj a (fun _ => dup) reached | throw (IO.userError "duplicate receiver")
  require (MachineProperty.frame? ambiguous write).isNone "ambiguous write descriptor"
  require (MachineProperty.frame? ambiguous snap).isNone "ambiguous read descriptor"

def main : IO Unit := do
  checkOwnWrite
  checkScalarCuts
  checkCapture
  checkVarLiteral
  checkObjectFlow
  checkInversion
  checkLexicalWriters
  checkLexicalScript
  let p := Program.single [
    .decl .const "source" (.obj []),
    .decl .const "left" (.var "source"),
    .decl .let_ "right" (.var "source"),
    .decl .const "flag" (.bool true)]
  let .ok linked s := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "link"
  let [source, left, right, flag] := unitsOf linked | throw <| IO.userError "schedule"
  let first := row "source"
  let l := row "left" ["source"]
  let r := row "right" ["source"]
  let f := row "flag"
  let rows := [first, l, r, f]
  let before := [source, left, right, flag]
  let after := [source, flag, right, left]
  let accepts := fun table =>
    (MachineExchange.checkFootprintSchedule? table before after 40 s).isSome
  require (accepts rows) "two aliases may read the same object"
  require (MachineExchange.checkSchedule? before after 40 s).isSome "inferred schedule"
  require (!accepts [first, row "left", r, f]) "missing alias read"
  require (!accepts [first, {l with hoisted := true}, r, f]) "spurious hoisting"
  require (!accepts [first, l, r, row "other"]) "wrong destination"
  require (!accepts [first, l, {r with deps := ["flag"]}, f]) "indirect dependency"
  require (!accepts [first, l, {r with effect := true}, {f with effect := true}]) "world order"
  require (!accepts [first, l, r]) "missing row"
  let .ok () reached := Machine.runUnits 48 [source] s | throw <| IO.userError "prefix"
  let .ok () done := Machine.runUnits 48 after s | throw <| IO.userError "reordered run"
  let some src := source.env.vars.lookup "source" | throw <| IO.userError "source address"
  let some (.obj ref) := (done.cellAt src).bind Binding.value | throw <| IO.userError "source object"
  for x in ["left", "right"] do
    let some a := source.env.vars.lookup x | throw <| IO.userError x
    require ((done.cellAt a).bind Binding.value == some (.obj ref)) "object identity"
  require (MachineExchange.checkFootprintSchedule? rows [left, flag] [flag, left] 40 s).isNone
    "TDZ read before prefix"
  let .throw _ _ := Machine.runUnits 48 [left, flag] s | throw <| IO.userError "expected TDZ"
  -- Different spellings can denote the same imported cell. Rebinding flag
  -- to source would make the reordered alias observe a Boolean instead.
  let shadow : LinkedUnit := (flag.id, flag.stmt,
    {flag.env with vars := ("flag", src) :: flag.env.vars})
  require (!UnitSummaries.conflict rows 1 3) "counterexample must pass name test"
  require (MachineExchange.checkFootprintSchedule? rows [left, shadow] [shadow, left] 40 reached).isNone
    "aliased write"
  let .ok () changed := Machine.runUnits 48 [shadow, left] reached
    | throw <| IO.userError "counterexample run"
  let some dest := left.env.vars.lookup "left" | throw <| IO.userError "alias address"
  require ((changed.cellAt dest).bind Binding.value == some (.bool true)) "counterexample lost"
