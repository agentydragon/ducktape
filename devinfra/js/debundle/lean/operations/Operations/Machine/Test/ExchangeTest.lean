module

import EsmSplit.CoreJS.Machine.MachineCallIsolation
import Operations.Startup.Transfer
import Operations.SuspendExchange
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def delivery {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (units : List LinkedUnit) (before answer : Float)
    (checkLiteralBudget : Bool := false) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let .ok () first := Machine.runUnits 256 (units.take 1) link.ready
    | throw (IO.userError "failed to start the async function")
  let .ok (.obj promise) _ := readCell result first | throw (IO.userError "missing async result")
  unless SuspendExchange.waiting first result promise false do
    throw (IO.userError "no pending activation before the exchange")
  let resume (paused : State w) : IO Unit := do
    unless SuspendExchange.waiting paused result promise false &&
        (paused.cellAt live).bind Binding.value == some (.num before) do
      throw (IO.userError "wrong pre-drain write or continuation")
    unless OrderedMachine.observed cells live result promise (.num answer) (.num answer)
        (Machine.drainJobs 256 256 paused) do
      throw (IO.userError "wrong resumed write or promise settlement")
  let .ok () paused := Machine.runUnits 256 units link.ready
    | throw (IO.userError "failed to run the remaining initializers")
  resume paused
  if checkLiteralBudget then
    -- Starting the async call at three ticks would exhaust before the swap.
    -- Isolate the first moved literal so the trailing alias cannot mask an early return.
    let .fuel := Machine.runUnits 3 (units.tail.take 1) first
      | throw (IO.userError "literal completed at three ticks")
    let .ok () minimum := Machine.runUnits 4 units.tail first
      | throw (IO.userError "literal suffix failed at four ticks per statement")
    resume minimum

private def deliveryAlias {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (units : List LinkedUnit) (answer : Float)
    (suffixTicks : Option Nat := none) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some result := cells.lookup "result" | throw (IO.userError "missing async result")
  let .ok () first := Machine.runUnits 256 (units.take 1) link.ready
    | throw (IO.userError "failed to start the async function")
  let .ok (.obj promise) _ := readCell result first | throw (IO.userError "missing async promise")
  unless SuspendExchange.waiting first result promise false do
    throw (IO.userError "no pending activation before the alias exchange")
  let resume (paused : State w) : IO Unit := do
    unless SuspendExchange.waiting paused result promise false do
      throw (IO.userError "the alias exchange changed the pending activation")
    let .fuel := Machine.drainJobs 256 0 paused
      | throw (IO.userError "resumed the pending activation without a job budget")
    let .ok () final := Machine.drainJobs 256 256 paused
      | throw (IO.userError "failed to resume the async function")
    unless (final.objAt promise).bind Obj.promise == some (.fulfilled (.num answer)) do
      throw (IO.userError "wrong alias result after resumption")
  let .ok () paused := Machine.runUnits 256 units link.ready
    | throw (IO.userError "failed to run the remaining initializers")
  resume paused
  if let some ticks := suffixTicks then
    let .fuel := Machine.runUnits (ticks-1) units.tail first
      | throw (IO.userError "initializers completed below their fuel bound")
    let .ok () minimum := Machine.runUnits ticks units.tail first
      | throw (IO.userError "initializers exhausted at their fuel bound")
    resume minimum

private def requireFamily (state : GraphState) : IO Unit := do
  let pair := CheckedProbePair.mk (← IO.ofExcept state.originalLink).link (← IO.ofExcept state.layout.link)
  let layout : CheckedSchedule state.promises _ _ := ⟨pair, state.layout.proof⟩
  unless layout.checkedFor?.isSome do throw (IO.userError "missing installed all-budget exchange")

public def main (args : List String) : IO Unit := do
  let [file, mode] := args | throw (IO.userError "expected an entry and mode")
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile file))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let aliasCase := mode == "alias" || mode == "lexical"
  let selected := if aliasCase then [0, 1, 2, 4] else [2, 5]
  let imports := if aliasCase then [] else [entry.name]
  let move := Operation.move ⟨entry.name, "values.mjs", selected, .exact imports⟩
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let checked (p : Program) : Except String (CheckedLink p world []) :=
    (checkLink p).map (·.forWorld world [])
  let probe ← IO.ofExcept (checkLink graph.installed)
  let left := probe.forWorld world []
  let us := OrderedMachine.active left
  let linked := LinkedExchange.step? probe.ready
  if mode == "capture" || mode == "immediate" then
    let [a, b] := us | throw (IO.userError "unexpected region schedule")
    let accepts := fun xs ys => (MachineExchange.checkSchedule? xs ys 248 left.ready).isSome
    let expected := mode == "capture"
    for (xs, ys) in [(us, [b, a]), ([b, a], us)] do
      unless accepts xs ys == expected do
        throw (IO.userError "confused a captured address with a peer read")
      if (MachineExchange.checkFootprintSchedule? [] xs ys 248 left.ready).isSome then
        throw (IO.userError "region exchange bypassed supplied rows")
    return
  if mode == "scalar" then
    let [a, b] := us | throw (IO.userError "unexpected scalar schedule")
    let swap (peer : LinkedUnit) n := (MachineExchange.checkSchedule? [a, peer] [peer, a] n left.ready).isSome
    unless swap b 248 && (MachineExchange.checkSchedule? [b, a] us 248 left.ready).isSome do
      throw (IO.userError "missing independent scalar exchange")
    if swap b 0 then throw (IO.userError "ignored the cost of nested arithmetic")
    let rhs (e : Expr) : LinkedUnit := (b.id, .decl .var "b" e, b.env)
    if swap (rhs (.binary .add (.var "a") (.num 1))) 248 then
      throw (IO.userError "advanced a read ahead of its initializer")
    let abrupt := rhs (.unary .not (.call (.var "fail") []))
    let .throw (.num thrown) _ := Machine.runUnits 256 [abrupt] left.ready
      | throw (IO.userError "expected a throwing operand")
    unless thrown == 7 do throw (IO.userError "wrong throw")
    if swap abrupt 248 then throw (IO.userError "advanced a throwing operand")
    return
  if mode == "computed-key" then
    let [seed, peer, table] := us | throw (IO.userError "unexpected computed key schedule")
    let swapped := [seed, table, peer]
    let accepts := fun xs ys => (MachineExchange.checkSchedule? xs ys 248 left.ready).isSome
    unless accepts us swapped && accepts swapped us do
      throw (IO.userError "refused an independent computed key")
    if accepts [peer, table, seed] [table, peer, seed] then
      throw (IO.userError "advanced a throwing key read in the temporal dead zone")
    for operand in [Expr.var "peer", .assign (.var "peer") (.num 3)] do
      let key := Expr.binary .mul (.var "seed") operand
      let altered : LinkedUnit := (table.id, .decl .const "table" (.obj [.init key (.num 1)]), table.env)
      if accepts [seed, peer, altered] [seed, altered, peer] then
        throw (IO.userError "advanced a computed key across a conflicting read or write")
    return
  if mode == "array-element" || mode == "array-dependency" then
    let [start, seed, peer, array] := us | throw (IO.userError "unexpected lexical array schedule")
    let swapped := [start, seed, array, peer]
    let accepts := fun before after => (MachineExchange.checkSchedule? before after 248 left.ready).isSome
    for (a,b) in [(peer,array), (array,peer)] do
      unless (linked [start,seed] a b).isSome == (mode == "array-element") do
        throw (IO.userError "wrong linked array element verdict")
    if mode == "array-dependency" then
      if accepts us swapped then throw (IO.userError "array crossed its element initializer")
      return
    let some other := peer.env.vars.lookup "a" | throw (IO.userError "missing peer cell")
    let wrong : LinkedUnit := (seed.id,seed.stmt,{seed.env with vars := ("seed",other) :: seed.env.vars})
    if (linked [start,wrong] peer array).isSome || (linked [start] peer array).isSome then
      throw (IO.userError "accepted missing or redirected seed")
    let op := Operation.move ⟨entry.name, "values.mjs", [1,2,4], .exact [entry.name]⟩
    requireFamily (← IO.ofExcept ((graph.apply op []).mapError (·.reason)))
    unless accepts us swapped && accepts swapped us do
      throw (IO.userError "missing lexical array exchange")
    if accepts [start, peer, array, seed] [start, array, peer, seed] then
      throw (IO.userError "accepted an array element in the temporal dead zone")
    if (MachineExchange.checkFootprintSchedule? [] us swapped 248 left.ready).isSome then
      throw (IO.userError "lexical array exchange bypassed supplied rows")
    -- A singleton array takes four element ticks plus six for allocation
    -- and declaration. Start the async call separately so it cannot mask the boundary.
    for order in [us, swapped] do
      deliveryAlias left order 42 (some 10)
    return
  if mode == "arrays" || mode == "array-read" then
    let [start, a, b] := us | throw (IO.userError "unexpected array schedule")
    let swapped := [start, b, a]
    unless (MachineExchange.checkSchedule? us swapped 248 left.ready).isSome == (mode == "arrays") do
      throw (IO.userError "wrong array exchange verdict")
    unless (linked [start] a b).isSome == (mode == "arrays") do
      throw (IO.userError "wrong linked array verdict")
    if mode == "array-read" then return
    let op := Operation.move ⟨entry.name, "values.mjs", [1,3], .exact [entry.name]⟩
    requireFamily (← IO.ofExcept ((graph.apply op []).mapError (·.reason)))
    let broken := {probe.ready with heap := probe.ready.heap.extract 0 (max a.id b.id + 1)}
    if (LinkedExchange.step? broken [start] a b).isSome then
      throw (IO.userError "accepted an array without its allocation region")
    if (MachineExchange.checkFootprintSchedule? [] us swapped 248 left.ready).isSome then
      throw (IO.userError "array exchange bypassed supplied rows")
    deliveryAlias left us 42
    return
  if mode == "noop" || mode == "overwrite" then
    let [call, pivot] := us | throw (IO.userError "unexpected var/call schedule")
    let swapped := [pivot, call]
    for (before, after) in [(us, swapped), (swapped, us)] do
      unless (MachineExchange.checkSchedule? before after 248 left.ready).isSome == (mode == "noop") do
        throw (IO.userError "wrong var/call exchange verdict")
    for (a,b) in [(call,pivot), (pivot,call)] do
      unless (linked [] a b).isSome == (mode == "noop") do
        throw (IO.userError "wrong linked reset verdict")
    if mode == "overwrite" then return
    if (MachineExchange.checkFootprintSchedule? [] us swapped 248 left.ready).isSome then
      throw (IO.userError "var/call exchange bypassed supplied rows")
    let op := Operation.move ⟨entry.name, "values.mjs", [2], .exact []⟩
    let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    unless vs.map (·.id) == swapped.map (·.id) do
      throw (IO.userError "expected a var/call exchange")
    requireFamily next
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "missing direct transfer across suspension")
    -- This checks the low-fuel consumer result; the direct common-prefix
    -- acceptance is asserted in the alias case below.
    let some _ := transferSchedule [.ecmascript] left right 128
      | throw (IO.userError "low-fuel startup transfer was rejected")
    deliveryAlias left us 42
    return
  if mode == "pair" then
    let [start, first, second, a, b] := us | throw (IO.userError "unexpected alias pair")
    let op := Operation.move ⟨entry.name, "values.mjs", [0, 1, 2, 3, 5], .exact [entry.name]⟩
    let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    unless vs.map (·.id) == [start, first, second, b, a].map (·.id) &&
        next.layout.strength == .allOutcomes do
      throw (IO.userError "missing exact linked alias swap")
    let pair := CheckedProbePair.mk (← IO.ofExcept next.originalLink).link (← IO.ofExcept next.layout.link)
    let layout : CheckedSchedule next.promises _ _ := ⟨pair, next.layout.proof⟩
    unless layout.checkedFor?.isSome do throw (IO.userError "lost the two live source bindings")
    if (SuspendExchange.checkPrefix probe.ready 248 us vs).isOk then
      throw (IO.userError "expected to need reached-state evidence")
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "mixed machine transfer did not commute two live reads")
    let some _ := MachineExchange.checkSchedule? vs us 248 left.ready
      | throw (IO.userError "reverse alias pair refused")
    deliveryAlias left us 42
    deliveryAlias right vs 42

    -- A fresh allocation can commute with a read of a hoisted function.
    -- Calling the function or reading its new alias is a different effect.
    let read (u : LinkedUnit) (name : Name) (e : Expr) : LinkedUnit :=
      (u.id, .decl .const name e, u.env)
    let x := read a "a" (.var "start")
    let y := read b "b" (.var "start")
    let some _ := MachineExchange.checkSchedule? [x, y] [y, x] 248 left.ready
      | throw (IO.userError "refused two copies of a hoisted function")
    let fresh := read b "b" (.obj [])
    let some _ := MachineExchange.checkSchedule? [x, fresh] [fresh, x] 248 left.ready
      | throw (IO.userError "refused allocation beside a hoisted function read")
    for rhs in [Expr.call (.var "start") [], .var "a"] do
      let unsafeRead := read b "b" rhs
      if (MachineExchange.checkSchedule? [x, unsafeRead] [unsafeRead, x] 248 left.ready).isSome then
        throw (IO.userError "accepted async dispatch or TDZ dependency")
    let .ok () initialized := Machine.runUnits 256 [x] left.ready
      | throw (IO.userError "could not initialize dependency control")
    let depends := read b "b" (.var "a")
    let overwrite := read b "a" (.var "start")
    for pair in [[a, depends], [depends, a], [a, overwrite]] do
      if (MachineExchange.checkSchedule? pair pair.reverse 248 initialized).isSome then
        throw (IO.userError "accepted an initialized read/write or write/write conflict")
    return
  if mode == "constant" then
    let [start, seed, spare, alias, marker, call] := us
      | throw (IO.userError "unexpected constant-call schedule")
    let op := Operation.move ⟨entry.name, "values.mjs", [0, 1, 2, 3, 5, 7], .exact []⟩
    let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    let moved := [start, seed, alias, call, spare, marker]
    unless vs.map (·.id) == moved.map (·.id) && next.layout.strength == .allOutcomes do
      throw (IO.userError "expected an exact mixed call and alias exchange")
    requireFamily next
    if (SuspendExchange.checkPrefix probe.ready 248 us vs).isOk then
      throw (IO.userError "suspending prefix unexpectedly accepted by the static proof")
    let some _ := MachineExchange.checkSchedule? us vs 248 left.ready
      | throw (IO.userError "missing mixed call exchange")
    let some _ := MachineExchange.checkSchedule? vs us 248 left.ready
      | throw (IO.userError "missing reverse mixed call exchange")
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "startup transfer did not use the reached call")
    deliveryAlias left us 42
    deliveryAlias right vs 42

    let some source := call.env.vars.lookup "make" | throw (IO.userError "missing callee")
    let some dest := call.env.vars.lookup "answer" | throw (IO.userError "missing result")
    let some other := call.env.vars.lookup "seed" | throw (IO.userError "missing decoy")
    -- Same linked units, but a different initial store: make is no longer
    -- callable. The literal is visible in the thrown state in just one order.
    let damaged := left.ready.assign source (.num 0)
    let some tag := marker.env.vars.lookup "marker" | throw (IO.userError "missing marker")
    let pre := [start, seed, alias, spare]
    let .throw _ after := Machine.runUnits 256 (pre ++ [marker, call]) damaged
      | throw (IO.userError "expected marker before failed call")
    let .throw _ before := Machine.runUnits 256 (pre ++ [call, marker]) damaged
      | throw (IO.userError "expected failed call before marker")
    unless (before.cellAt tag).bind Binding.value == none &&
        (after.cellAt tag).bind Binding.value == some (.str "ready") do
      throw (IO.userError "rebound callee did not distinguish the two thrown states")
    for (a,b) in [(call,marker), (marker,call)] do
      unless (linked pre a b).isSome do throw (IO.userError "missing protected call exchange")
      if (LinkedExchange.step? (probe.ready.assign source (.num 0)) pre a b).isSome then
        throw (IO.userError "accepted a non-callable callee")
    let rebind := fun (u : LinkedUnit) (name : Name) (cell : Addr) =>
      show LinkedUnit from (u.id, u.stmt, { u.env with vars := (name, cell) :: u.env.vars.filter (·.1 != name) })
    for cell in [source, dest] do
      let conflict := rebind marker "marker" cell
      if (linked pre call conflict).isSome then throw (IO.userError "certified a conflicting writer")
      if (MachineExchange.checkSchedule? [call, conflict] [conflict, call] 248 left.ready).isSome then
        throw (IO.userError "accepted a literal overwriting the callee or result")
    let changed := rebind call "make" other
    if (MachineExchange.checkSchedule? us [start, seed, alias, changed, spare, marker] 248 left.ready).isSome then
      throw (IO.userError "accepted a changed call capture")
    let some unready := alias.env.vars.lookup "alias" | throw (IO.userError "missing alias")
    let some ⟨none, _⟩ := left.ready.cellAt unready | throw (IO.userError "expected alias in TDZ")
    let tdz := rebind call "make" unready
    if (MachineExchange.checkSchedule? [tdz, marker] [marker, tdz] 248 left.ready).isSome then
      throw (IO.userError "called an uninitialized binding")
    -- A callee that was a suitable function at link time need not still
    -- be one at the exchange site.
    let overwrite := rebind spare "spare" source
    if (linked [start,seed,overwrite] call marker).isSome then
      throw (IO.userError "certified an overwritten callee")
    if (MachineExchange.checkSchedule? [overwrite, call, marker] [overwrite, marker, call] 248 left.ready).isSome then
      throw (IO.userError "used the link-time closure after a prefix write")
    if (MachineExchange.checkSchedule? [call, marker] [marker, call] 7 left.ready).isSome then
      throw (IO.userError "insufficient call bound")
    return
  if mode == "mixed" then
    let [start, seed, spare, alias, extra] := us
      | throw (IO.userError "unexpected mixed alias schedule")
    let moved := [start, seed, extra, alias, spare]
    if (MachineExchange.checkStatic? us moved).isSome then
      throw (IO.userError "universal literal checker accepted a conditional alias")
    let some _ := MachineExchange.checkSchedule? us moved 248 left.ready
      | throw (IO.userError "compositional mixed exchange was unavailable")
    let some _ := MachineExchange.checkSchedule? moved us 248 left.ready
      | throw (IO.userError "compositional mixed exchange rejected the reverse script")
    deliveryAlias left us 34
    deliveryAlias left moved 34

    -- The first crossing needs the common var write; the next is literal.
    -- Truncating the script must still fail the final target comparison.
    let (id,.decl _ name rhs,scope) := seed | throw (IO.userError "missing seed declaration")
    let mutableSeed : LinkedUnit := (id,.decl .var name rhs,scope)
    let before := [start,mutableSeed,spare,alias,extra]
    let after := [start,mutableSeed,alias,extra,spare]
    let check := MachineExchange.checkStepsFor? (starts := fun _ _ => True)
      MachineLiveBindings.step? before after
    unless (check (some [2,3])).isSome && (check (some [2])).isNone do
      throw (IO.userError "mixed replay missed a crossing or skipped target validation")
    let (_, _, spareEnv) := spare
    let some decoy := spareEnv.vars.lookup "spare"
      | throw (IO.userError "mixed literal destination was missing")
    let wrongAlias : LinkedUnit := match alias with
      | (id, stmt, env) =>
        (id, stmt, {env with vars := env.vars.map fun (name, cell) =>
          (name, if name == "seed" then decoy else cell)})
    let wrongMoved := [start, seed, extra, wrongAlias, spare]
    if (MachineExchange.checkSchedule? us wrongMoved 248 left.ready).isSome then
      throw (IO.userError "mixed exchange accepted a changed alias capture")

    let dependencySource := [start, alias, seed, spare, extra]
    let dependencyTarget := [start, seed, alias, spare, extra]
    if (MachineExchange.checkSchedule? dependencySource dependencyTarget 248 left.ready).isSome then
      throw (IO.userError "mixed exchange crossed the alias source initializer")

    let throwingStart : LinkedUnit := match start with
      | (id, _, env) => (id, .throw (.num 1), env)
    let throwingSource := [throwingStart, seed, spare, alias, extra]
    let throwingTarget := [throwingStart, seed, extra, alias, spare]
    if (MachineExchange.checkSchedule? throwingSource throwingTarget 248 left.ready).isSome then
      throw (IO.userError "mixed exchange accepted a non-normal reached prefix")
    return
  if aliasCase then
    let [start, seed, spare, alias] := us | throw (IO.userError "unexpected alias schedule")
    -- Both destinations exist before start(). Only a hoisted var is writable:
    -- transport that guard across the compiled call and seed, at every budget.
    for u in [spare, alias] do
      let (_, .decl kind name _, env) := u | throw (IO.userError "expected a declaration")
      let some c := env.vars.lookup name | throw (IO.userError s!"missing {name}")
      if h : writableAt probe.ready c then
        unless kind == .var do throw (IO.userError s!"unexpected writable lexical destination {name}")
        have atCut (w : World) (d : Display) (n : Nat) (t : State w)
            (ran : Machine.runUnits n [start, seed] (linkState w d probe.ready) = .ok () t) :
            Writable t c := Machine.runUnits_preservesWritable ran (writable_of_writableAt h)
        match ran : Machine.runUnits 256 [start, seed] left.ready with
        | .ok () t =>
          have _guard := atCut world [] 256 t ran
          unless writableAt t c do throw (IO.userError s!"lost writable {name} after start()")
        | _ => throw (IO.userError "async prefix did not complete")
      else if kind == .var then throw (IO.userError s!"uninitialized var destination {name}")
    let moved := [start, seed, alias, spare]
    let next ← IO.ofExcept ((graph.apply move []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    unless vs.map (·.id) == moved.map (·.id) do
      throw (IO.userError "missing the requested alias/literal exchange")
    if mode == "alias" && next.layout.strength != .allOutcomes then
      throw (IO.userError "missing the exact layout proof for the linked var source")
    requireFamily next
    if mode == "alias" then
      for row in [spare,alias] do
        if let (id,.decl .var name rhs,env) := row then
          let some readonly := env.vars.lookup "result" | throw (IO.userError "missing lexical control")
          let redirected : LinkedUnit := (id,.decl .var name rhs,{env with vars := (name,readonly) :: env.vars})
          let peer := if row.id == spare.id then alias else spare
          if (MachineLiveBindings.linkedStep? probe.ready [start,seed] redirected peer).isSome then
            throw (IO.userError "linked write accepted a redirected immutable destination")
    else
      if (MachineLiveBindings.linkedStep? probe.ready [start] spare alias).isSome then
        throw (IO.userError "accepted a lexical alias before its seed write")
    if (MachineExchange.checkStatic? us vs).isSome then
      throw (IO.userError "universal machine check accepted a conditional alias read")
    if (SuspendExchange.checkPrefix probe.ready 248 us vs).isOk then
      throw (IO.userError "static prefix unexpectedly accepted the alias exchange")
    let some _ := MachineExchange.checkAfterCommonPrefix? us moved 248 left.ready
      | throw (IO.userError "same-scope common-prefix alias exchange was unavailable")
    let changedSeed : LinkedUnit ← match seed with
      | (id, .decl kind name _, env) => pure (id, .decl kind name (.num 99), env)
      | _ => throw (IO.userError "expected the seed initializer to be a declaration")
    let changedSeedMoved := [start, changedSeed, alias, spare]
    if (MachineExchange.checkAfterCommonPrefix? us changedSeedMoved 248 left.ready).isSome then
      throw (IO.userError "common-prefix transfer accepted a changed seed initializer")
    let (_, _, callEnv) := start
    let some _ := callEnv.vars.lookup "start" | throw (IO.userError "missing async callee")
    let some decoy := callEnv.vars.lookup "seed" | throw (IO.userError "missing callee control")
    let changedCall : LinkedUnit := match start with
      | (id, stmt, env) =>
        (id, stmt, {env with vars := ("start", decoy) :: env.vars.filter (·.1 != "start")})
    let changedUs := [changedCall, seed, spare, alias]
    if (MachineExchange.checkAfterCommonPrefix? changedUs moved 248 left.ready).isSome then
      throw (IO.userError "same-scope common-prefix transfer accepted a changed callee binding")
    let sourceFull := unitsOf left.linked
    let targetFull := unitsOf right.linked
    let common := MachineExchange.commonPrefixLength sourceFull targetFull
    unless common > 0 do throw (IO.userError "missing the linked async-call prefix")
    let .fuel := Machine.runUnits 8 sourceFull left.ready
      | throw (IO.userError "low-fuel source completed the async-call prefix")
    let .fuel := Machine.runUnits 8 targetFull right.ready
      | throw (IO.userError "low-fuel target completed the async-call prefix")
    if (MachineExchange.checkOrdered (sourceFull.take common) (targetFull.take common)).isOk then
      throw (IO.userError "expected the shared async prefix to have incompatible linked scopes")
    if (MachineExchange.checkAfterCommonPrefix? sourceFull targetFull 0 left.ready).isSome then
      throw (IO.userError "transferred equal low-fuel outcomes across incompatible linked scopes")
    let .ok () reached := Machine.runUnits 256 (sourceFull.take common) left.ready
      | throw (IO.userError "shared linked prefix did not complete")
    let cells ← IO.ofExcept (EntryExports.resolve entry.name left.linked)
    let some result := cells.lookup "result" | throw (IO.userError "missing async result")
    let .ok (.obj promise) _ := readCell result reached
      | throw (IO.userError "shared prefix did not save the async promise")
    unless SuspendExchange.waiting reached result promise false do
      throw (IO.userError "shared prefix lost its pending activation")
    if (transferSchedule [.ecmascript] left right 0).isSome then
      throw (IO.userError "low-fuel consumer transferred an incompatible linked prefix")
    let some _ := MachineExchange.checkSchedule? us vs 248 left.ready
      | throw (IO.userError "reached-state alias proof was unavailable")
    let some _ := MachineExchange.checkSchedule? vs us 248 left.ready
      | throw (IO.userError "reached-state alias proof rejected the opposite pair order")
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "startup transfer did not use the reached-state fallback")
    deliveryAlias left us 34
    deliveryAlias right vs 34

    let (_, _, aliasEnv) := alias
    let (spareId, _, spareEnv) := spare
    let some source := aliasEnv.vars.lookup "seed"
      | throw (IO.userError "alias source capture was missing")
    let some decoy := spareEnv.vars.lookup "spare"
      | throw (IO.userError "spare cell was missing")
    if alias.stmt matches .decl .var .. then
      let .ok () reached := Machine.runUnits 256 [start, seed] left.ready
        | throw (IO.userError "alias prefix did not complete")
      let reader : LinkedUnit := (spareId, .decl .const "spare" (.var "alias"), spareEnv)
      if (MachineExchange.checkSchedule? [reader, alias] [alias, reader] 248 reached).isSome then
        throw (IO.userError "moved a var assignment ahead of its reader")
      -- Rebind only the destination. The same source remains live, but
      -- writing the spare const would throw both before and after its initialization.
      let wrongDest : LinkedUnit :=
        (alias.id, alias.stmt, {aliasEnv with vars := ("alias", decoy) :: aliasEnv.vars.filter (·.1 != "alias")})
      let .ok () initialized := Machine.runUnits 256 [spare] reached
        | throw (IO.userError "spare did not initialize")
      for state in [reached, initialized] do
        if (MachineExchange.effect? 248 state wrongDest).isSome then
          throw (IO.userError "accepted a var write to an uninitialized or immutable destination")
    let wrongAlias : LinkedUnit := match alias with
      | (id, stmt, env) =>
        (id, stmt, {env with vars := env.vars.map fun (name, cell) =>
          (name, if name == "seed" then decoy else cell)})
    let wrongMoved := [start, seed, wrongAlias, spare]
    if (MachineExchange.checkSchedule? us wrongMoved 248 left.ready).isSome then
      throw (IO.userError "reached-state proof accepted a changed source capture")
    let .fuel := Machine.runUnits 8 [start, seed] left.ready
      | throw (IO.userError "expected exhaustion before the alias exchange")
    let some _ := MachineExchange.checkAfterCommonPrefix? us wrongMoved 0 left.ready
      | throw (IO.userError "checked an unreachable alias after the shared prefix exhausted fuel")
    if (MachineExchange.checkAfterCommonPrefix? us wrongMoved 248 left.ready).isSome then
      throw (IO.userError "ignored the changed alias once the shared prefix completed")

    let tdzSource := [start, alias, seed, spare]
    let tdzTarget := [start, seed, alias, spare]
    if (MachineExchange.checkSchedule? tdzSource tdzTarget 248 left.ready).isSome then
      throw (IO.userError "reached-state proof crossed the source initializer")

    let uninitializedSource := [start, alias, spare, seed]
    let uninitializedTarget := [start, spare, alias, seed]
    if mode == "lexical" then
      let some ⟨none, _⟩ := left.ready.cellAt source
        | throw (IO.userError "expected a lexical binding in the temporal dead zone")
      if (MachineExchange.checkSchedule? uninitializedSource uninitializedTarget 248 left.ready).isSome then
        throw (IO.userError "accepted an alias with a source in the temporal dead zone")

    let missingCells := left.ready.cells.modify source.region (fun row => row.extract 0 source.index)
    let missingSource := {left.ready with cells := missingCells}
    if (MachineExchange.checkSchedule? us moved 248 missingSource).isSome then
      throw (IO.userError "reached-state proof accepted a missing source cell")

    let interfering : LinkedUnit :=
      (spareId, .decl .const "spare" (.call (.var "mark") []), spareEnv)
    let interferingSource := [start, seed, alias, interfering]
    let interferingTarget := [start, seed, interfering, alias]
    if (MachineExchange.checkSchedule? interferingSource interferingTarget 248 left.ready).isSome then
      throw (IO.userError "reached-state proof crossed an effectful initializer")
    return
  let [start, a, b, c, last] := us | throw (IO.userError "unexpected active schedule")
  let moved := [start, c, a, b, last]
  if mode == "writes" then
    delivery left us 5 47
    delivery left moved 30 72
    if (MachineExchange.checkStatic? us moved).isSome then
      throw (IO.userError "exchanged conflicting writes")
    let .error refusal := graph.apply move [] | throw (IO.userError "accepted reordered calls")
    unless refusal.scheduleFailure.isSome do throw (IO.userError refusal.reason)
  else
    let next ← IO.ofExcept ((graph.apply move []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    unless vs.map (·.id) == moved.map (·.id) && next.layout.strength == .allOutcomes do
      throw (IO.userError "missing the two requested exchanges")
    let .behavioral .allOutcomes _ (.machine proof) := next.layout.proof
      | throw (IO.userError "lost the all-budget literal exchange after suspension")
    for fuel in [0, 1, 2, 3] do
      have _same := proof.before world [] fuel
      let .fuel := beforeJobs world [] fuel next.layout.installed
        | throw (IO.userError "the async call completed before reaching its body")
    let some ⟨order⟩ := MachineExchange.segment? us vs
      | throw (IO.userError "literal order did not match the installed scopes after suspension")
    if (MachineExchange.segment? us [c,start,a,b,last]).isSome then
      throw (IO.userError "moved a write across the start of the async function")
    have _prefix := order.machine world 0
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "standalone schedule transfer failed")
    delivery left us 0 42 (checkLiteralBudget := true)
    delivery right vs 0 42 (checkLiteralBudget := true)
