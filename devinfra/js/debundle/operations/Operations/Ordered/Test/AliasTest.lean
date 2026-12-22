module

import Operations.Machine.StartupEvidence
import Operations.Ordered.Machine
import Operations.Startup.Transfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkDelivery {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (answer : Float) : IO Env := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let trace := machineTrace 256 0 (unitsOf link.linked) link.ready
  let .normal _ paused := trace
    | throw (IO.userError "startup stopped")
  let [.reaction _ none (some handler) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "missing the pending await")
  let .ok .undef _ := readCell live paused | throw (IO.userError "the job ran too early")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing promise")
  let .ok (some (frames, target, false)) _ := Machine.continuation? handler paused
    | throw (IO.userError "missing saved fulfillment handler")
  let some scope := frames.findSome? (fun f => match f with
    | .stmtsRest env _ => some env
    | _ => none) | throw (IO.userError "no suspended body")
  unless target == promise do throw (IO.userError "wrong continuation promise")
  let .fuel := Machine.drainJobs 256 0 paused
    | throw (IO.userError "a nonempty queue completed with zero job budget")
  let out := trace.finish 256
  unless OrderedMachine.observed cells live result promise (.num answer) (.num answer) out do
    throw (IO.userError "wrong resumed write or promise settlement")
  return scope

-- The inert module reserves the same region in both programs. Importing it
-- adds no cells or active statements, but its full row still needs fuel.
private def emptyAtZero : IO Unit := do
  let idle : Module := ⟨"idle", [], [(0, .opaque 0 [] [] [] (.closures []))], []⟩
  let program (imports : List Import) : Program := ⟨"entry", [⟨"entry", imports, [], []⟩, idle]⟩
  let empty := program []
  let loaded := program [⟨"idle", []⟩]
  let left ← IO.ofExcept (checkLink empty)
  let right ← IO.ofExcept (checkLink loaded)
  let .ok () _ := Machine.runUnits 0 (unitsOf left.linked) left.ready
    | throw (IO.userError "an empty schedule needed fuel")
  let .fuel := Machine.runUnits 0 (unitsOf right.linked) right.ready
    | throw (IO.userError "an inert full row ran at zero fuel")
  let .error refusal := checkMoveSchedule [] empty loaded
    | throw (IO.userError "ordered placement dropped the only full row")
  unless refusal.reason.contains "one linked schedule is empty" do
    throw (IO.userError s!"expected the full-row refusal, got {refusal.reason}")

-- An opaque module statement has an undefined receiver. At the machine
-- API, a different receiver can stop conversion before the host is called.
private def opaqueCutoff : IO Unit := do
  let link ← IO.ofExcept (checkLink (Program.single [.opaque 0 [] [] [] .world]))
  let [u] := unitsOf link.linked | throw (IO.userError "expected one opaque row")
  let symbol : LinkedUnit := (u.id, u.stmt, { u.env with this := .symbol (.registered "receiver") })
  unless OrderedMachine.pureStart [u] && !OrderedMachine.pureStart [symbol] do
    throw (IO.userError "opaque first-tick classification ignored the receiver")
  for row in [u, symbol] do
    let .fuel := Machine.runUnits 0 [row] link.ready
      | throw (IO.userError "inspected an opaque receiver at zero fuel")
  let .fuel := Machine.runUnits 1 [u] link.ready
    | throw (IO.userError "opaque module receiver did not exhaust the conversation budget")
  let .unknown (.model "a registered symbol crosses the opaque host boundary") _ :=
      Machine.runUnits 1 [symbol] link.ready
    | throw (IO.userError "missed the symbol receiver stop at one tick")
  if (OrderedMachine.exhaustsOne? [symbol] link.ready).isSome then
    throw (IO.userError "certified fuel exhaustion on a receiver stop")

-- With only one tick an await statement can stop before the inert
-- declaration would return. The same filtered schedule is not enough.
private def tinyBounds : IO Unit := do
  let pause : Nat × Stmt := (0, .expr (.prim (.await .discard) [.var "x"]))
  let idle : Nat × Stmt := (1, .varDecl "x")
  -- A first tick only enters the expression or body. It cannot yet
  -- perform the call, read the absent name or run the finally clause.
  let heads : List Stmt := [.expr (.call (.var "absent") []), .block [.throw (.num 1)],
    .tryFinally (.throw (.num 1)) (.block []), .loop [] (.var "absent") .undef (.block []) false,
    .forOf .var (.object []) .null (.block []), .opaque 0 [] [] [] (.closures [])]
  for head in heads do
    let program := Program.single [head]
    let link ← IO.ofExcept (checkLink program)
    unless OrderedMachine.pureStart (unitsOf link.linked) do
      throw (IO.userError "missed a pure first transition")
    for fuel in [0, 1] do
      let .fuel := Machine.runProgram World.probe [] fuel program
        | throw (IO.userError "statement performed work below two ticks")
  let p : Program := ⟨"entry", [⟨"entry", [], [pause, idle], []⟩]⟩
  let q : Program := ⟨"entry", [⟨"entry", [], [idle, pause], []⟩]⟩
  let pair ← IO.ofExcept (checkProbePair p q)
  let checked ← IO.ofExcept (checkLinkedMove [] pair)
  let some ⟨ev⟩ := checked.placement.machine
    | throw (IO.userError "lost the offset proof")
  have _exact := ev.ends pair World.probe []
  for fuel in [0, 2, 100] do
    let some ⟨same⟩ := checked.placement.before? pair fuel
      | throw (IO.userError s!"missing checkpoint at {fuel} ticks")
    have _runs := MachineCheckpoint.transfer (same World.probe [])
  have admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
  let layout : CheckedSchedule [] p q := ⟨pair, checked.proof⟩
  if layout.checkedFor?.isSome then
    throw (IO.userError "certified every fuel despite a different leading pause")
  let _ ← IO.ofExcept (checkBeforeJobs admitted pair.before pair.after 92 (some layout))
  if (checked.placement.before? pair 1).isSome then
    throw (IO.userError "claimed the same first tick after dropping an inert row")
  for program in [p, q] do
    let .fuel := Machine.runProgram World.probe [] 0 program
      | throw (IO.userError "a nonempty schedule ran without fuel")
  let .unknown .. := Machine.runProgram World.probe [] 1 p
    | throw (IO.userError "expected the top-level pause to stop")
  if (OrderedMachine.exhaustsOne? (unitsOf pair.before.linked) pair.before.ready).isSome then
    throw (IO.userError "certified fuel exhaustion on a pause")
  let .fuel := Machine.runProgram World.probe [] 1 q
    | throw (IO.userError "inert row did not consume the tick")
  let .unknown .. := Machine.runProgram World.probe [] 2 q
    | throw (IO.userError "missing the same stop after the inert row")
  -- The pause itself need not be pure. Moving an inert declaration
  -- behind it leaves the first transition untouched.
  let tail : Nat × Stmt := (2, .expr (.num 1))
  let a : Program := ⟨"entry", [⟨"entry", [], [pause, idle, tail], []⟩]⟩
  let b : Program := ⟨"entry", [⟨"entry", [], [pause, tail, idle], []⟩]⟩
  let reversed : Program := ⟨"entry", [⟨"entry", [], [tail, idle, pause], []⟩]⟩
  let changed ← IO.ofExcept (checkProbePair a reversed)
  let .error why := checkLinkedMove [] changed
    | throw (IO.userError "accepted a change of active order across an inert row")
  unless why.contains "move changes executable source order" do
    throw (IO.userError s!"expected an active-order refusal, got {why}")
  let common ← IO.ofExcept (checkProbePair a b)
  let ordered ← IO.ofExcept (checkLinkedMove [] common)
  let shared : CheckedSchedule [] a b := ⟨common, ordered.proof⟩
  unless shared.checkedFor?.isSome do
    throw (IO.userError "lost the all-fuel certificate for an identical leading pause")
  if OrderedMachine.pureStart (unitsOf common.before.linked) then
    throw (IO.userError "classified the leading await as pure")
  let some ⟨same⟩ := ordered.placement.before? common 1
    | throw (IO.userError "missed an identical first pause")
  have _atOne := MachineCheckpoint.transfer (same World.probe [])
  for program in [a, b] do
    let .unknown .. := Machine.runProgram World.probe [] 1 program
      | throw (IO.userError "the common pause must stop on the first tick")

/-- An extra import changes the scope, but only the cell read by the declaration
matters. Redirecting that import to an equal-valued cell must still fail. -/
private def bareRead : IO Unit := do
  let provider : Module := ⟨"provider", [],
    [(0, .decl .const "a" (.num 7)), (1, .decl .const "b" (.num 7))], [("a", "a"), ("b", "b")]⟩
  let program (rhs : Expr) (source : Name) (extra : List (Name × Name)) : Program :=
    ⟨"entry", [provider, ⟨"entry", [⟨"provider", (source, "picked") :: extra⟩],
      [(2, .decl .const "snapshot" rhs)], [("snapshot", "snapshot")]⟩]⟩
  let read := program (.var "picked")
  let left ← IO.ofExcept (checkLink (read "a" []))
  let added := [("b", "unused")]
  let right ← IO.ofExcept (checkLink (read "a" added))
  let shadow ← IO.ofExcept (checkLink (read "b" added))
  let readEnv (us : List LinkedUnit) := (us.find? (·.id == 2)).map (·.env)
  let some original := readEnv (OrderedMachine.active left) | throw (IO.userError "missing reader")
  let some wider := readEnv (OrderedMachine.active right) | throw (IO.userError "missing candidate reader")
  unless original.vars.lookup "unused" == none && (wider.vars.lookup "unused").isSome do
    throw (IO.userError "candidate did not gain the unrelated binding")
  unless (transferSchedule [] left right 64).isSome do
    throw (IO.userError "bare pair with an unrelated import failed to transfer")
  let us := OrderedMachine.active left
  let vs := OrderedMachine.active shadow
  unless us.map (·.id) == vs.map (·.id) do throw (IO.userError "shadow changed the unit order")
  let some (.scopeBinding _ 2 "picked") := firstLinkedScheduleDifference us vs
    | throw (IO.userError "expected the read of picked to change cells")
  if (transferSchedule [] left shadow 64).isSome then
    throw (IO.userError "bare pair accepted the shadowing cell")
  -- The same free binding still matches under an await, but the suspended
  -- declaration could retain the wider scope. No machine rule covers it.
  let pause := Expr.binary .add (.prim .awaitValue [.var "picked"]) (.num 1)
  let pair ← IO.ofExcept (checkProbePair (program pause "a" []) (program pause "a" added))
  let checked ← IO.ofExcept (checkLinkedMove [] pair)
  if checked.placement.machine.isSome then
    throw (IO.userError "certified a changed suspension frame")
  for fuel in [0, 1, 2, 100] do
    if (checked.placement.before? pair fuel).isSome then
      throw (IO.userError s!"structural links authorized {fuel} machine ticks")
  have admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
  let .error "unsupported machine schedule" :=
      checkBeforeJobs admitted pair.before pair.after 92 (some ⟨pair, checked.proof⟩)
    | throw (IO.userError "startup bypassed the missing scope proof")

/-- Changing only the export keeps the linked rows and initial values.
The selected entry must still expose the live cell, not its snapshot. -/
private def exportCell : IO Unit := do
  let program (target : Name) : Program :=
    ⟨"entry", [⟨"entry", [], [(0, .decl .let_ "live" (.num 1)),
      (1, .decl .const "snapshot" (.var "live"))], [("value", target)]⟩]⟩
  let pair ← IO.ofExcept (checkProbePair (program "live") (program "snapshot"))
  let .error refusal := checkLinkBoundary pair (OrderedMachine.scheduleRows pair)
    | throw (IO.userError "a snapshot replaced the live entry export")
  unless refusal.reason.contains "entry exports" do throw (IO.userError refusal.reason)

/-- The plain move makes the loop initializer the first action. The saved
ordered placement must cover one tick as well as full startup. -/
private def movedLoop : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource "export var idle; for (let a = 1; false; ) {}")
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let s ← IO.ofExcept (GraphState.init [] file.name input)
  let op := Operation.batch [⟨file.name, "loop.mjs", [1], .declared []⟩]
    [(file.name, ["loop.mjs"])] .checked
  let next ← IO.ofExcept ((s.apply op []).mapError (·.reason))
  let .ordered saved := next.layout.proof | throw (IO.userError "expected ordered loop move")
  let pair : CheckedProbePair next.installed next.layout.installed :=
    ⟨(← IO.ofExcept next.originalLink).link, ← IO.ofExcept next.layout.link⟩
  let before := unitsOf pair.before.linked
  let after := unitsOf pair.after.linked
  unless before.map (·.id) == [0, 1] && after.map (·.id) == [1, 0] &&
      !OrderedMachine.sameStart before after do throw (IO.userError "expected different first actions")
  let some ⟨family⟩ := MachineFamily.orderedFor? [] pair saved |
    throw (IO.userError "missing all-bound loop evidence")
  have _runs (w : World) (hw : HostPromise.Worlds [] w) (d : Display) (n : Nat) :
      Machine.runProgram w d n next.installed = Machine.runProgram w d n next.layout.installed :=
    MachineCheckpoint.transfer (family.before w hw d n)
  for p in [next.installed, next.layout.installed] do
    let .fuel := Machine.runProgram World.probe [] 1 p | throw (IO.userError "unexpected first tick")
    let .ok () _ := Machine.runProgram World.probe [] 128 p | throw (IO.userError "loop startup failed")

public def main (args : List String) : IO Unit := do
  movedLoop
  exportCell
  emptyAtZero
  opaqueCutoff
  -- A missing allocation region is a model stop, not an exhausted tick.
  let binding := Stmt.decl .let_ "x" (.num 1)
  for head in [Stmt.block [binding], .block [.decl .const "x" (.num 1), .decl .let_ "y" (.num 2)],
               .loop [binding] (.bool false) .undef (.block []) false,
               .forOf .const (.name "x") (.var "unread") (.block [])] do
    let link ← IO.ofExcept (checkLink (Program.single [head]))
    let [u] := unitsOf link.linked | throw (IO.userError "expected one scoped head")
    let missing := { link.ready with cells := #[] }
    if (OrderedMachine.exhaustsOne? [u] missing).isSome then
      throw (IO.userError "certified scope entry with a missing region")
    let .unknown (.model "model: no such region") _ := Machine.runUnits 1 [u] missing |
      throw (IO.userError "missing region did not stop lexical allocation")
    unless (OrderedMachine.exhaustsOne? [u] link.ready).isSome do
      throw (IO.userError "valid region did not certify scope entry")
    let .fuel := Machine.runUnits 1 [u] link.ready | throw (IO.userError "scope entry ran its continuation")
  -- Hoisting a function also allocates on the heap. A cell region alone
  -- does not establish success for this block.
  let body := [Stmt.funDecl (.mk (.fixed "f") .normal false [] [] none)]
  let linked ← IO.ofExcept (checkLink (Program.single [.block body]))
  let rows := unitsOf linked.linked
  let missingHeap := { linked.ready with heap := #[] }
  if (OrderedMachine.exhaustsOne? rows missingHeap).isSome then
    throw (IO.userError "certified failed function allocation on block entry")
  let .unknown .. := Machine.runUnits 1 rows missingHeap |
    throw (IO.userError "expected allocation to stop in the missing heap region")
  tinyBounds
  bareRead
  let file :: flags := args | throw (IO.userError "expected an entry file")
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile file))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let op := Operation.move ⟨entry.name, "values.mjs", [0, 1, 2, 3], .exact []⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let .ordered saved := next.layout.proof
    | throw (IO.userError "expected an ordered move")
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let output := next.layout.installed
  let pair : CheckedProbePair next.installed output :=
    ⟨(← IO.ofExcept next.originalLink).link, ← IO.ofExcept next.layout.link⟩
  let left := pair.before.forWorld world next.startupDisplay
  let right := pair.after.forWorld world next.startupDisplay
  let some ⟨family⟩ := MachineFamily.orderedFor? [.ecmascript] pair saved
    | throw (IO.userError "missing all-bounds ordered machine evidence")
  have observed := HostPremises.ecmascript.satisfied_specialize ECMAScriptStartup.world
  let src ← IO.ofExcept (MachineStartup.produce [.ecmascript] next.installed next.startupDisplay 256 observed)
  let dst := MachineStartup.carry src right (family.before world src.admitted next.startupDisplay 256)
  have _normal : Machine.runProgram world next.startupDisplay 256 output = .ok () src.final := dst.normal
  if (MachineStartup.produce [.ecmascript] next.installed next.startupDisplay 1 observed).isOk then
    throw (IO.userError "equal low-fuel outcomes counted as normal startup")
  let alias := fun (u : LinkedUnit) => u.stmt matches .decl .const "alias" (.var "seed")
  let [a] := (OrderedMachine.active left).filter alias | throw (IO.userError "missing source alias")
  let [b] := (OrderedMachine.active right).filter alias | throw (IO.userError "missing moved alias")
  unless a.env != b.env do throw (IO.userError "the alias did not change scope")
  let result := fun (u : LinkedUnit) => u.stmt matches .decl .const "result" (.call ..)
  let [call] := (OrderedMachine.active left).filter result | throw (IO.userError "missing source call")
  let [moved] := (OrderedMachine.active right).filter result | throw (IO.userError "missing split call")
  unless call.env != moved.env do throw (IO.userError "the call did not change scope")
  for fuel in [0, 1, 2, 3, 4, 5, 6, 7, 256] do
    have _afterDrain := MachineCheckpoint.transfer (family.before world src.admitted next.startupDisplay fuel)
    if fuel < 8 then
      let .fuel := Machine.runProgram world next.startupDisplay fuel output
        | throw (IO.userError "short bound completed the asynchronous split")
  let some _ := transferSchedule [.ecmascript] left right 248
    | throw (IO.userError "ordered machine transfer failed")
  -- The async activation retains its captures, not the wider caller scope.
  let originalScope ← checkDelivery left 42
  let splitScope ← checkDelivery right 42
  unless originalScope == splitScope && originalScope != call.env && splitScope != moved.env do
    throw (IO.userError "changed caller scope escaped into the saved activation")
  let some originalAlias := originalScope.vars.lookup "alias" | throw (IO.userError "missing captured alias")
  unless call.env.vars.lookup "alias" == some originalAlias do throw (IO.userError "wrong alias")
  -- Redirect only one capture. Both bindings start at 40. After the
  -- job writes twin, changing the uncalled reader leaves startup intact.
  let retained := flags == ["retained"]
  let (localName, other) := if retained then ("twin", "alias") else ("alias", "twin")
  let wrong := { output with modules := output.modules.map fun m =>
    if m.name != entry.name then m else
      { m with imports := m.imports.map fun i =>
        { i with names := i.names.map fun (src, dst) => (if dst == localName then other else src, dst) } } }
  let redirected := (← IO.ofExcept (checkLink wrong)).forWorld world next.startupDisplay
  let redirectedScope ← checkDelivery redirected (if retained then 42 else 12)
  unless (redirectedScope == originalScope) == retained do throw (IO.userError "unexpected changed frame")
  unless retained || redirectedScope.vars.lookup "alias" == call.env.vars.lookup "twin" do
    throw (IO.userError "wrong redirected capture")
  if retained then
    let reader := fun (u : LinkedUnit) => u.stmt matches .decl .const "read" (.func _)
    let [u] := (OrderedMachine.active left).filter reader | throw (IO.userError "missing reader")
    let [v] := (OrderedMachine.active right).filter reader | throw (IO.userError "missing split reader")
    let [z] := (OrderedMachine.active redirected).filter reader | throw (IO.userError "missing wrong reader")
    unless u.env != v.env && v.env.vars.lookup "twin" != z.env.vars.lookup "twin" do
      throw (IO.userError "expected a changed scope and a redirected capture")
  if (transferSchedule [.ecmascript] left redirected 248).isSome then
    throw (IO.userError "accepted a changed capture")
