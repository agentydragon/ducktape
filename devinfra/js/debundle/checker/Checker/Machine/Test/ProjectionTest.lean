module

import Checker.Startup.Transfer

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def promised : IO Unit := do
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let read := (MachineProjection.Contract.admitted admitted).constructorRead
  unless (read "RegExp" IntrinsicName.regExp).isSome do
    throw (IO.userError "missing observed constructor")
  if (read "Array" IntrinsicName.regExp).isSome then
    throw (IO.userError "accepted a different constructor identity")
  let named := HostPromise.unreplacedBinding "RegExp" IntrinsicName.regExp
  let observed := fun ps => HostPromise.observedBinding? ps "RegExp" IntrinsicName.regExp
  if (observed [named]).isSome then
    throw (IO.userError "promoted a named promise to a constructor observation")
  unless (observed [named, .typeofUndefined "require", .ecmascript]).isSome do
    throw (IO.userError "missed a constructor in a later observation table")
  let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "RegExp"] [.ecmascript]
  if (observed filtered).isSome then
    throw (IO.userError "recovered a filtered constructor from the startup promise")
  let p := Program.single [.decl .const "marker" (.num 1),
    .decl .var "saved" (.get (.prim (.globalRef "Object") []) (.str "defineProperty"))]
  let q := { p with modules := p.modules.map fun m => { m with body := m.body.reverse } }
  let left := (← IO.ofExcept (checkLink p)).forWorld w []
  let right := (← IO.ofExcept (checkLink q)).forWorld w []
  let _ ← IO.ofExcept (checkBeforeJobs admitted left right 40)
  for (source, candidate) in [(p, q), (q, p)] do
    let links ← IO.ofExcept (checkProbePair source candidate)
    let checked ← IO.ofExcept (checkLinkedMove [.ecmascript] links true)
    let .behavioral (.conditional _ work steps) := checked.proof
      | throw (IO.userError "missing admitted-world schedule")
    let layout : CheckedSchedule [.ecmascript] source candidate := ⟨links, checked.proof⟩
    let some ⟨proof⟩ := layout.checkedFor? | throw (IO.userError "lost the admitted schedule")
    let bounded : MachineRoute source candidate := .script work steps
    if (bounded.checkedFor? [.ecmascript] links).isSome then
      throw (IO.userError "treated a script as an all-fuel proof")
    let .script .. := layout.machineRoute | throw (IO.userError "unconditional route used a promise")
    let l := links.before.forWorld w []
    let r := links.after.forWorld w []
    for fuel in [0, 1, 9, 10] do
      have _same := proof.before w admitted [] fuel
      match beforeJobs w [] fuel source with
      | .fuel => unless fuel < 10 do throw (IO.userError "capture exhausted at threshold")
      | .ok () final =>
        unless fuel == 10 do throw (IO.userError "capture completed early")
        let some (_, env) := l.linked.head? | throw (IO.userError "missing entry")
        let some dest := env.vars.lookup "saved" | throw (IO.userError "missing saved cell")
        let some ⟨some (.host Object.definePropertyHandle), true⟩ := final.cellAt dest
          | throw (IO.userError "wrong captured method")
      | _ => throw (IO.userError "unexpected capture outcome")
    let _ ← IO.ofExcept (checkBeforeJobs admitted l r 1 (some layout))
    if let .ok weaker := checkLinkedMove [] links true then
      if weaker.proof.strength == .allOutcomes then
        throw (IO.userError "capture certified at full strength without a promise")
  -- Keep the trailing declaration in place. Its region stays the same in
  -- the negative case, so its changed literal must be caught by the suffix.
  let layout (flip : Bool) (last : Float) : Program :=
    let capture : Nat × Stmt := (1, .decl .var "saved"
      (.get (.prim (.globalRef "Object") []) (.str "defineProperty")))
    let marker : Nat × Stmt := (0, .decl .const "marker" (.num 1))
    let front := if flip then [capture, marker] else [marker, capture]
    ⟨"entry", [⟨"entry", [], front ++ [(2, .decl .const "tail" (.num last))], [("out", "saved")]⟩]⟩
  for flip in [false, true] do
    for last in [2, 3] do
      let pair ← IO.ofExcept (checkProbePair (layout flip 2) (layout (!flip) last))
      let rows := OrderedMachine.scheduleRows pair
      let work := MachineFamily.prepare pair rows
      let boundary : Thunk (Option (PLift (MachineFamily.Boundary pair))) := Thunk.mk fun _ => do
        let ⟨empty, _, exported⟩ ← (checkLinkBoundary pair rows).toOption
        return ⟨exported, empty⟩
      let result := Compose.checkFor? [.ecmascript] (fun _ hw => hw) work boundary
      unless result.isSome == (last == 2) do throw (IO.userError "wrong capture suffix")
      if (Compose.checkFor? [] (fun _ hw => hw) work boundary).isSome then
        throw (IO.userError "joint capture without a descriptor")
      if let some placed := result then
        have _machine : ∀ world, HostPromise.Worlds [.ecmascript] world → ∀ d fuel,
            Machine.runProgram world d fuel (layout flip 2) = Machine.runProgram world d fuel (layout (!flip) last) :=
          fun world hw d fuel => MachineCheckpoint.transfer (placed.checked.before world hw d fuel)
        let ready := linkState w [] pair.before.ready
        for units in [rows.before.units, rows.after.units] do
          let some tail := units.getLast? | throw (IO.userError "missing suffix row")
          let some addr := tail.env.vars.lookup "tail" | throw (IO.userError "missing suffix cell")
          for fuel in [9, 10] do
            match Machine.runUnits fuel units ready with
            | .fuel => unless fuel == 9 do throw (IO.userError "capture exhausted at ten machine ticks")
            | .ok () final =>
              unless fuel == 10 do throw (IO.userError "capture completed early")
              let some ⟨some (.num value), _⟩ := final.cellAt addr | throw (IO.userError "suffix did not run")
              unless value == 2 do throw (IO.userError "wrong suffix value")
            | _ => throw (IO.userError "unexpected machine result")
  let linked := left.linked
  let s := left.ready
  let us := unitsOf linked
  let accepts := fun contract n =>
    (MachineExchange.checkSchedule? us us.reverse n s (contract := contract)).isSome
  unless accepts (.admitted admitted) 40 do throw (IO.userError "promised capture")
  if accepts .empty 40 || accepts (.admitted admitted) 0 then
    throw (IO.userError "capture without evidence or without fuel")

/-- The initializer takes nine transitions. Each declaration also enters,
writes and returns. Only var must read its destination before writing. -/
private def closedDeclaration (kind : DeclKind) : IO Unit := do
  let rhs := Expr.unary .bitNot (.binary .add (.num 2) (.unary .neg (.num 1)))
  let p := Program.single [.decl kind "result" rhs, .decl .const "peer" (.num 0)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link closed")
  let [row, peer] := unitsOf linked | throw (IO.userError "closed rows")
  let some dest := row.env.vars.lookup "result" | throw (IO.userError "missing result cell")
  let some budget := MachinePrefix.sharedRow? ready row | throw (IO.userError "missing closed budget")
  let some effect := MachineExchange.effect? 4 ready row | throw (IO.userError "missing closed effect")
  let reads := if kind == .var then [dest] else []
  unless budget.threshold == 12 && effect.cell == dest && effect.reads == reads &&
      effect.value == .num (-2) && (budget.next.cellAt dest).bind Binding.value == some effect.value do
    throw (IO.userError "wrong closed declaration budget, reads or value")
  if (MachineExchange.effect? 3 ready row).isSome then throw (IO.userError "premature closed effect")
  for order in [[row, peer], [peer, row]] do
    unless (MachineExchange.checkSchedule? order order.reverse 4 ready).isSome do
      throw (IO.userError "closed exchange at cutoff")
    let .fuel := Machine.runUnits 11 order ready | throw (IO.userError "closed declaration returned early")
    let .ok () done := Machine.runUnits 12 order ready | throw (IO.userError "closed declaration exhausted")
    unless (done.cellAt dest).bind Binding.value == some effect.value do
      throw (IO.userError "closed exchange changed the result")
  -- Even void must evaluate its operand. The peer is still in the TDZ.
  let unsafeRow : LinkedUnit := (row.id, .decl kind "result" (.unary .void (.var "peer")), row.env)
  if (MachinePrefix.sharedRow? ready unsafeRow).isSome || (MachineExchange.effect? 4 ready unsafeRow).isSome then
    throw (IO.userError "discarded a TDZ read under void")
  let .throw _ _ := Machine.runUnits 12 [unsafeRow] ready | throw (IO.userError "expected TDZ throw")

/-- A live input changes the read set, even when replacing it by its
current value would leave the result and transition count unchanged. -/
private def reachedDeclaration : IO Unit := do
  let rhs := Expr.unary .bitNot (.binary .add (.var "input") (.unary .neg (.num 1)))
  let p := Program.single [.decl .var "input" (.num 2), .decl .var "result" rhs,
    .decl .var "input" (.num 5), .decl .const "peer" (.num 0)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link reads")
  let [seed, row, write, peer] := unitsOf linked | throw (IO.userError "read rows")
  let some src := row.env.vars.lookup "input" | throw (IO.userError "missing input")
  let some dest := row.env.vars.lookup "result" | throw (IO.userError "missing result")
  let .ok () reached := Machine.runUnits 4 [seed] ready | throw (IO.userError "input prefix")
  let some update := MachineDeclaration.update? reached row | throw (IO.userError "missing read update")
  unless update.reads == [dest, src] && update.threshold == 12 && update.value == .num (-2) do
    throw (IO.userError "wrong binding reads, cost or value")
  -- Zero is non-nullish. Neither skipped operand reads the peer in its TDZ.
  let branch := Expr.cond (.var "input") (.logical .nullish (.num 0) (.var "peer")) (.var "peer")
  let some selected := MachineDeclaration.update? reached (row.id, .decl .var "result" branch, row.env)
    | throw (IO.userError "missing conditional update")
  unless selected.reads == [dest, src] && selected.value == .num 0 && selected.threshold == 9 do
    throw (IO.userError "wrong selected branch or read set")
  for other in [peer, write] do
    let before := [seed, row, other]
    let after := [seed, other, row]
    let independent := other.id == peer.id
    unless (MachineExchange.checkSchedule? before after 4 ready).isSome == independent do
      throw (IO.userError "wrong exchange across a live operand")
    let .ok () done := Machine.runUnits 12 after ready | throw (IO.userError "reordered read")
    let expected := if independent then update.value else Val.num (-5)
    unless (done.cellAt dest).bind Binding.value == some expected do
      throw (IO.userError "wrong value after changing the input")

/-- ToBoolean of an HTMLDDA object differs from an ordinary host object.
Only a projection for the current world can choose an arm. -/
private def hostTruth : IO Unit := do
  let rhs := Expr.cond (.var "input") (.bool true) (.bool false)
  let p := Program.single [.decl .const "input" (.host "object"), .decl .const "result" rhs]
  for htmlDda in [false, true] do
    let w := { World.probe with hostObject := fun name => some { identity := name, htmlDda } }
    let .ok linked ready := link p (initialState w p.regions []) | throw (IO.userError "link host test")
    let [seed, row] := unitsOf linked | throw (IO.userError "host rows")
    let .ok () reached := Machine.runUnits 4 [seed] ready | throw (IO.userError "host prefix")
    let negated : LinkedUnit := (row.id, .decl .const "result" (.unary .not (.var "input")), row.env)
    if (MachineDeclaration.update? reached row).isSome || (MachineDeclaration.update? reached negated).isSome then
      throw (IO.userError "used a host object's truth value in every world")
    let some frame := MachineExchange.framed? .empty reached row | throw (IO.userError "host projection")
    let .ok () done := Machine.runUnits frame.threshold [row] reached | throw (IO.userError "host result")
    unless frame.value == .bool (!htmlDda) && (done.cellAt frame.cell).bind Binding.value == some frame.value do
      throw (IO.userError "wrong host branch")

private def binary (reached : State World.probe) (env : Env) (scaled : Expr) : IO Unit := do
  let some peer := env.vars.lookup "label" | throw (IO.userError "missing peer")
  let some source := env.vars.lookup "spacing" | throw (IO.userError "missing spacing")
  let plus := Expr.unary .pos (.var "spacing")
  let some positive := MachineProjection.intrinsic? [] reached env plus
    | throw (IO.userError "unary plus on a reached number")
  unless positive.cells == [source] && positive.cost == 3 && positive.value == .num 3 do
    throw (IO.userError "numeric identity lost its read, value or machine cost")
  let .fuel := Machine.run positive.cost (.expr env plus, []) reached
    | throw (IO.userError "unary plus completed early")
  let .ok (.val v) _ := Machine.run (positive.cost+1) (.expr env plus, []) reached
    | throw (IO.userError "unary plus exceeded its budget")
  unless v == positive.value do throw (IO.userError "wrong unary plus result")
  if (MachineProjection.intrinsic? [] reached env (.unary .pos (.var "alias"))).isSome then
    throw (IO.userError "unary plus assumed object conversion was numeric identity")
  let some projected := MachineProjection.project .empty reached env scaled | throw (IO.userError "projection")
  let some stable := MachineWriter.stable? peer reached env scaled | throw (IO.userError "writer")
  let some scalar := Machine.ClosedEval.check? reached (.binary .mul (.num 2) (.num 3))
    | throw (IO.userError "scalar")
  for (cost, value) in [(projected.cost, projected.value), (stable.cost, stable.value), (scalar.cost, scalar.value)] do
    unless cost == 5 && value == .num 6 do throw (IO.userError "wrong binary cost or value")
  if (MachineWriter.stable? source reached env scaled).isSome ||
      (Machine.ClosedEval.check? reached scaled).isSome then
    throw (IO.userError "lost the binding dependency")
  -- One remaining step observes the result after both operands and their frames.
  let run := fun n => Machine.run n (.expr env scaled, []) reached
  let .ok (.val v) _ := run (projected.cost + 1) | throw (IO.userError "binary budget")
  unless v == projected.value do throw (IO.userError "wrong binary result")
  let .fuel := run projected.cost | throw (IO.userError "binary completed one step early")
  -- The unselected arm reads a binding still in its TDZ. Selecting it
  -- instead must fail even though the other arm has a known value.
  let some alias := env.vars.lookup "alias" | throw (IO.userError "missing alias")
  let test := Expr.binary .strictEq (.var "spacing") (.num 3)
  let sum := Expr.binary .add scaled (.get (.var "alias") (.str "label"))
  let expr := Expr.cond test sum (.var "label")
  let project := MachineProjection.project .empty reached env
  let some nested := project expr | throw (IO.userError "nested conditional projection")
  unless nested.cells == [source, source, alias] && nested.value == .num 7 do
    throw (IO.userError "wrong conditional reads or value")
  let runNested := fun n => Machine.run n (.expr env expr, []) reached
  let .fuel := runNested nested.cost | throw (IO.userError "conditional returned early")
  let .ok (.val answer) _ := runNested (nested.cost + 1) | throw (IO.userError "conditional budget")
  unless answer == nested.value do throw (IO.userError "wrong machine result")
  let tdzRead := Expr.cond (.bool false) sum (.var "label")
  if (project tdzRead).isSome then throw (IO.userError "accepted a selected TDZ read")
  let .throw _ _ := Machine.run 64 (.expr env tdzRead, []) reached | throw (IO.userError "expected TDZ throw")
  -- The same object admits an identity comparison but not a direct conversion.
  let compare := fun op => MachineProjection.project .empty reached env (.binary op (.var "alias") (.var "options"))
  let some same := compare .strictEq | throw (IO.userError "lost object identity")
  unless same.value == .bool true && (compare .add).isNone && (compare .mul).isNone do
    throw (IO.userError "confused identity with object conversion")

private def fields : IO Unit := do
  let get := Expr.get (.var "alias") (.str "label")
  let scaled := Expr.binary .mul (.num 2) (.var "spacing")
  let p := Program.single [
    .decl .const "options" (.obj [.init (.str "label") (.num 1)]),
    .decl .const "alias" (.var "options"),
    .decl .const "spacing" (.num 3),
    .decl .const "label" get,
    .decl .const "threshold" scaled]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "link fields")
  let [record, alias, spacing, label, threshold] := unitsOf linked | throw (IO.userError "field schedule")
  let pre := [record, alias, spacing]
  let .ok () reached := Machine.runUnits 72 pre s | throw (IO.userError "field prefix")
  binary reached threshold.env scaled
  let accepts := fun prior peer =>
    (MachineExchange.checkSchedule? (prior ++ [label, peer]) (prior ++ [peer, label]) 64 s).isSome
  unless accepts pre threshold do throw (IO.userError "missing reached alias")
  if accepts [record, spacing] threshold then throw (IO.userError "accepted TDZ read")
  let write : LinkedUnit := (threshold.id,
    .expr (.assign (.member (.var "options") (.str "label")) (.num 4)), threshold.env)
  if accepts pre write then throw (IO.userError "crossed an aliased property write")
  let getter := Func.mk (.fixed "") .normal false [] [.throw (.num 5)]
  let abrupt : LinkedUnit := (record.id, .decl .const "options" (.obj [.getter (.str "label") getter]), record.env)
  if accepts [abrupt, alias, spacing] threshold then throw (IO.userError "projected throwing getter")

private def proxyAlias : IO Unit := do
  let field := fun name => Expr.get (.var name) (.str "label")
  let trap := Expr.func (.mk (.fixed "") .normal true [] [.ret (.num 2)])
  let p := Program.single [
    .decl .const "target" (.obj [.init (.str "label") (.num 1)]),
    .decl .const "wrapper" (.new (.prim (.globalRef "Proxy") [])
      [.var "target", .obj [.init (.str "get") trap]]),
    .decl .const "alias" (.var "wrapper")]
  let w := HostPremises.ecmascript.specialize World.probe
  let .ok linked ready := link p (initialState w p.regions []) | throw (IO.userError "link proxy alias")
  let units := unitsOf linked
  let [_, _, alias] := units | throw (IO.userError "proxy alias schedule")
  let .ok () reached := Machine.runUnits 100 units ready | throw (IO.userError "proxy alias prefix")
  let project := MachineProjection.project .empty reached alias.env
  let some targetField := project (field "target") | throw (IO.userError "missing target field")
  unless targetField.value == .num 1 do throw (IO.userError "wrong target field")
  let some same := project (.binary .strictEq (.var "alias") (.var "wrapper"))
    | throw (IO.userError "could not project proxy identity comparison")
  unless same.value == .bool true do throw (IO.userError "lost proxy identity")
  if (project (field "alias")).isSome then throw (IO.userError "projected through a proxy")
  let .ok (.val value) _ := Machine.run 100 (.expr alias.env (field "alias"), []) reached
    | throw (IO.userError "proxy get did not return")
  unless value == .num 2 do throw (IO.userError "proxy get missed the trap")

private def nested : IO Unit := do
  let read := Expr.get (.get (.var "ui") (.str "button")) (.str "size")
  let accepts (root : Expr) (peer : Name) : IO Bool := do
    let p := Program.single [
      .decl .var "ui" root, .decl .var peer (.num 1), .decl .const "size" read]
    let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "link nested")
    let [record, write, field] := unitsOf linked | throw (IO.userError "nested schedule")
    return (MachineExchange.checkSchedule? [record, write, field] [record, field, write] 64 s).isSome
  let button := Expr.obj [.init (.str "size") (.num 8)]
  let ui := Expr.obj [.init (.str "button") button]
  unless ← accepts ui "first" do throw (IO.userError "missed nested own data")
  if ← accepts ui "ui" then throw (IO.userError "crossed a write to the root binding")
  let getter := Func.mk (.fixed "") .normal false [] [.ret button]
  if ← accepts (.obj [.getter (.str "button") getter]) "first" then
    throw (IO.userError "projected an intermediate getter")
  if ← accepts (.obj [.proto ui]) "first" then
    throw (IO.userError "projected an inherited property")

private def strings : IO Unit := do
  let label := Expr.binary .add (.str "p:") (.unary .toString (.var "x"))
  let p := Program.single [.decl .let_ "x" (.str "q"), .decl .const "spare" (.num 1),
    .decl .const "label" label]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link strings")
  let [seed, spare, use] := unitsOf linked | throw (IO.userError "string schedule")
  let .ok () reached := Machine.runUnits 64 [seed] ready | throw (IO.userError "string prefix")
  let project := fun s e => MachineProjection.project .empty s use.env e
  let some projected := project reached label | throw (IO.userError "string projection")
  unless projected.cost == 7 && projected.value == .str "p:q" do throw (IO.userError "wrong string read")
  let run := fun n => Machine.run n (.expr use.env label, []) reached
  let .fuel := run 7 | throw (IO.userError "string returned before observation step")
  let .ok (.val (.str text)) _ := run 8 | throw (IO.userError "string observation")
  unless text == "p:q" do throw (IO.userError "wrong machine string")
  let nested := Expr.binary .add label (.str "!")
  let some longer := project reached nested | throw (IO.userError "nested string projection")
  unless longer.cost == 11 && longer.value == .str "p:q!" do throw (IO.userError "nested string read")
  let swap := fun prior peer =>
    (MachineExchange.checkSchedule? (prior ++ [peer, use]) (prior ++ [use, peer]) 64 ready).isSome
  unless swap [seed] spare do throw (IO.userError "string exchange")
  if (project ready label).isSome || swap [] spare then throw (IO.userError "string read through TDZ")
  let write : LinkedUnit := (spare.id, .expr (.assign (.var "x") (.str "changed")), spare.env)
  if swap [seed] write then throw (IO.userError "string exchange crossed a write to its operand")
  let obj : LinkedUnit := (seed.id, .decl .let_ "x" (.obj []), seed.env)
  let .ok () objectState := Machine.runUnits 64 [obj] ready | throw (IO.userError "object prefix")
  if (project objectState label).isSome || swap [obj] spare then
    throw (IO.userError "treated object conversion as an unchanged string")

/-- Even identical layouts must resolve the entry's exported cells. -/
private def unchanged : IO Unit := do
  for localName in ["marker", "missing"] do
    let p : Program := ⟨"entry", [⟨"entry", [], [(0, .decl .const "marker" (.num 1))],
      [("result", localName)]⟩]⟩
    let link ← IO.ofExcept (checkLink p)
    let layout : CheckedSchedule [] p p :=
      ⟨⟨link, link⟩, .initial rfl⟩
    unless layout.checkedFor?.isSome == (localName == "marker") do
      throw (IO.userError "unchanged schedule skipped export resolution")
    unless (scheduleBefore? [] link link 0 (some layout)).isSome == (localName == "marker") do
      throw (IO.userError "wrong export check for an unchanged layout")

-- The reader closes over a cell, even when the store has not run yet.
private def closure (kind : DeclKind) : IO Unit := do
  let read := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "value")])
  let p := Program.single [.decl kind "value" .null, .decl kind "reader" read]
  let q := { p with modules := p.modules.map fun m => { m with body := m.body.reverse } }
  for (source, candidate) in [(p, q), (q, p)] do
    let pair ← IO.ofExcept (checkProbePair source candidate)
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral (.machine _) := checked.proof
      | throw (IO.userError "missing unconditional closure exchange")
    let layout : CheckedSchedule [] source candidate := ⟨pair, checked.proof⟩
    unless layout.checkedFor?.isSome do throw (IO.userError "missing closure family")
  let link ← IO.ofExcept (checkLink p)
  let [store, reader] := unitsOf link.linked | throw (IO.userError "unexpected closure rows")
  let some dest := reader.env.vars.lookup "reader" | throw (IO.userError "missing reader cell")
  let wrong : LinkedUnit :=
    (reader.id, reader.stmt, { reader.env with vars := ("value", dest) :: reader.env.vars })
  if (MachinePrefix.compare? link.ready [store, reader] [wrong, store]).isSome then
    throw (IO.userError "accepted closure capturing the wrong live cell")

  if kind != .var then
    -- A free variable may be captured here but cannot yet be read.
    let eager : LinkedUnit := (reader.id, .decl kind "reader" (.var "value"), reader.env)
    unless (MachinePrefix.prefixBudget? link.ready [store, eager]).isSome do
      throw (IO.userError "refused a read of the initialized cell")
    if (MachinePrefix.prefixBudget? link.ready [eager, store]).isSome then
      throw (IO.userError "treated an eager TDZ read as a capture")
    return

  let uninitialized := Program.single [.decl .let_ "reader" .undef]
  let tdz ← IO.ofExcept (checkLink uninitialized)
  let [row] := unitsOf tdz.linked | throw (IO.userError "unexpected lexical declaration")
  if (MachineDeclaration.function? tdz.ready (row.id, reader.stmt, row.env)).isSome then
    throw (IO.userError "wrote a closure into an uninitialized cell")

private def ordered : IO Unit := do
  let p := Program.single [.decl .const "x" (.num 1)]
  let pair ← IO.ofExcept (checkProbePair p p)
  let checked ← IO.ofExcept (checkLinkedMove [] pair)
  let .ordered saved := checked.proof | throw (IO.userError "expected an ordered layout")
  let layout : CheckedSchedule [] p p := ⟨pair, checked.proof⟩
  unless layout.checkedFor?.isSome do throw (IO.userError "lost ordered evidence")
  let structural : CheckedSchedule [] p p := ⟨pair, .ordered {saved with machine := none}⟩
  if structural.checkedFor?.isSome then throw (IO.userError "structural order supplied machine evidence")
  have hw : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
  let ⟨completed⟩ ← IO.ofExcept (checkLinkedStartup hw pair.before)
  let _ ← IO.ofExcept (checkStartupAt completed ⟨pair, .ordered saved⟩ rfl)
  let .error "cannot transfer startup: unsupported machine schedule" :=
      checkStartupAt completed structural rfl
    | throw (IO.userError "structural order transferred startup without machine evidence")

public def main : IO Unit := do
  for kind in [DeclKind.var, .let_, .const] do
    closedDeclaration kind
    closure kind
  reachedDeclaration
  hostTruth
  ordered
  unchanged
  promised
  fields
  proxyAlias
  nested
  strings
