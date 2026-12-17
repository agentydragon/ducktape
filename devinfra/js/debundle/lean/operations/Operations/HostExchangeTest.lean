module

import Operations.DisplayMove
import Operations.HostExchangeWriter
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.HostExchange

private abbrev host (fail : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | .binding "choose", s => some (.identity "choose", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle _] false, [] =>
      (.done (.prim (.bool true)), ["registered"])
    | .host "choose" (.prim .undef) [.prim (.bool true)] false, ["registered"] =>
      if fail then (.throw (.prim (.str "offline")), ["registered", "throw"])
      else (.done (.prim (.num 42)), ["registered", "return"])
    | _, s => (.unknown "unexpected request", s)

-- Move the prefix to a provider with the ordinary exact layout checker.
-- Preserve the decoder's IDs when proposing the remaining exchange.
private def exampleGraph (decl body : String) (bindings := "") : IO (GraphState × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource (
    "const ask = choose; " ++ bindings ++ "function saved() { " ++ body ++ " } " ++
    "const ready = !!!!register(saved); " ++ decl ++ " export const result = ask(ready);"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move : MoveOperation := ⟨file.name, "provider.mjs", [0], .exact []⟩
  let split ← IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))
  let p := split.checked.program
  let some m := p.find file.name | throw (IO.userError "missing entry")
  let call :: pivot :: earlier := m.body.reverse | throw (IO.userError "missing exchange")
  let target := { m with body := earlier.reverse ++ [call, pivot] }
  return (split, { p with modules := p.modules.map fun part => if part.name == m.name then target else part })

private def successful (fail : Bool) : IO Unit := do
  let (split, candidate) ← exampleGraph "const flag = true;" "return ready;"
  let checked ← IO.ofExcept (checkInstalled split candidate (host fail) 96 2)
  have _preserved := checked.equivalent checked.installed
  let c := checked.proof
  unless c.operation == "choose" && c.site.argument == .bool true &&
      c.state.world.state == ["registered"] && c.state.world.handed.size == 1 do
    throw (IO.userError "missing earlier host effect or wrong request")
  let some result := c.entries.lookup "result" | throw (IO.userError "missing live result")
  let p := Machine.runProgram (host fail) split.startupDisplay 100 split.installed
  let q := Machine.runProgram (host fail) split.startupDisplay 100 checked.output
  match p, q with
  | .ok () a, .ok () b =>
    unless !fail && a.world.state == ["registered", "return"] &&
        (a.cellAt result).bind Binding.value == some (.num 42) &&
        (a.cellAt c.cell).bind Binding.value == some (.bool true) &&
        (StateMatch.state a b).isSome do
      throw (IO.userError "the normal reply did not join")
  | .throw (.str "offline") a, .throw (.str "offline") b =>
    unless fail && a.world.state == ["registered", "throw"] &&
        a.cellAt result == some ⟨none, false⟩ && a.cellAt c.cell == some ⟨some (.bool true), false⟩ &&
        b.cellAt c.cell == some ⟨none, false⟩ && (StateMatch.state a (b.assign c.cell (.bool true))).isSome do
      throw (IO.userError "lost the private difference on throw")
  | _, _ => throw (IO.userError "unexpected endings")
  let .error "incomplete prefix" := checkInstalled split candidate (host fail) 0 2
    | throw (IO.userError "accepted an exhausted prefix")

private def refused (decl callback : String) : IO Unit := do
  let (split, candidate) ← exampleGraph decl ("return " ++ callback ++ ";")
  let .error "exposed initializer" := checkInstalled split candidate (host true) 96 2
    | throw (IO.userError "did not reject the exposed private cell")

  -- Both schedules return the same result on the ordinary branch. Only
  -- the throw leaves the retained callback with different reads.
  if callback == "flag" then
    let output ← IO.ofExcept (LinkedInput.installTemplates candidate split.templates)
    let invokeSaved (p : Program) : IO (Res (host true) Val) := do
      let .throw (.str "offline") t := Machine.runProgram (host true) split.startupDisplay 100 p
        | throw (IO.userError "did not throw after registration")
      let .ok saved u := fromW (.handle 0) t | throw (IO.userError "lost callback")
      return Machine.call 100 saved .undef [] u
    let .ok (.bool true) _ ← invokeSaved split.installed | throw (IO.userError "missing earlier write")
    let .throw (.error .reference _) _ ← invokeSaved output | throw (IO.userError "missed callback TDZ")

private def request {p q r : Program} {d : Display} {n : Nat}
    (c : Certificate p q (host true) d n) (link : CheckedLink r (host true) d)
    (count : Nat) (s : State (host true)) : Except String (AtRequest c r 85 s) := do
  let ⟨cut, reached⟩ ← MachineDirectCall.locate link 85 count
  let ⟨operands⟩ ← cut.expect c.site.callee c.site.argument
  let ⟨result⟩ ← DisplayMove.verify (cut.result = c.site.result) "different destination"
  let some ⟨state⟩ := StateMatch.state cut.atCall s | throw "wrong state at dispatch"
  let ⟨route⟩ ← DisplayMove.verify (ExternalCall.eligible s c.operation .undef [c.site.argument])
    "not a host conversation"
  return ⟨cut, reached, operands, result, state, route⟩

-- Both schedules publish the same namespace, even in the bad pair. The
-- twin agrees at the throw and only misses the subsequent retained write.
open DisplayMove (inspectValue verify) in
private def writerAfterThrow (redirect : Bool) : IO Unit := do
  let target := if redirect then "twin" else "live"
  let bindings := "export let live = false; let twin = false; export { " ++ target ++ " as alias }; "
  let (split, candidate) ← exampleGraph "const flag = true;" "live = true;" bindings
  let checked ← IO.ofExcept (checkInstalled split candidate (host true) 96 4)
  let c := checked.proof
  let ⟨some fn, held⟩ := inspectValue c.state.world.handed[0]? | throw (IO.userError "missing registration")
  let ⟨some obj, found⟩ := inspectValue (c.state.objAt fn) | throw (IO.userError "missing writer")
  let some live := c.entries.lookup "live" | throw (IO.userError "missing live export")
  let k : CallbackDelivery.BindingSpec := ⟨fn, 0, "live", live, "live", "alias"⟩
  let ⟨none, plain⟩ := inspectValue obj.proxy | throw (IO.userError "unexpected proxy")
  let ⟨some (.closure (.mk (.binding key) .normal false []
      [.expr (.assign (.var "live") (.bool true))] site) closed []), code⟩ := inspectValue obj.code
    | throw (IO.userError "unexpected writer body")
  let ⟨capture⟩ ← IO.ofExcept (verify (closed.vars.lookup k.lexical = some k.cell) "wrong capture")
  match CallbackDelivery.aliases k c.entries, redirect with
  | .ok ⟨same⟩, false =>
    let ⟨unique⟩ ← IO.ofExcept (verify (c.entries.map Prod.fst).Nodup "duplicate export")
    let ⟨initial⟩ ← IO.ofExcept (verify (c.state.cellAt live = some ⟨some (.bool false), true⟩) "wrong initial value")
    have writes := c.writerAfterThrow (k := k) (key := key) (site := site) (old := false)
      (show ("live" : String) ≠ "alias" by decide) unique same held found plain code capture initial rfl rfl
      ["registered", "throw"] (.str "offline") 84
    let pair ← IO.ofExcept (checkProbePair split.installed checked.output)
    let atFlag := c.state.assign c.cell (.bool c.flag)
    let early ← IO.ofExcept (request c (pair.before.forWorld (host true) split.startupDisplay) 5 atFlag)
    let late ← IO.ofExcept (request c (pair.after.forWorld (host true) split.startupDisplay) 4 c.state)
    let .error "different call state" := MachineDirectCall.compareCuts early.cut late.cut late.reached
      | throw (IO.userError "the private write must preclude a shared cut")
    let ⟨⟨op, phase, arg⟩⟩ ← IO.ofExcept (verify (c.operation = "choose" ∧
      c.state.world.state = ["registered"] ∧ c.site.argument = .bool true) "wrong host request")
    have reply : (host true).talk (.host c.operation (.prim .undef) [.prim (.bool true)] false)
        c.state.world.state = (.throw (.prim (.str "offline")), ["registered", "throw"]) := by
      rw [op, phase]
      rfl
    have _both := c.machineWriter (arg := .bool true) early late arg reply writes
    pure ()
  | .error "different public cell", true => pure ()
  | _, _ => throw (IO.userError "wrong writer alias verdict")
  for (program, flag) in [(split.installed, some (Val.bool true)), (checked.output, none)] do
    let some rows := exports (host true) program | throw (IO.userError "missing exports")
    let some alias := rows.lookup "alias" | throw (IO.userError "missing alias")
    let .throw (.str "offline") s := Machine.runProgram (host true) split.startupDisplay 100 program
      | throw (IO.userError "expected a throw after registration")
    unless s.world.state == ["registered", "throw"] && s.cellAt c.cell == some ⟨flag, false⟩ &&
        s.world.handed == #[fn] && s.cellAt c.site.result == some ⟨none, false⟩ &&
        s.cellAt live == some ⟨some (.bool false), true⟩ && s.cellAt alias == s.cellAt live do
      throw (IO.userError "wrong state before retained write")
    let .ok (.obj saved) u := fromW (.handle k.slot) s | throw (IO.userError "lost writer")
    unless saved == fn do throw (IO.userError "replaced writer")
    let .ok .undef t := Machine.call 100 (.obj saved) .undef [] u
      | throw (IO.userError "retained writer did not return normally")
    unless t.cellAt live == some ⟨some (.bool true), true⟩ &&
        t.cellAt alias == some ⟨some (.bool (!redirect)), true⟩ && t.cellAt c.cell == s.cellAt c.cell do
      throw (IO.userError "wrong live alias or private flag after retained write")

public def main : IO Unit := do
  writerAfterThrow false
  writerAfterThrow true
  successful false
  successful true
  refused "export const flag = true;" "ready"
  refused "const flag = true;" "flag"
