module

import Operations.GraphReadbackTrace
import EsmSplit.CoreJS.Eval
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkEnding (shouldThrow : Bool) : IO Unit := do
  let sourceText :=
    "const left = 40; const right = 2; let progress = 0; progress = progress + 1; " ++
      "function tag(strings) { return 7; } export { progress }; " ++
      "export const answer = left + right; export const tagged = tag`x`;" ++
      (if shouldThrow then " throw answer;" else "")
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match initialized : GraphState.init [] "entry.mjs" input with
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
      let ops := [Operation.batch [move, stale] [], .move move, .move stale]
      let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
      match run : applyKeepGoing step (graph, #[]) ops with
      | ((next, levels), refused) =>
        let [firstRefusal, lastRefusal] := refused
          | throw (IO.userError "expected the failed batch and trailing stale move")
        unless firstRefusal.operation == 1 && lastRefusal.operation == 3 do
          throw (IO.userError s!"unexpected refusal indices {firstRefusal.operation}, {lastRefusal.operation}")
        unless acceptedNumbers ops.length refused == [2] do
          throw (IO.userError s!"unexpected accepted operation numbers {acceptedNumbers ops.length refused}")
        unless levels.toList == [some (.allOutcomes, [move])] do
          throw (IO.userError s!"unexpected accepted-operation levels {reprStr levels.toList}; requested {reprStr move}")
        if next.layout.proof matches .ordered _ then
          throw (IO.userError "the exchange unexpectedly retained ordered links")
        let .isTrue exactRun := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
          | throw (IO.userError "the exchanged move lost its all-outcomes proof")
        let .ok originalLink := graph.originalLink
          | throw (IO.userError "the initialized source did not retain its checked link")
        let source := originalLink.link
        match resolved : EntryExports.resolve sourceModule.name source.linked with
        | .error why => throw (IO.userError why)
        | .ok sourceCells =>
          match answerFound : sourceCells.lookup "answer" with
          | none => throw (IO.userError "missing source answer export")
          | some answerAddr =>
            match progressFound : sourceCells.lookup "progress" with
            | none => throw (IO.userError "missing source progress export")
            | some progressAddr =>
              let answerMember : ("answer", answerAddr) ∈ sourceCells := CoreJS.lookup_mem answerFound
              let admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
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
                  initialized run exactRun admitted source trace (original := sourceModule) sourceMember
                  (cells := sourceCells) resolved answerMember
                let .ok () candidateFinal := runProgram World.probe [] fuel next.layout.installed
                  | throw (IO.userError "the installed candidate did not complete")
                let .ok (.num 42) _ := readCell answerAddr candidateFinal
                  | throw (IO.userError "the candidate lost the live answer cell")
                let .ok (.num 1) _ := readCell progressAddr candidateFinal
                  | throw (IO.userError "the effectful prefix was not preserved")
                let .ok (.num 42) _ := readCell answerAddr final
                  | throw (IO.userError "the source trace did not initialize its live answer")
                let .ok (.num 1) _ := readCell progressAddr final
                  | throw (IO.userError "the source trace lost its effectful prefix")
              | .stopped _ final _ (.threw value) =>
                unless shouldThrow do throw (IO.userError "the control source unexpectedly threw")
                let trace : StartupTrace source fuel final (.error value) := ⟨_, _, sourceTraceEq⟩
                have _readback := GraphState.applyKeepGoing_startupReadback
                  initialized run exactRun admitted source trace (original := sourceModule) sourceMember
                  (cells := sourceCells) resolved answerMember
                let .num 42 := value | throw (IO.userError "the source threw the wrong exported value")
                let .throw (.num 42) candidateFinal := runProgram World.probe [] fuel next.layout.installed
                  | throw (IO.userError "the installed candidate did not preserve the throw")
                let .ok (.num 42) _ := readCell answerAddr candidateFinal
                  | throw (IO.userError "the throwing candidate lost the live answer")
                let .ok (.num 1) _ := readCell progressAddr candidateFinal
                  | throw (IO.userError "the throwing candidate lost its effectful prefix")
                let .ok (.num 42) _ := readCell answerAddr final
                  | throw (IO.userError "the source throw state lost its live answer")
                let .ok (.num 1) _ := readCell progressAddr final
                  | throw (IO.userError "the source throw state lost its effectful prefix")
              | .stopped _ _ _ .fuel =>
                throw (IO.userError "the ample-fuel startup unexpectedly exhausted fuel")
              | .stopped _ _ _ (.unknown _) | .stopped _ _ _ (.violated _) =>
                throw (IO.userError "the startup hit a different model stop")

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
