module

import Operations.GraphReadbackTrace
import Operations.GraphRealization
import Operations.GraphReadbackThenStep
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private structure StagedGraphReadback (state : GraphState) where
  actual : Except String Program
  decoded : actual = .ok state.checked.program
  installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok state.layout.installed

private structure GraphPublication (state : GraphState) where
  staged : StagedGraphReadback state
  result : Except String Unit
  outputExists : Bool
  entryExists : Bool
  rightExists : Bool

private def printGraph (input : GraphInput) (state : GraphState)
    (check : StagedGraphReadback state → IO (Except String Unit)) : IO (GraphPublication state) := do
  let checked := state.checked
  let mut outputParts : List EsmSplit.ModuleFiles.OutputPart := []
  for part in checked.parts do
    let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      checked.nodes part.file.source (some part.file.name) part.renames.display)
    outputParts := outputParts ++ [{
      programs
      source := part.file.source
      sourceNodes := part.file.nodes
      constructorOffsets := part.file.constructorOffsets
      writtenImports := part.file.writtenImports
      standIn := part.standIn
      renames := part.renames
    }]
  unless checked.parts.any (fun part => part.renames.contains ("tag", "renamedTag")) do
    throw (IO.userError "the staged output did not use the final accepted rename")
  IO.FS.withTempDir fun root => do
    let outputDir := root / "out"
    let workDir := root / "work"
    let saved ← IO.mkRef (none : Option (StagedGraphReadback state))
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit)
        outputParts outputDir workDir fun printed => do
      IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
      unless printed.files.size == 2 && (printed.files.get? "entry.mjs").isSome &&
          (printed.files.get? "right.mjs").isSome do
        throw (IO.userError "the checker did not parse the staged entry and right modules")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      let staged : StagedGraphReadback state := ⟨actual, decoded, installed⟩
      saved.set (some staged)
      check staged
    let some staged ← saved.get | throw (IO.userError "the staged output callback did not run")
    let outputExists ← outputDir.pathExists
    let entryExists ← (outputDir / "entry.mjs").pathExists
    let rightExists ← (outputDir / "right.mjs").pathExists
    return ⟨staged, result, outputExists, entryExists, rightExists⟩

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
      "export const functionName = tag.name; export const answer = left + right; " ++
      "export const decoy = left + right; export const tagged = tag`x`;" ++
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
      unless rightUnit == 1 do
        throw (IO.userError "the strict CLI control expects the right initializer at unit 1")
      let move : MoveOperation := ⟨graph.entry, "right.mjs", [rightUnit], .exact []⟩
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
                  let some decoyAddr := sourceCells.lookup "decoy"
                    | throw (IO.userError "missing same-valued decoy export")
                  unless answerAddr != decoyAddr do
                    throw (IO.userError "equal-valued exports unexpectedly share one source cell")
                  let answerMember : ("answer", answerAddr) ∈ sourceCells := CoreJS.lookup_mem answerFound
                  let progressMember : ("progress", progressAddr) ∈ sourceCells := CoreJS.lookup_mem progressFound
                  let nameMember : ("functionName", nameAddr) ∈ sourceCells := CoreJS.lookup_mem nameFound
                  let fuel := 128
                  let wrongCellCandidate : Program := { next.checked.program with modules := next.checked.program.modules.map fun m =>
                    { m with exports := m.exports.map fun (publicName, localName) =>
                      (publicName, if publicName == "answer" then "decoy" else localName) } }
                  let publication ← match sourceTraceEq : traceUnits fuel 0 (unitsOf source.linked) source.ready with
                    | .normal count final =>
                      if shouldThrow then throw (IO.userError "expected the source to throw after its effectful prefix")
                      let trace : StartupTrace source fuel final (.ok ()) := ⟨count, sourceTraceEq⟩
                      let .ok () candidateFinal :=
                          runProgram world next.startupDisplay fuel next.layout.installed
                        | throw (IO.userError "the installed candidate did not complete")
                      let .ok (.num 42) _ := readCell answerAddr candidateFinal
                        | throw (IO.userError "the candidate lost the live answer cell")
                      let .ok (.num 42) _ := readCell decoyAddr candidateFinal
                        | throw (IO.userError "the candidate changed the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr candidateFinal
                        | throw (IO.userError "the effectful prefix was not preserved")
                      let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                        | throw (IO.userError "the candidate did not use the final startup display")
                      unless final.jobs.size == 1 && candidateFinal.jobs == final.jobs do
                        throw (IO.userError "the synchronous readback did not preserve its one pending realm job")
                      let sourceNormal := traceProgram_normal source sourceTraceEq
                      let baseline := GraphState.applyKeepGoing_baseline run
                      let promiseBaseline := (GraphState.applyKeepGoing_context run).2.trans
                        (GraphState.init_promises initialized)
                      let admittedNext : HostPromise.Worlds next.promises world := by
                        rw [promiseBaseline]
                        exact admitted
                      have exactHolds := exactRun ▸ next.layout.holds
                      have sourceHolds : Strength.Holds .allOutcomes (HostPromise.Worlds next.promises)
                          graph.installed next.layout.installed := baseline ▸ exactHolds
                      let matched0 := certifiedStartup sourceHolds admittedNext sourceNormal
                      let matched : StartupMatch next.installed next.layout.installed world
                          next.startupDisplay fuel final :=
                        Eq.mp (congrArg (fun before => StartupMatch before next.layout.installed world
                          next.startupDisplay fuel final) baseline.symm) matched0
                      let startup : MatchedStartup next.promises next.installed next.layout.installed
                          next.startupDisplay := ⟨world, fuel, final, admittedNext, matched⟩
                      let [job] := final.jobs.toList
                        | throw (IO.userError "expected the traced startup's one FIFO job")
                      let .reaction .fulfill (some capability) (some (.obj handler)) argument := job
                        | throw (IO.userError "the traced FIFO head was not an ordinary fulfilled then reaction")
                      unless argument == .undef do
                        throw (IO.userError "the queued then reaction lost its actual undefined argument")
                      let .obj capabilityPromise := capability.promise
                        | throw (IO.userError "the queued then reaction lost its derived Promise")
                      let some handlerObject := final.objAt handler
                        | throw (IO.userError "the queued then reaction's stored handler is missing")
                      let some (.closure _ captured _) := handlerObject.code
                        | throw (IO.userError "the queued then reaction's stored handler is not the expected closure")
                      unless captured.vars.lookup "progress" == some progressAddr do
                        throw (IO.userError "the stored then handler did not capture the live progress export cell")
                      let validCapabilityFor : State world → Addr → PromiseCapability → Bool :=
                        fun state promise cap => validCapability state.world.handed
                          state.world.state.toState.promises.resolvers promise cap
                      let stepEq := runCheckedStartupThenHead_eq_of_match validCapabilityFor matched
                      match sourceStep : runCheckedStartupThenHead world validCapabilityFor
                          next.startupDisplay fuel next.installed with
                      | .ok (settledPromise, .undef) afterStep =>
                        unless settledPromise == capabilityPromise do
                          throw (IO.userError "the queued capability settled a different Promise")
                        unless afterStep.jobs.toList == [] do
                          throw (IO.userError "the FIFO job step did not leave the traced queue tail")
                        let some settledObject := afterStep.objAt capabilityPromise
                          | throw (IO.userError "the capability Promise disappeared after settlement")
                        unless settledObject.promise == some (.fulfilled .undef) do
                          throw (IO.userError "the handler's undefined completion did not fulfill its capability Promise")
                        let .ok (.num 2) _ := readCell progressAddr afterStep
                          | throw (IO.userError "the real progress export did not advance to 2 after its queued handler")
                        unless progressAddr != decoyAddr do
                          throw (IO.userError "the progress export unexpectedly aliases the same-valued decoy")
                        let .ok (.num 42) _ := readCell decoyAddr afterStep
                          | throw (IO.userError "the post-step wrong-cell control no longer reads the decoy value")
                        have candidateStepEq :
                            runCheckedStartupThenHead world validCapabilityFor next.startupDisplay fuel
                                next.layout.installed =
                              .ok (settledPromise, .undef) afterStep := by
                          rw [← stepEq, sourceStep]
                        match candidateStep : runCheckedStartupThenHead world validCapabilityFor
                            next.startupDisplay fuel next.layout.installed with
                        | .ok (candidatePromise, .undef) candidateAfter =>
                          unless candidatePromise == settledPromise do
                            throw (IO.userError "the installed exchange settled a different capability Promise")
                          let .ok (.num 2) _ := readCell progressAddr candidateAfter
                            | throw (IO.userError "the installed exchange did not read 2 from the same live progress address")
                          let some candidateSettledObject := candidateAfter.objAt capabilityPromise
                            | throw (IO.userError "the installed exchange lost the settled capability Promise")
                          unless candidateSettledObject.promise == some (.fulfilled .undef) do
                            throw (IO.userError "the installed exchange did not settle its capability to undefined")
                          have samePostState : candidateAfter = afterStep := by
                            rw [candidateStepEq] at candidateStep
                            cases candidateStep
                            rfl
                          let _samePostState := samePostState
                        | .ok (_, _) _ =>
                          throw (IO.userError "the installed exchange returned an unsupported handler result")
                        | .throw value _ =>
                          throw (IO.userError "the installed exchange's queued then handler threw")
                        | .unknown why _ =>
                          throw (IO.userError s!"the installed exchange then step was unsupported: {why}")
                        | .fuel => throw (IO.userError "the installed exchange then step exhausted fuel")
                        | .violated promise =>
                          throw (IO.userError s!"the installed exchange then step violated {promise}")
                        pure ()
                      | .ok (_, _) _ =>
                        throw (IO.userError "the queued then handler returned an unsupported primitive result")
                      | .throw _ _ =>
                        throw (IO.userError "the queued then handler abruptly threw")
                      | .unknown why _ =>
                        throw (IO.userError s!"the queued then step was unsupported: {why}")
                      | .fuel => throw (IO.userError "the queued then step exhausted its fuel")
                      | .violated promise =>
                        throw (IO.userError s!"the queued then step violated {promise}")
                      let stagedPublication ← printGraph input next fun staged => do
                        let ⟨installedProof, _answerReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                        let ⟨_, _progressReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                        let ⟨_, _nameReadback⟩ := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                        let _strictReadback := next.readback (placementOnly := false)
                          staged.decoded installedProof (fun _ => startup)
                        pure (.ok ())
                      match stagedPublication.result with
                      | .ok () =>
                        unless stagedPublication.outputExists && stagedPublication.entryExists &&
                            stagedPublication.rightExists do
                          throw (IO.userError "strict normal readback did not emit the entry and right modules")
                      | .error why => throw (IO.userError s!"strict normal readback was rejected: {why}")
                      let .ok (.num 42) _ := readCell answerAddr final
                        | throw (IO.userError "the source trace did not initialize its live answer")
                      let .ok (.num 42) _ := readCell decoyAddr final
                        | throw (IO.userError "the source trace lost the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr final
                        | throw (IO.userError "the source trace lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr final
                        | throw (IO.userError "the source trace did not use the final startup display")
                      pure stagedPublication
                    | .stopped _ final _ (.threw value) =>
                      unless shouldThrow do throw (IO.userError "the control source unexpectedly threw")
                      let trace : StartupTrace source fuel final (.error value) := ⟨_, _, sourceTraceEq⟩
                      let .num 42 := value | throw (IO.userError "the source threw the wrong exported value")
                      let .throw (.num 42) candidateFinal :=
                          runProgram world next.startupDisplay fuel next.layout.installed
                        | throw (IO.userError "the installed candidate did not preserve the throw")
                      let .ok (.num 42) _ := readCell answerAddr candidateFinal
                        | throw (IO.userError "the throwing candidate lost the live answer")
                      let .ok (.num 42) _ := readCell decoyAddr candidateFinal
                        | throw (IO.userError "the throwing candidate changed the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr candidateFinal
                        | throw (IO.userError "the throwing candidate lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr candidateFinal
                        | throw (IO.userError "the throwing candidate did not use the final startup display")
                      unless final.jobs.size == 1 && candidateFinal.jobs == final.jobs do
                        throw (IO.userError "the throwing readback did not preserve its one pending realm job")
                      let .ok (.num 42) _ := readCell answerAddr final
                        | throw (IO.userError "the source throw state lost its live answer")
                      let .ok (.num 42) _ := readCell decoyAddr final
                        | throw (IO.userError "the source throw lost the equal-valued decoy cell")
                      let .ok (.num 1) _ := readCell progressAddr final
                        | throw (IO.userError "the source throw state lost its effectful prefix")
                      let .ok (.str "renamedTag") _ := readCell nameAddr final
                        | throw (IO.userError "the source throw did not use the final startup display")
                      let stagedPublication ← printGraph input next fun staged => do
                        let _answerReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved answerMember
                        let _progressReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved progressMember
                        let _nameReadback := GraphState.applyKeepGoing_startupReadback
                          initialized run exactRun staged.decoded admitted source trace
                          (original := sourceModule) sourceMember (cells := sourceCells) resolved nameMember
                        pure (.error "synchronous startup trace threw")
                      match stagedPublication.result with
                      | .error why =>
                        unless why == "synchronous startup trace threw" do
                          throw (IO.userError s!"unexpected strict refusal: {why}")
                      | .ok _ => throw (IO.userError "strict publication accepted a throwing startup trace")
                      unless !stagedPublication.outputExists do
                        throw (IO.userError "a throwing startup trace left a published output directory")
                      pure stagedPublication
                    | .stopped _ _ _ .fuel =>
                      throw (IO.userError "the ample-fuel startup unexpectedly exhausted fuel")
                    | .stopped count _ _ (.unknown why) =>
                      throw (IO.userError s!"startup hit unsupported model behavior after {count} units: {why}")
                    | .stopped count _ _ (.violated promise) =>
                      throw (IO.userError s!"startup violated {promise} after {count} units")
                  let staged := publication.staged
                  if (ConstructedOutput.checkDecodedOutput staged.actual wrongCellCandidate).isOk then
                    throw (IO.userError "the staged readback accepted an equal-valued but different export cell")
                  if (next.checkInstallation (.ok wrongCellCandidate)).isOk then
                    throw (IO.userError "template installation accepted an equal-valued but different export cell")
                  unless (next.layout.installed.find templateProviderName).isSome &&
                      (next.checked.program.find templateProviderName).isNone do
                    throw (IO.userError "readback did not add the registered template provider")
                  let stripped := { next with templates := [] }
                  if (stripped.checkInstallation staged.actual).isOk then
                    throw (IO.userError "readback accepted the staged source after its template registry was removed")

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
