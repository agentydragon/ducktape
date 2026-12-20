module

import Operations.Callback.Startup
import Operations.Display.Transfer
import Operations.Machine.BeforeJobs
import Operations.Reference
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTree.Print
import EsmSplit.ESTreeEmit
import NativeJs.Input

open EsmSplit.Approaches.Operations

private def plan (source : String) (name : String) (units : List Nat := [0, 1, 2])
    (printed : String := "changed") : Except String GraphState := do
  let parsed ← NativeJs.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let initial ← GraphState.init [] file.name input
  let move : Operation := .move ⟨file.name, "cells.mjs", units, .declared []⟩
  let rename : Operation := .rename ⟨"cells.mjs", name, printed⟩
  (applyAll (·.apply · []) initial [move, rename]).mapError (·.refusal.reason)

/-- The rename guard may reject the observable name before a graph reaches
the display checker. A different planning failure is not a valid control. -/
private def rejectObservableRename (source : String) : Except String Unit := do
  match plan source "commit" with
  | .error "`commit` supplies the observable name of a function or class; cannot certify a change to `changed`" =>
    pure ()
  | .error why => throw s!"unexpected planning failure: {why}"
  | .ok state =>
    let .error "renamed declaration does not own the export" := DisplayMove.check state "selected" "commit"
      | throw "expected display checker to refuse an observable rename"

private def checked (source : String) : Except String GraphState := do
  let state ← plan source "flag"
  let evidence ← DisplayMove.check state "selected" "commit"
  unless evidence.scalar.unit == 0 && evidence.printed == "changed" && evidence.key.spelling == "commit" do
    throw "unexpected display keys"
  let .ordered saved := state.layout.proof | throw "expected an ordered move"
  let some ⟨family⟩ := MachineFamily.orderedFor? state.promises ⟨evidence.link, ← state.layout.link⟩ saved
    | throw "missing family for the displayed layout"
  let .isTrue empty := decEq state.promises [] | throw "unexpected host promises"
  have admitted : CoreJS.HostPromise.Worlds state.promises CoreJS.World.probe := by
    rw [empty]; simp [CoreJS.HostPromise.Worlds]
  have _runs := evidence.transfer family CoreJS.World.probe admitted 0
  let d : CoreJS.Display := [(evidence.scalar, evidence.printed)]
  let .ok () final := CoreJS.Machine.runProgram CoreJS.World.probe d 5 state.layout.installed
    | throw "displayed startup did not finish at five ticks"
  unless final.display.render evidence.scalar == evidence.printed &&
      final.cellAt evidence.fnCell == some ⟨some (.obj evidence.fn), evidence.mutable⟩ do
    throw "displayed startup lost the rename or the exported writer"
  let .error "renamed declaration does not own the export" := DisplayMove.check state "backup" "commit"
    | throw "accepted an equal-valued second cell"
  let rebound ← plan (source.replace "flag as selected" "spare as selected") "flag"
  let .error "renamed declaration does not own the export" := DisplayMove.check rebound "selected" "commit"
    | throw "accepted an export redirected to an equally initialized cell"
  rejectObservableRename source
  rejectObservableRename (source.replace "function commit() { flag = true; }" "class commit {}")
  return state

private def abrupt (source : String) : Except String GraphState := do
  let state ← plan source "flag"
  let expected := DisplayWriter.Exit.raise "written"
  discard <| DisplayMove.check state "selected" "commit" expected
  let altered ← plan (source.replace "written" "other") "flag"
  let .error "unexpected callback body" := DisplayMove.check altered "selected" "commit" expected
    | throw "accepted an altered callback throw"
  let redirected ← plan (source.replace "flag as selected" "spare as selected") "flag"
  let .error "renamed declaration does not own the export" :=
      DisplayMove.check redirected "selected" "commit" expected
    | throw "accepted a redirected export on the throw path"
  return state

private def duringStartup (source : String) : Except String GraphState := do
  let moved := [0, 1, 2, 3, 4]
  let state ← plan source "flag" moved
  let inspect (s : GraphState) (k : Nat) := DisplayMove.check s "selected" "commit" (.tdz "late") (some k)
  let evidence ← inspect state 3
  let site ← DisplayMove.registration evidence
  unless site.host == "register" do throw "unexpected registration host"
  let swapped ← plan (source.replace "register(commit); let late = false;" "let late = false; register(commit);")
    "flag" moved
  let .error "expected an uninitialized lexical" := inspect swapped 4
    | throw "accepted a read after initialization as a TDZ read"
  let wrong ← plan (source.replace "register(commit)" "register(spare)") "flag" moved
  let .error "different callback argument" := DisplayMove.registration (← inspect wrong 3)
    | throw "accepted a different registration argument"
  let rebound ← plan (source.replace "flag as selected" "spare as selected") "flag" moved
  let .error "renamed declaration does not own the export" := inspect rebound 3
    | throw "accepted a different public cell during reentry"
  return state

private def twoDeliveries (source : String) : Except String GraphState := do
  let moved := [0, 1, 2, 3, 4, 5]
  let state ← plan source "flag" moved
  let inspect (s : GraphState) (name : String) := DisplayMove.check s name "commit" (.tdz "late") (some 4)
  let site ← DisplayMove.registration (← inspect state "selected")
  discard <| DisplayMove.lateCopy site
  let alias ← DisplayMove.registration (← inspect state "alias")
  discard <| DisplayMove.lateCopy alias
  let wrong ← plan (source.replace "let late = flag" "let late = spare") "flag" moved
  let .error "initializer reads a different cell" :=
      DisplayMove.lateCopy (← DisplayMove.registration (← inspect wrong "selected"))
    | throw "accepted a snapshot of an equally initialized cell"
  let other ← plan (source.replace "register(commit)" "register(other)") "flag" moved
  let .error "different callback argument" := DisplayMove.registration (← inspect other "selected")
    | throw "accepted registration of the other writer"
  return state

/-- Exercise messages that a checked graph cannot generate. A wrong handle,
an unsolicited reply, or a second delivery must never advance the host. -/
private def unexpectedDelivery : Except String Unit := do
  let spec : CallbackStartup.Spec := ⟨"listen", "send", "snapshot", true⟩
  let w := CallbackStartup.world spec
  let refused (msg : CoreJS.Told) (phase : CallbackStartup.Phase) : Except String Unit := do
    let (.unknown _, .failed) := w.talk msg phase | throw "accepted an unexpected callback delivery"
  let none := w.hostRef (.binding "subscribe") w.init | throw "answered an undeclared host"
  let none := w.hostRef (.binding spec.binding) CallbackStartup.Phase.completed
    | throw "allowed a second registration lookup"
  refused (.host CallbackStartup.identity (.prim .undef) [.handle 1] false) .resolved
  refused (.value (.prim (.bool true))) .calling
  refused (.threw (.error .reference "unrelated")) .calling
  refused (.host CallbackStartup.identity (.prim .undef) [.handle 0] false) .completed

private def derived (binding printed : String) (source : String) : Except String GraphState := do
  unexpectedDelivery
  let build (text : String) := plan text binding [0, 1, 2, 3, 4] printed
  let state ← build source
  let e ← DisplayMove.derive state
  unless e.checked.printed == printed do throw "unexpected output spelling"
  let wrong ← build (source.replace (binding ++ " = incoming") "spare = incoming")
  let .error "unexpected callback body" := DisplayMove.derive wrong
    | throw "accepted a writer capturing the other Boolean"
  let copy ← build (source.replace ("snapshot = " ++ binding) "snapshot = spare")
  let .error "renamed declaration does not own the export" := DisplayMove.derive copy
    | throw "accepted a snapshot of the other Boolean"
  return state

private structure Failure where
  prior : List Bool
  reason : String
  later : List Bool
  fresh : List Bool
  deriving Lean.FromJson

/-- Read the retained handle and both captured cells from the machine's
actual result. Only the caught run can deliver again after initialization. -/
private def audit (source settings : String) (originalBits emittedBits : List Bool)
    (failure : Option Failure := none) : Except String Lean.Json := do
  let cfg ← CallbackStartup.parse (← Lean.Json.parse settings)
  let spec := cfg.spec
  let state ← plan source "flag" [0, 1, 2, 3, 4, 5] "changed"
  let v ← CallbackStartup.validate state spec
  let e := v.evidence
  if failure.isSome && (cfg.propagate || !e.checked.guarded) then throw "expected caught guarded startup"
  let w := CallbackStartup.world spec cfg.propagate
  let run (d : CoreJS.Display) (p : CoreJS.Program) (bits : List Bool) : Except String Lean.Json := do
    let s ← match CoreJS.Machine.runProgram w d referenceFuel p with
      | .ok () s =>
        unless !cfg.propagate && (show CallbackStartup.Phase from s.world.state) == CallbackStartup.Phase.completed do
          throw "expected a caught TDZ error"
        pure s
      | .throw (.error .reference msg) s =>
        unless cfg.propagate && (show CallbackStartup.Phase from s.world.state) == CallbackStartup.Phase.propagated &&
            msg == DisplayWriter.diagnostic spec.late do throw "unexpected throw"
        pure s
      | _ => throw "unexpected registration outcome"
    let some addr := e.checked.names.lookup spec.callback | throw "missing configured export"
    let some ⟨some (.obj fn), _⟩ := s.cellAt addr | throw "missing function"
    unless s.world.handed == #[fn] && fn == e.checked.fn do throw "wrong retained function"
    let some ⟨some (.bool first), _⟩ := s.cellAt e.checked.cell | throw "missing first write"
    let mut fields := [("callback", Lean.Json.str spec.callback), ("first", .bool first),
      ("tdz", .str spec.late)]
    if cfg.propagate then
      let some ⟨none, _⟩ := s.cellAt e.snapshot.delayed | throw "initialized after throw"
    else
      let some ⟨some (.bool snapshot), _⟩ := s.cellAt e.snapshot.delayed | throw "no snapshot"
      -- Each invocation allocates one parameter in the active region. Read
      -- those arguments independently of return values and live writes.
      let some initial := s.cells[s.region]? | throw "missing startup region"
      let observe (t : CoreJS.State w) : Except String (List Lean.Json) := do
        let some ⟨some (.obj saved), _⟩ := t.cellAt addr | throw "lost callback"
        unless saved == fn && t.world.handed == #[fn] do throw "callback identity changed"
        let .ok (.str label) _ := CoreJS.getProp (CoreJS.Machine.call referenceFuel) (.obj fn) (.str "name") t
          | throw "missing callback name"
        unless label == .text e.checked.key.spelling do throw "callback name changed"
        let some ⟨some (.bool kept), _⟩ := t.cellAt e.snapshot.delayed | throw "lost snapshot"
        unless kept == snapshot && t.region == s.region do throw "snapshot or region changed"
        let some row := t.cells[t.region]? | throw "missing delivery region"
        (row.extract initial.size row.size).toList.mapM fun cell => do
          match cell.value with
          | some (.bool bit) => return .bool bit
          | some (.str text) =>
            let some value := text.toString? | throw "non-scalar string argument"
            return .str value
          | _ => throw "unexpected callback parameter"
      let .ok trace after := DisplayMove.record referenceFuel e.checked.cell bits s
        | throw "late delivery failed"
      let some ⟨some (.bool last), _⟩ := after.cellAt e.checked.cell | throw "missing final write"
      let prior ← observe after
      unless prior == bits.map Lean.Json.bool && trace.map Prod.snd == bits do throw "wrong delivery or write"
      unless trace.all (·.1 == snapshot) && snapshot == first && first == spec.first do throw "snapshot changed"
      if let some f := failure then
        -- Run the whole list independently, including the suffix. Each invocation
        -- allocates exactly one parameter, even when the guard throws.
        let schedule := bits.map CoreJS.Primitive.bool ++ .str (.text f.reason) ::
          f.later.map CoreJS.Primitive.bool
        let .throw (.str pending) final := DisplayMove.deliverValues referenceFuel schedule s
          | throw "missing pending string"
        let .ok (.threw (.prim (.str caught))) caughtState :=
            (CoreJS.attempt (DisplayMove.issue referenceFuel (.str (.text f.reason))) >>= CoreJS.toldOf) after
          | throw "missing observed throw"
        unless pending == .text f.reason && caught == pending do throw "wrong thrown value"
        let calls ← observe final
        unless calls == prior ++ [.str f.reason] do throw "unexpected delivery after prefix"
        let some ⟨some (.bool current), _⟩ := final.cellAt e.checked.cell | throw "lost live export"
        let some ⟨some (.bool kept), _⟩ := caughtState.cellAt e.checked.cell | throw "lost caught export"
        unless current == last && kept == current do throw "failed call changed the live export"
        -- Start a separate batch from the state returned by the catch. The
        -- parameter history must include the failed call and omit its suffix.
        let .ok freshTrace resumed := DisplayMove.record referenceFuel e.checked.cell f.fresh caughtState
          | throw "delivery after catch failed"
        unless (← observe resumed) == calls ++ f.fresh.map Lean.Json.bool do
          throw "wrong calls after catch"
        let some ⟨some (.bool live), _⟩ := resumed.cellAt e.checked.cell | throw "lost resumed export"
        let some reason := pending.toString? | throw "non-scalar pending string"
        return Lean.Json.mkObj [("calls", Lean.toJson calls), ("trace", Lean.toJson trace),
          ("pending", .str reason), ("last", .bool current), ("freshTrace", Lean.toJson freshTrace),
          ("live", .bool live)]
      fields := [("trace", Lean.toJson trace), ("last", .bool last)] ++ fields
    return Lean.Json.mkObj fields
  let original ← run [] state.installed originalBits
  let emitted ← run [(e.checked.scalar, e.checked.printed)] state.layout.installed emittedBits
  unless original == emitted do throw "different reentry observations"
  return emitted

public def main (args : List String) : IO Unit := do
  if let [input, settings, "abrupt-audit", schedule, native] := args then
    let f : Failure ← IO.ofExcept ((Lean.Json.parse schedule).bind Lean.fromJson?)
    let observations ← IO.ofExcept (audit (← IO.FS.readFile input) (← IO.FS.readFile settings)
      f.prior f.prior (some f))
    unless observations == (← IO.ofExcept (Lean.Json.parse native)) do
      throw (IO.userError "different abrupt observations")
    return
  if let [input, settings, "audit", sourceArgs, emittedArgs] := args then
    let bits (text : String) := (Lean.Json.parse text).bind (Lean.fromJson? (α := List Bool))
    let observations ← IO.ofExcept (audit (← IO.FS.readFile input) (← IO.FS.readFile settings)
      (← IO.ofExcept (bits sourceArgs)) (← IO.ofExcept (bits emittedArgs)))
    IO.println observations.compress
    return
  let (input, dir, validate) ← match args with
    | [input, dir] => pure (input, dir, checked)
    | [input, dir, "readback", _] =>
      pure (input, dir, fun source => plan source "flag" [0, 1, 2, 3, 4, 5] "changed")
    | [input, dir, "tdz"] => pure (input, dir, duringStartup)
    | [input, dir, "derived", binding, printed] => pure (input, dir, derived binding printed)
    | [input, dir, "two"] => pure (input, dir, twoDeliveries)
    | [input, dir, "throw"] => pure (input, dir, abrupt)
    | _ => throw (IO.userError "expected source and output directory")
  let config := match args with
    | [_, _, "readback", settings] => some settings
    | _ => none
  let source ← IO.FS.readFile input
  let state ← IO.ofExcept (validate source)
  let graph := state.checked
  let [part] := graph.parts | throw (IO.userError "expected one source")
  let planned ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms graph.program graph.nodes source
    (some "entry.mjs") part.renames.display)
  let original ← IO.ofExcept (ESTree.OutputCheck.original source part.renames)
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let path := System.FilePath.mk dir / name
    if config.isNone then
      let text ← IO.ofExcept (ESTree.Print.program original ast)
      IO.FS.writeFile path text
    let read ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile path))
    let verified ← IO.ofExcept ((ESTree.OutputCheck.compare original ast read.program).mapError
      fun why => s!"readback mismatch in {name}: {why}")
    files := files.insert name (restoreProgram part.renames.restore (· == "cells.mjs") name verified)
  let actual := CoreJS.ConstructedOutput.decodeConstructedOutput files graph.program .openWorldReferences
  discard <| IO.ofExcept (CoreJS.ConstructedOutput.checkDecodedOutput actual graph.program)
  if let some settings := config then
    discard <| IO.ofExcept (state.checkInstallation actual)
    let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile settings))
    let cfg ← IO.ofExcept (CallbackStartup.parse json)
    discard <| IO.ofExcept (CallbackStartup.validate state cfg.spec)
