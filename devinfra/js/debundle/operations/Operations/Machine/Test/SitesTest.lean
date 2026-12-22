module

import Operations.Graph.Trace
import Operations.Machine.Sites
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MachineSites

private inductive Answer where
  | grant | deny | refuse | decline

private inductive Phase where
  | initial | registered | entered | answered | reported (v : Float)

private abbrev host (answer : Answer) : World where
  σ := Phase
  init := .initial
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", .initial => some (.identity "register", .initial)
    | .binding "decide", .registered => some (.identity "decide", .registered)
    | .binding "report", .answered => some (.identity "report", .answered)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle 0] false, .initial =>
      (.done (.prim (.bool true)), .registered)
    | .host "decide" (.prim .undef) [.prim (.num v)] false, .registered =>
      (.call (.handle 0) (.prim .undef) [.prim (.num v)], .entered)
    | .value (.prim (.num _)), .entered =>
      match answer with
      | .grant => (.done (.prim (.bool true)), .answered)
      | .deny => (.done (.prim (.bool false)), .answered)
      | .refuse => (.throw (.prim (.str "refused")), .answered)
      | .decline => (.unknown "no answer", .entered)
    | .host "report" (.prim .undef) [.prim (.num v)] false, .answered =>
      (.done (.prim .undef), .reported v)
    | _, s => (.unknown "unexpected interaction", s)

private def graph (arg : String) : IO GraphState := do
  let source := "const grant = 7; let live = 0; const deny = 2;" ++
    "function receive(next) { live = next; return live; }" ++
    "async function observe() { await 0; report(live); }" ++
    "const registered = register(receive); const staged = receive(deny); const watch = observe();" ++
    "const permitted = decide(" ++ arg ++ "); const seen = receive(live); if (!permitted) receive(deny);" ++
    "export { registered, watch, live as current, receive as send };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] "entry.mjs" input)

private def exercise (answer : Answer) (p : Program) (d : Display) (expected : Float) : IO Unit := do
  let l := (← IO.ofExcept (checkLink p)).forWorld (host answer) d
  let names ← IO.ofExcept (EntryExports.resolve p.entry l.linked)
  let some live := names.lookup "current" | throw (IO.userError "missing live export")
  let some send := names.lookup "send" | throw (IO.userError "missing callback export")
  let some reg := names.lookup "registered" | throw (IO.userError "missing registration export")
  let units := unitsOf l.linked
  let start := units.findIdx fun u => match u.stmt with
    | .decl .const "registered" _ => true
    | _ => false
  let a ← IO.ofExcept (first l 241 start)
  let some (.obj fn) := (a.cut.atCall.cellAt send).bind Binding.value
    | throw (IO.userError "missing callback")
  unless a.cut.callee == .host "register" && a.cut.argument == .obj fn && a.cut.result == reg &&
      a.cut.atCall.jobs.isEmpty do throw (IO.userError "wrong first cut")
  if (a.next 0).isOk then throw (IO.userError "global cut accepted lexical call")
  let staged ← IO.ofExcept (a.next 0 .lexical)
  let _ ← IO.ofExcept (staged.cut.expect (.obj fn) (.num 2))
  if (staged.next 0 .lexical).isOk then throw (IO.userError "accepted intervening nullary call")
  if (staged.next 1 .lexical).isOk then throw (IO.userError "lexical cut accepted global call")
  let b ← IO.ofExcept (staged.next 1)
  unless b.cut.callee == .host "decide" && b.cut.argument == .num expected &&
      b.cut.atCall.world.handed[0]? == some fn && b.cut.atCall.jobs.size == 1 &&
      (b.cut.atCall.cellAt reg).bind Binding.value == some (.bool true) do
    throw (IO.userError "changed operand, lost registration or missing suspension")
  let _ ← IO.ofExcept (b.cut.expect (.host "decide") (.num expected))
  if expected != 7 && (b.cut.expect (.host "decide") (.num 7)).isOk then
    throw (IO.userError "accepted changed operand")
  have _before := b.reached.before
  have _program := b.reached.program
  let finalValue := match answer with | .deny => 2.0 | _ => expected
  let checkReport {choice : Answer} (t : State (host choice)) : IO Unit := do
    let .reported v := t.world.state | throw (IO.userError "missing report")
    unless v == finalValue && t.jobs.isEmpty do throw (IO.userError "wrong report")
  match answer, b.cut.resume b.cut.production with
  | .decline, .unknown _ t =>
    if (b.next 0 .lexical).isOk || t.jobs != b.cut.atCall.jobs then
      throw (IO.userError "declined decision advanced the cursor or ran a job")
  | .refuse, .throw (.str "refused") t =>
    if (b.next 0 .lexical).isOk then throw (IO.userError "cursor advanced after throw")
    unless t.jobs == b.cut.atCall.jobs && (t.cellAt live).bind Binding.value == some (.num expected) &&
        (t.cellAt b.cut.result).bind Binding.value == none do
      throw (IO.userError "throw lost pending work or ran the suffix")
    let .ok () drained := Machine.drainJobs 256 256 t | throw (IO.userError "checkpoint failed")
    checkReport drained
  | .grant, .ok () t | .deny, .ok () t =>
    let seen ← IO.ofExcept (b.next 0 .lexical)
    let _ ← IO.ofExcept (seen.cut.expect (.obj fn) (.num expected))
    if expected != 2 && (seen.cut.expect (.obj fn) (.num 2)).isOk then
      throw (IO.userError "accepted stale lexical argument from before reentry")
    if (seen.cut.expect (.host "decide") (.num expected)).isOk then
      throw (IO.userError "accepted stale callee")
    have _mixed := seen.reached.program
    unless t.jobs == b.cut.atCall.jobs && (t.cellAt live).bind Binding.value == some (.num finalValue) do
      throw (IO.userError "wrong pre-drain state")
    let .ok () drained := Machine.drainJobs 256 256 t | throw (IO.userError "drain failed")
    checkReport drained
  | _, _ => throw (IO.userError "unexpected decision completion")


private def hostLiteral : IO Unit := do
  let p := Program.single [
    .funDecl (.mk (.fixed "watch") .normal false [] [.ret (.bool true)]),
    .decl .const "registered" (.call (.host "register") [.var "watch"])]
  let link := (← IO.ofExcept (checkLink p)).forWorld (host .grant) []
  if (first link 17 1 .global).isOk || (first link 17 1 .lexical).isOk then
    throw (IO.userError "a host literal was accepted as a binding read")
  let cursor ← IO.ofExcept (first link 17 1 .host)
  let .obj fn := cursor.cut.argument | throw (IO.userError "missing literal call argument")
  let _ ← IO.ofExcept (cursor.cut.expect (.host "register") (.obj fn))
  have _program := cursor.reached.program
  let .ok () final := cursor.cut.resume cursor.cut.production
    | throw (IO.userError "literal registration did not return")
  unless final.world.handed[0]? == some fn &&
      final.cellAt cursor.cut.result == some ⟨some (.bool true), false⟩ do
    throw (IO.userError "literal registration lost the callback or result")

public def main : IO Unit := do
  hostLiteral
  let base ← graph "grant"
  for answer in [Answer.grant, .deny, .refuse, .decline] do
    exercise answer base.installed base.startupDisplay 7
  let link := (← IO.ofExcept (checkLink base.installed)).forWorld (host .grant) base.startupDisplay
  let units := unitsOf link.linked
  let start := units.findIdx fun u => match u.stmt with
    | .decl .const "registered" _ => true
    | _ => false
  if (first link 241 start .host).isOk then throw (IO.userError "literal cut accepted a global read")
  let low ← IO.ofExcept (first link 0 start)
  let .fuel := beforeJobs (host .grant) base.startupDisplay 15 base.installed
    | throw (IO.userError "control should exhaust its budget")
  let .fuel := low.cut.resume low.cut.production
    | throw (IO.userError "cut hid exhausted machine")
  let changed ← graph "deny"
  exercise .grant changed.installed changed.startupDisplay 2
