module

import Operations.GraphReadbackTrace
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkEnding (shouldThrow : Bool) : IO Unit := do
  let promises := [HostPromise.ecmascript]
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let .ok ⟨admitted⟩ := HostPromise.admitObservations
      (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) promises
    | throw (IO.userError "could not establish the ECMAScript host promise")
  let sourceText :=
    "const left = 40; const right = 2; let progress = 0; progress = progress + 1; " ++
      "function tag(strings) { return 7; } " ++
      "Promise.resolve().then(() => { progress = progress + 1; }); export { progress }; " ++
      "export const functionName = tag.name; export const answer = left + right; export const tagged = tag`x`;" ++
      (if shouldThrow then " throw answer;" else "")
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init promises "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    match sourceModuleFound : graph.before.modules.find? (·.name == graph.entry) with
    | none => throw (IO.userError "missing source entry module")
    | some sourceModule =>
      let sourceMember := List.mem_of_find?_eq_some sourceModuleFound
      let some (rightUnit, _) := sourceModule.body.find? (fun (_, stmt) =>
        stmt.bindings.any (fun (name, _) => name == "right"))
        | throw (IO.userError "could not locate the independent right initializer")
      let move : MoveOperation := ⟨graph.entry, "worker.mjs", [rightUnit], .exact []⟩
      let stale := { move with target := "stale.mjs" }
      let rename : RenameOperation := ⟨graph.entry, "tag", "renamedTag"⟩
      let ops := [Operation.batch [move, stale] [], .move move, .move stale, .rename rename]
      let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
      match run : applyKeepGoing step (graph, #[]) ops with
      | ((next, levels), refused) =>
        let [firstRefusal, lastRefusal] := refused
          | throw (IO.userError "expected the failed batch and trailing stale move")
        unless firstRefusal.operation == 1 && lastRefusal.operation == 3 do
          throw (IO.userError s!"unexpected refusal indices {firstRefusal.operation}, {lastRefusal.operation}")
        unless acceptedNumbers ops.length refused == [2, 4] do
          throw (IO.userError s!"unexpected accepted operation numbers {acceptedNumbers ops.length refused}")
        unless levels.toList == [some (.allOutcomes, [move]), none] do
          throw (IO.userError s!"unexpected accepted-operation levels {reprStr levels.toList}; requested {reprStr move}")
        unless next.startupDisplay.any (fun (_, shown) => shown == "renamedTag") do
          throw (IO.userError s!"the accepted rename did not produce a startup display: {reprStr next.startupDisplay}")
        if next.layout.proof matches .ordered _ then
          throw (IO.userError "the exchange unexpectedly retained ordered links")
        let .isTrue exactRun := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
          | throw (IO.userError "the exchanged move lost its all-outcomes proof")
        let sourceStart := initialState world graph.installed.regions next.startupDisplay
        match sourceLink : link graph.installed sourceStart with
        | .unknown why _ => throw (IO.userError s!"the source did not link: {why}")
        | .throw _ _ => throw (IO.userError "the source threw while linking")
        | .fuel => throw (IO.userError "the source ran out of fuel while linking")
        | .violated promise => throw (IO.userError s!"the source violated {promise} while linking")
        | .ok linked ready =>
          let source : CheckedLink graph.installed world next.startupDisplay :=
            ⟨linked, ready, sourceLink⟩
          match resolved : EntryExports.resolve sourceModule.name source.linked with
          | .error why => throw (IO.userError why)
          | .ok sourceCells =>
            match answerFound : sourceCells.lookup "answer" with
            | none => throw (IO.userError "missing source answer export")
            | some answerAddr =>
              match progressFound : sourceCells.lookup "progress" with
              | none => throw (IO.userError "missing source progress export")
              | some progressAddr =>
                match nameFound : sourceCells.lookup "functionName" with
                | none => throw (IO.userError "missing source function-name export")
                | some nameAddr =>
                  let answerMember : ("answer", answerAddr) ∈ sourceCells := CoreJS.lookup_mem answerFound
                  let progressMember : ("progress", progressAddr) ∈ sourceCells := CoreJS.lookup_mem progressFound
                  let nameMember : ("functionName", nameAddr) ∈ sourceCells := CoreJS.lookup_mem nameFound
                  let fuel := 128
                  let raw : Except String Program := .ok next.checked.program
                  let ⟨_readbackInstalled⟩ ← IO.ofExcept (next.checkInstallation raw)
                  unless (next.layout.installed.find templateProviderName).isSome &&
                      (next.checked.program.find templateProviderName).isNone do
                    throw (IO.userError "readback did not add the registered template provider")
                  let stripped := { next with templates := [] }
                  if (stripped.checkInstallation raw).isOk then
                    throw (IO.userError "readback accepted the source after its template registry was removed")
                  match sourceTraceEq : traceUnits fuel 0 (unitsOf source.linked) source.ready with
                  | .normal count final =>
                    if shouldThrow then throw (IO.userError "expected the source to throw after its effectful prefix")
                    let trace : StartupTrace source fuel final (.ok ()) := ⟨count, sourceTraceEq⟩
                    have _readback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                    have _progressReadback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                    have _nameReadback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                    let .ok () candidateFinal :=
                        runProgram world next.startupDisplay fuel next.layout.installed
                      | throw (IO.userError "the installed candidate did not complete")
                    let .ok (.num 42) _ := readCell answerAddr candidateFinal
                      | throw (IO.userError "the candidate lost the live answer cell")
                    let .ok (.num 1) _ := readCell progressAddr candidateFinal
                      | throw (IO.userError "the effectful prefix was not preserved")
                    let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                      | throw (IO.userError "the candidate did not use the final startup display")
                    unless final.jobs.size == 1 && candidateFinal.jobs == final.jobs do
                      throw (IO.userError "the synchronous readback did not preserve its one pending realm job")
                    let .ok (.num 42) _ := readCell answerAddr final
                      | throw (IO.userError "the source trace did not initialize its live answer")
                    let .ok (.num 1) _ := readCell progressAddr final
                      | throw (IO.userError "the source trace lost its effectful prefix")
                    let .ok (.str "renamedTag") _ := readCell nameAddr final
                      | throw (IO.userError "the source trace did not use the final startup display")
                  | .stopped _ final _ (.threw value) =>
                    unless shouldThrow do throw (IO.userError "the control source unexpectedly threw")
                    let trace : StartupTrace source fuel final (.error value) := ⟨_, _, sourceTraceEq⟩
                    have _readback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                    have _progressReadback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                    have _nameReadback := GraphState.applyKeepGoing_startupReadback
                      initialized run exactRun admitted source trace
                      (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                    let .num 42 := value | throw (IO.userError "the source threw the wrong exported value")
                    let .throw (.num 42) candidateFinal :=
                        runProgram world next.startupDisplay fuel next.layout.installed
                      | throw (IO.userError "the installed candidate did not preserve the throw")
                    let .ok (.num 42) _ := readCell answerAddr candidateFinal
                      | throw (IO.userError "the throwing candidate lost the live answer")
                    let .ok (.num 1) _ := readCell progressAddr candidateFinal
                      | throw (IO.userError "the throwing candidate lost its effectful prefix")
                    let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                      | throw (IO.userError "the throwing candidate did not use the final startup display")
                    unless final.jobs.size == 1 && candidateFinal.jobs == final.jobs do
                      throw (IO.userError "the throwing readback did not preserve its one pending realm job")
                    let .ok (.num 42) _ := readCell answerAddr final
                      | throw (IO.userError "the source throw state lost its live answer")
                    let .ok (.num 1) _ := readCell progressAddr final
                      | throw (IO.userError "the source throw state lost its effectful prefix")
                    let .ok (.str "renamedTag") _ := readCell nameAddr final
                      | throw (IO.userError "the source throw did not use the final startup display")
                  | .stopped _ _ _ .fuel =>
                    throw (IO.userError "the ample-fuel startup unexpectedly exhausted fuel")
                  | .stopped count _ _ (.unknown why) =>
                    throw (IO.userError s!"startup hit unsupported model behavior after {count} units: {why}")
                  | .stopped count _ _ (.violated promise) =>
                    throw (IO.userError s!"startup violated {promise} after {count} units")

public def main : IO Unit := do
  checkEnding false
  checkEnding true
  let graph ← do
    let parsed ← IO.ofExcept (NativeJs.resolveSource "let progress = 0; progress = progress + 1;")
    let file ← IO.ofExcept (GraphModule.fromAST "fuel.mjs" parsed.program)
    let input ← IO.ofExcept (({} : GraphInput).push file)
    IO.ofExcept (GraphState.init [] "fuel.mjs" input)
  let .ok linked := graph.originalLink | throw (IO.userError "fuel control did not link")
  match traceUnits 0 0 (unitsOf linked.link.linked) linked.link.ready with
  | .stopped 0 _ _ .fuel => pure ()
  | .stopped _ _ _ (.threw _) => throw (IO.userError "fuel exhaustion was reported as a throw")
  | _ => throw (IO.userError "expected fuel exhaustion to remain a distinct stop")
