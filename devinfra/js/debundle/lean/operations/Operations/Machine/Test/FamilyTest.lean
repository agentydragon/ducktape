module

import Operations.Startup.Transfer
import Operations.SuspendExchange
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open MachineFamily

-- Reject any host event out of order. Only the actual retained callback
-- returning 7 enables the decision, and only the resumed job can report.
private abbrev world (reply : Request) (report := true) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle 0] false, [] =>
      (.done (.prim .undef), ["register"])
    | .host "decide" (.prim .undef) [.prim (.num 7)] false, ["register"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.num 7)], ["callback"])
    | .value (.prim (.num 7)), ["callback"] => (reply, ["answered"])
    | .host "report" (.prim .undef) [.prim (.num n)] false, ["answered"] =>
      if report then (.done (.prim .undef), [if n == 7 then "seven" else if n == 2 then "two" else "wrong"])
      else (.unknown "unanswered report", [])
    | _, s => (.unknown "unexpected interaction", s)

private def split (text : String) (cellIds := [1, 3]) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let values := "main/values.mjs"
  let cell := "main/cell.mjs"
  let batch := Operation.batch [⟨entry, values, [0, 2], .declared []⟩, ⟨entry, cell, cellIds, .declared []⟩]
    [(entry, [values, cell])]
  let ops := [batch, .rename ⟨cell, "receive", "deliver"⟩]
  IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)

/-- The checkpoint theorem uses the actual budget, including zero. -/
private theorem small {p q : Program} (family : Checked p q) (w : World) (d : Display) (fuel : Nat) :
    beforeJobs w d fuel p = beforeJobs w d fuel q ∧
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q :=
  ⟨family.before w d fuel, family.run w d fuel⟩

private def exercise {p q} (family : Checked p q) (d : Display) (reply : Request)
    (error : Option Val) (expected : Float) : IO Unit := do
  let w := world reply
  let observed ← IO.ofExcept (family.branch w d 256 error)
  have _production := observed.target.run
  let s := observed.paused
  let t := observed.final
  let some cells := exports w q | throw (IO.userError "target exports missing")
  let some live := cells.lookup "current" | throw (IO.userError "live cell missing")
  let some send := cells.lookup "send" | throw (IO.userError "callback missing")
  let some watch := cells.lookup "watch" | throw (IO.userError "promise missing")
  let some (.obj promise) := (s.cellAt watch).bind Binding.value | throw (IO.userError "lost promise")
  let some callback := s.world.handed[0]? | throw (IO.userError "missing host handle")
  unless SuspendExchange.waiting s watch promise false && s.world.state == ["answered"] &&
      t.world.state == [if expected == 7 then "seven" else "two"] && t.jobs.isEmpty &&
      (t.objAt promise).bind Obj.promise == some (.fulfilled .undef) do
    throw (IO.userError "lost suspended observer or report")
  for state in [s, t] do
    unless state.world.handed[0]? == some callback && state.cellAt live == some ⟨some (.num expected), true⟩ &&
        (state.cellAt send).bind Binding.value == some (.obj callback) do
      throw (IO.userError "wrong retained identity or live export")

/-- Exercise the actual startup gates. An exact schedule transfer must
still refuse an unanswered host request, user throw or failed drain. -/
private def startup (graph : GraphState) (w : World) (normal : Bool) : IO Unit := do
  let .isTrue empty := (inferInstance : Decidable (graph.promises = []))
    | throw (IO.userError "unexpected promises")
  let .isTrue exactLevel := (inferInstance : Decidable (graph.layout.strength = .allOutcomes))
    | throw (IO.userError "expected all outcomes")
  have allowed : HostPromise.Worlds graph.promises w := by simp [empty, HostPromise.Worlds]
  let d := graph.startupDisplay
  let pair : CheckedProbePair graph.installed graph.layout.installed :=
    ⟨(← IO.ofExcept graph.originalLink).link, ← IO.ofExcept graph.layout.link⟩
  let l := pair.before.forWorld w d
  let r := pair.after.forWorld w d
  let some _ := transferSchedule graph.promises l r (referenceFuel - 8)
    | throw (IO.userError "no schedule transfer")
  let result := checkWorldStartup graph.installed graph.layout.installed d allowed
  unless result.isOk == normal do throw (IO.userError "unexpected startup verdict")
  if normal then
    let ⟨source⟩ ← show IO (PLift (StartupCompletes graph.promises graph.installed d w referenceFuel)) from
      match hit : Machine.runProgram w d referenceFuel graph.installed with
      | .ok () final => pure ⟨allowed, final, hit⟩
      | _ => throw (IO.userError "expected normal reference run")
    let _ ← IO.ofExcept (checkStartup source ⟨pair, graph.layout.proof⟩ exactLevel)

/-- Keep unit identities fixed when changing execution order. The suffix
can throw even though both exchanged initializers complete normally. -/
private def checkPlacement : IO Unit := do
  let program := fun (body : List (Nat × Stmt)) =>
    Program.mk "main" [⟨"main", [], body, []⟩]
  let idle := (0, Stmt.varDecl "unused")
  let text := (1, Stmt.expr (.str "marker"))
  let number := (2, Stmt.expr (.num 7))
  let flag := (3, Stmt.expr (.bool false))
  let empty := (4, Stmt.expr .null)
  let missing := (5, Stmt.expr .undef)
  let ending := (6, Stmt.throw (.str "stop"))
  let source := program [idle, text, flag, empty, missing, number, ending]
  let target := program [number, idle, text, flag, empty, missing, ending]
  let pair ← IO.ofExcept (checkProbePair source target)
  let checked ← IO.ofExcept (MachineFamily.require pair)
  for fuel in [0, 1, 2, 3, 4, 5, 6, 7, 8] do
    have _same := small checked World.probe [] fuel
    match beforeJobs World.probe [] fuel target with
    | .fuel => unless fuel < 4 do throw (IO.userError "late scalar exhaustion")
    | .throw (.str "stop") _ => unless fuel ≥ 4 do throw (IO.userError "early suffix throw")
    | _ => throw (IO.userError "unexpected scalar placement result")
  let changed := program [number, idle, text, flag, empty, missing, (6, .throw (.str "changed"))]
  let bad ← IO.ofExcept (checkProbePair source changed)
  if (MachineFamily.require bad).isOk then
    throw (IO.userError "accepted a changed suffix")
  -- A changed suffix rules out the static route. The shared throw still
  -- settles the full schedules before any displaced row can run.
  let stopped ← IO.ofExcept (checkProbePair (program [ending, text, number, flag])
    (program [ending, number, text, (3, .expr (.bool true))]))
  let stopWork := prepare stopped (OrderedMachine.scheduleRows stopped)
  if stopWork.suffix.get.isOk then throw (IO.userError "accepted a changed unreachable suffix")
  let some ⟨same⟩ := MachineRoute.before? [] stopped.before stopped.after 0 (some (.linked stopped))
    | throw (IO.userError "missed the common throw")
  have _run := MachineCheckpoint.transfer same
  -- Without placement evidence the standalone checker must resolve the
  -- exported cell itself, even when both initializers write the same value.
  let a := (0, Stmt.decl .const "a" (.num 7))
  let b := (1, Stmt.decl .const "b" (.num 7))
  let publish := fun body name => Program.mk "main" [⟨"main", [], body, [("result", name)]⟩]
  let original := publish [a, b] "a"
  let swapped ← IO.ofExcept (checkProbePair original (publish [b, a] "a"))
  discard <| IO.ofExcept (MachineFamily.require swapped)
  let redirected ← IO.ofExcept (checkProbePair original (publish [b, a] "b"))
  let .error _ := MachineFamily.require redirected
    | throw (IO.userError "missed a redirected public cell")
  let table := (0, Stmt.decl .const "table" (.arr [.str "item"]))
  let copy := (2, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")]))
  let dense ← IO.ofExcept (checkProbePair (program [table, text, copy]) (program [table, copy, text]))
  let rows := OrderedMachine.scheduleRows dense
  let work := prepare dense rows
  -- An explicit cut after the shared table misses the exchange.
  let .error "expected an exchange" := MachineFamily.schedule dense 1 rows
    | throw (IO.userError "accepted a cut before the displaced units")
  if (MachineFamily.require work.pair).isOk then
    throw (IO.userError "accepted a spread without native iteration")
  let .exchanged _ _ none _ ← IO.ofExcept (checkLinkedMove [.nativeArrayIteration] dense true)
    | throw (IO.userError "missing exact spread proof")
  let transfer := fun steps => MachineRoute.before? [.nativeArrayIteration] dense.before dense.after 0
    (some (.script work (.supplied steps)))
  unless (transfer (some [1])).isSome do throw (IO.userError "missed a checked spread transfer")
  for stale in [none, some [], some [0], some [1,0,0]] do
    if (transfer stale).isSome then throw (IO.userError "spread bypassed supplied positions")

/-- Changing the unused declaration prevents a proof from the full
schedule. Only the active rows can justify the reversed writes. -/
private def checkReversal : IO Unit := do
  let count := 32
  let writes := (List.range count).map fun i => (i, Stmt.decl .const s!"x{i}" (.num (Float.ofNat i)))
  let program := fun unused body =>
    Program.mk "main" [⟨"main", [], (count, .varDecl unused) :: body, [("result", "x0")]⟩]
  let p := program "unused" writes
  let q := program "renamed" writes.reverse
  let pair ← IO.ofExcept (checkProbePair p q)
  let work := prepare pair (OrderedMachine.scheduleRows pair)
  let some steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
    | throw (IO.userError "missing reversal script")
  unless steps.length == count * (count - 1) / 2 do throw (IO.userError "wrong inversion count")
  let before := fun route => MachineRoute.before? [] pair.before pair.after 0 (some route)
  let some ⟨same⟩ := before (.linked pair) | throw (IO.userError "refused disjoint writes")
  have _run := MachineCheckpoint.transfer same
  unless (before (.script work (some steps))).isSome do throw (IO.userError "refused the saved reversal")
  for bad in [none, some [], some steps.tail] do
    if (before (.script work bad)).isSome then throw (IO.userError "replaced an invalid saved script")

private def checkVarSeed (kind : DeclKind) : IO Unit := do
  let program := fun body => Program.mk "main" [⟨"main", [], body, []⟩]
  let seed := (0, Stmt.decl .var "seed" (.num 7))
  let alias := (1, Stmt.decl kind "alias" (.var "seed"))
  let marker := (2, Stmt.decl .const "marker" (.num 2))
  let source := program [seed, alias, marker]
  let target := program [seed, marker, alias]
  let family ← IO.ofExcept (MachineFamily.check source target)
  let pair ← IO.ofExcept (checkProbePair source target)
  discard <| IO.ofExcept (MachineFamily.require pair)
  for fuel in [0, 1, 2, 3, 4, 5, 6, 7, 8, 12] do
    have _same := small family World.probe [] fuel

  let early := program [alias, seed, marker]
  if (MachineFamily.check source early).isOk then
    throw <| IO.userError "accepted a copy before the var seed"
  let .ok sourceLink := checkLink source | throw <| IO.userError "var source link"
  let .ok earlyLink := checkLink early | throw <| IO.userError "early var link"
  let [_, sourceAlias, _] := unitsOf sourceLink.linked | throw <| IO.userError "var source rows"
  let [earlyAlias, _, _] := unitsOf earlyLink.linked | throw <| IO.userError "early var rows"
  let some sourceCell := sourceAlias.env.vars.lookup "alias" | throw <| IO.userError "source alias cell"
  let some earlyCell := earlyAlias.env.vars.lookup "alias" | throw <| IO.userError "early alias cell"
  let .ok () sourceFinal := Machine.runUnits 64 (unitsOf sourceLink.linked) sourceLink.ready
    | throw <| IO.userError "var source run"
  let .ok () earlyFinal := Machine.runUnits 64 (unitsOf earlyLink.linked) earlyLink.ready
    | throw <| IO.userError "early var run"
  unless (sourceFinal.cellAt sourceCell).bind Binding.value == some (.num 7) &&
      (earlyFinal.cellAt earlyCell).bind Binding.value == some .undef do
    throw <| IO.userError "the var seed control did not distinguish read order"

/-- Moving a read between two live positions is safe. Crossing the
declaration instead would expose the temporal dead zone. -/
private def checkDiscardedRead : IO Unit := do
  let program := fun body => Program.mk "main" [⟨"main", [], body, []⟩]
  let init := (0, Stmt.decl .const "x" .undef)
  let read := (1, Stmt.expr (.var "x"))
  let marker := (2, Stmt.decl .const "marker" (.num 2))
  let source := program [init, read, marker]
  let target := program [init, marker, read]
  let pair ← IO.ofExcept (checkProbePair source target)
  let family ← IO.ofExcept (MachineFamily.require pair)
  for fuel in [0, 1, 2, 3, 4] do
    have _same := small family World.probe [] fuel
    match beforeJobs World.probe [] fuel target with
    | .fuel => unless fuel < 4 do throw (IO.userError "live read exhausted at four ticks")
    | .ok () _ => unless fuel == 4 do throw (IO.userError "live read completed too early")
    | _ => throw (IO.userError "discarding an initialized undefined stopped")
  let tdz ← IO.ofExcept (checkProbePair source (program [read, init, marker]))
  let work := prepare tdz (OrderedMachine.scheduleRows tdz)
  if (MachineRoute.before? [] tdz.before tdz.after 0 (some (.linked tdz))).isSome ||
      (MachineRoute.before? [] tdz.before tdz.after 0 (some (.script work (some [0])))).isSome ||
      (MachineFamily.require work.pair).isOk then
    throw (IO.userError "accepted the read before initialization")

/-- A marker may cross a name assignment; a consumer may not see
the stale value. Compare the linked cell at the first successful tick. -/
private def checkAssignment : IO Unit := do
  let program := fun body => Program.mk "main" [⟨"main", [], body, []⟩]
  let init := (0, Stmt.decl .let_ "x" (.num 0))
  let seed := (1, Stmt.decl .const "seed" (.num 7))
  let marker := (3, Stmt.decl .const "marker" (.num 2))
  let consumer := (3, Stmt.decl .const "marker" (.var "x"))
  for rhs in [Expr.num 7, .var "seed"] do
    let write := (2, Stmt.expr (.assign (.var "x") rhs))
    let source := program [init, seed, write, marker]
    let target := program [init, seed, marker, write]
    let pair ← IO.ofExcept (checkProbePair source target)
    let family ← IO.ofExcept (MachineFamily.require pair)
    let [row, _, _, _] := unitsOf pair.after.linked | throw (IO.userError "missing assignment rows")
    let some dest := row.env.vars.lookup "x" | throw (IO.userError "missing assignment destination")
    for fuel in [:9] do
      have _same := small family World.probe [] fuel
      match beforeJobs World.probe [] fuel target with
      | .fuel => unless fuel < 8 do throw (IO.userError "assignment exhausted at eight ticks")
      | .ok () final =>
        unless fuel == 8 && final.cellAt dest == some ⟨some (.num 7), true⟩ do
          throw (IO.userError "wrong assignment budget or cell value")
      | _ => throw (IO.userError "unexpected assignment outcome")
    let stale ← IO.ofExcept (checkProbePair (program [init, seed, write, consumer])
      (program [init, seed, consumer, write]))
    if (MachineFamily.require stale).isOk then
      throw (IO.userError "moved an assignment past its consumer")
    let frozen := (0, Stmt.decl .const "x" (.num 0))
    let invalid ← IO.ofExcept (checkProbePair (program [frozen, seed, write, marker])
      (program [frozen, seed, marker, write]))
    if (MachineFamily.require invalid).isOk then
      throw (IO.userError "accepted a write to a constant")
    let early ← IO.ofExcept (checkProbePair source (program [write, seed, init, marker]))
    if (MachineFamily.require early).isOk then
      throw (IO.userError "accepted a write before initialization")

/-- Both shortest words for reversal are valid. Script provenance
cannot excuse an unrelated swap or a redundant round trip. -/
private def checkPlanBoundary : IO Unit := do
  let prog := fun body => Program.mk "main" [⟨"main", [], body, []⟩]
  let a := (0, Stmt.decl .var "a" (.num 7))
  let b := (1, Stmt.decl .const "b" (.var "a"))
  let t := (2, Stmt.throw (.bool true))
  let c := (3, Stmt.decl .const "c" (.num 1))
  let d := (4, Stmt.decl .const "d" (.num 2))
  let x := (5, Stmt.decl .const "x" (.num 3))
  let rev ← IO.ofExcept (checkProbePair (prog [c,d,x]) (prog [x,d,c]))
  let work := prepare rev (OrderedMachine.scheduleRows rev)
  for (steps,valid) in [(some [0,1,0],true), (some [1,0,1],true), (none,false), (some [],false),
      (some [0,0,1],false), (some [0,1,2],false), (some [1,0,1,0,0],false)] do
    let lazyPlan : SuspendExchange.PrefixPlan := ⟨Thunk.mk fun _ => steps.map .ofList⟩
    for plan in [SuspendExchange.PrefixPlan.supplied steps, lazyPlan] do
      unless (MachineRoute.before? [] rev.before rev.after 0 (some (.script work plan))).isSome == valid do
        throw (IO.userError s!"wrong script verdict for {repr steps}")
  let changed ← IO.ofExcept (checkProbePair (prog [a,b]) (prog [b,a]))
  let .error refused := checkMoveNaming [] changed true
    | throw (IO.userError "accepted an early read of undefined")
  unless refused.scheduleFailure.bind (·.bindingConflict) == some ⟨0,1,.writeRead⟩ do
    throw (IO.userError s!"missing binding conflict: {refused.reason}")
  let both ← IO.ofExcept (checkProbePair (prog [a,b,t,c,d]) (prog [b,a,t,d,c]))
  let .exchanged _ _ (some refusal) _ ← IO.ofExcept (checkLinkedMove [] both true)
    | throw (IO.userError "expected an observable throw with an exact refusal")
  unless refusal.get.bindingConflict == some ⟨0,1,.writeRead⟩ do
    throw (IO.userError s!"lost binding conflict on preview: {refusal.get.reason}")
  let some inv := refusal.get.exchangeInventory.get | throw (IO.userError "missing refusal inventory")
  unless inv.checked == 1 && inv.refusals == #[(0,1)] && inv.untested == #[(3,4)] do
    throw (IO.userError "counted an exchange after the failed prefix")

public def main (args : List String) : IO Unit := do
  checkPlanBoundary
  checkPlacement
  checkReversal
  checkVarSeed .const
  checkVarSeed .var
  checkDiscardedRead
  checkAssignment
  let [path] := args | throw (IO.userError "expected the denial fixture")
  let text ← IO.FS.readFile path
  let graph ← split text
  let d := graph.startupDisplay
  unless d.any (fun (_, name) => name == "deliver") do throw (IO.userError "lost rename")
  let family ← IO.ofExcept (MachineFamily.check graph.installed graph.layout.installed)
  have _zero := small family World.probe d 0
  let grant := Request.done (.prim (.bool true))
  let denial := Request.done (.prim (.bool false))
  let refusal := Request.throw (.prim (.str "refused"))
  startup graph (world grant) true
  startup graph (world refusal) false
  startup graph (world (.unknown "no answer")) false
  startup graph (world grant false) false
  -- Keep the global registration but resolve the second call lexically.
  let direct ← split (text.replace "decide(grant)" "receive(grant)")
  let w := world grant
  let localCall := { w with talk := fun event state =>
    match event, state with
    | .host "report" (.prim .undef) [.prim (.num 7)] false, ["register"] =>
      (.done (.prim .undef), ["seven"])
    | _, _ => w.talk event state }
  startup direct localCall true
  let l := (← IO.ofExcept (checkLink graph.installed)).forWorld localCall d
  let r := (← IO.ofExcept (checkLink direct.layout.installed)).forWorld localCall d
  if (transferSchedule graph.promises l r 248).isSome then
    throw (IO.userError "accepted changed callback resolution")
  exercise family d grant none 7
  exercise family d denial none 2
  exercise family d refusal (some (.str "refused")) 7
  -- Moving deny across marker needs the live value of grant. The resumed
  -- job must see that value even on the denial branch.
  let aliased ← split (text.replace "let live = 0;\nconst deny = 2;"
    "const marker = 0;\nconst deny = grant;\nlet live = 0;") [1, 3, 4]
  let read ← IO.ofExcept (MachineFamily.check aliased.installed aliased.layout.installed)
  have _one := small read World.probe aliased.startupDisplay 1
  exercise read aliased.startupDisplay denial none 7
  if (family.branch (world grant) d 8 none).isOk ||
      (family.branch (world (.unknown "no answer")) d 256 none).isOk ||
      (family.branch (world refusal) d 256 none).isOk ||
      (family.branch (world refusal) d 256 (some (.str "other"))).isOk ||
      (family.branch (world grant false) d 256 none).isOk then
    throw (IO.userError "accepted an incomplete or unexpected ending")
  -- Check each alternative against the original installed program.
  -- On grant the denial-only mutation has no effect.
  for (old, replacement) in [("receive(deny)", "receive(grant)"),
      ("decide(grant)", "decide(deny)"), ("live as current", "live as other")] do
    let changed ← split (text.replace old replacement)
    if (MachineFamily.check graph.installed changed.layout.installed).isOk then
      throw (IO.userError s!"accepted changed {old}")
  -- The argument is evaluated in the moved scope before the host callback.
  let compound ← split (text.replace "decide(grant)" "decide(grant + 0)")
  let computed ← IO.ofExcept (MachineFamily.check compound.installed compound.layout.installed)
  exercise computed compound.startupDisplay grant none 7
  exercise computed compound.startupDisplay denial none 2
  exercise computed compound.startupDisplay refusal (some (.str "refused")) 7
  let changed ← split (text.replace "decide(grant)" "decide(deny + 0)")
  if (MachineFamily.check compound.installed changed.layout.installed).isOk then
    throw (IO.userError "accepted a changed binding inside the argument")
