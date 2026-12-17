module

import Operations.InteractiveCall
import Operations.InteractivePair
import Operations.MachineCallBoundary
import Operations.StartupTransfer
import Operations.GraphRealization
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.InteractiveCall

private abbrev host : World where
  σ := Unit
  init := ()
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "choose", s => some (.identity "choose", s)
    | _, _ => none
  talk := fun
    | .host "choose" (.prim .undef) [.prim (.num n)] false, s =>
      if n == 2 then (.done (.prim (.bool true)), s)
      else if n == 0 then (.throw (.prim (.str "offline")), s)
      else (.unknown "wrong argument", s)
    | _, s => (.unknown "unexpected interaction", s)

private def yes : Answer := .ok (.bool true)
private def both : Protocol := ⟨"choose", [yes, .error (.str "offline"), .ok (.bool false)]⟩

private def graph (arg denial : String) (suffix := "") : IO (GraphInput × GraphState) := do
  let text := "const f = choose; const answer = f(" ++ arg ++ "); " ++
    "export let value = 0; if (answer) { value = 1; } else { " ++ denial ++ " } " ++ suffix
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  return (input, ← IO.ofExcept (GraphState.init [] "entry.mjs" input))

private def machineCall {p : Program} (cut : MachineCallBoundary.Cut p host [] 98) : IO Unit := do
  unless cut.request.callee == .host "choose" && cut.request.args == [.num 2] do
    throw (IO.userError "unexpected machine request")
  let _program := cut.program
  let ⟨_⟩ ← IO.ofExcept (checkEnd (Machine.runProgram host [] 100 p)
    (MachineSites.checkpoint 100 (cut.resume cut.request.dispatch)))
  let ⟨_⟩ ← IO.ofExcept (checkEnd (cut.resume (answer (.error (.str "offline"))))
    (.throw (.str "offline") cut.request.state))
  pure ()

private def comparePrograms : IO Unit := do
  let (_, a) ← graph "2" "value = 2;"
  let compareWith (arg denial : String) (spec : Protocol) : IO (Except String Unit) := do
    let (_, b) ← graph arg denial
    return (check a.installed b.installed host [] 98 1 1 spec).map fun _ => ()
  let (_, b) ← graph "1 + 1" "value = 2;"
  let accepted ← IO.ofExcept (check a.installed b.installed host [] 98 1 1 both)
  let left := accepted.source.reached
  let right := accepted.target.reached
  machineCall left
  machineCall right
  unless right.request.spare < left.request.spare do
    throw (IO.userError "computed argument did not consume machine fuel")
  let ⟨_realized⟩ ← IO.ofExcept (accepted.checkRealization yes (by simp [both]))
  -- Both replies are allowed by the protocol, but the concrete host only approves.
  unless accepted.checkRealization (.ok (.bool false)) (by simp [both]) matches .error "reply value changed" do
    throw (IO.userError "realized a denial from an approving host")
  let _forward := accepted.equivalent
  let _reverse := accepted.equivalent.symm
  let .ok () _ := Machine.runProgram host [] 100 a.installed | throw (IO.userError "ordinary startup stopped")
  let .throw (.str "offline") _ := accepted.source.finish (.error (.str "offline"))
    | throw (IO.userError "host throw did not skip the suffix")
  let missed := "value = 3;"
  -- Approval alone hides the export mutation. The full domain must reject it.
  let _ ← IO.ofExcept (← compareWith "1 + 1" missed {both with answers := [yes]})
  unless (← compareWith "1 + 1" missed both) matches .error "normal state changed" do
    throw (IO.userError "missed the denial-only write")
  unless (← compareWith "2" "throw 1;" both) matches .error "incomplete or different endings" do
    throw (IO.userError "accepted an unexpected throw on denial")
  let (_, firstThrow) ← graph "2" "throw 1;"
  let (_, secondThrow) ← graph "2" "throw 2;"
  unless check firstThrow.installed secondThrow.installed host [] 98 1 1 both matches
      .error "exception changed" do
    throw (IO.userError "ignored a change in thrown value")
  unless (← compareWith "3" "value = 2;" both) matches .error "request changed" do
    throw (IO.userError "missed a changed argument")
  unless (← compareWith "2" "value = 2;" {both with answers := []}) matches .error "empty protocol" do
    throw (IO.userError "closed a request with no replies")
  let (_, stopped) ← graph "2" "unmodeled();"
  unless check stopped.installed stopped.installed host [] 98 1 1 both matches
      .error "incomplete or different endings" do
    throw (IO.userError "two missing host answers counted as equivalence")
  if (check a.installed a.installed host [] 0 1 1 both).isOk then
    throw (IO.userError "budget exhaustion counted as equivalence")

private def stoppedJob : IO Unit := do
  let (_, a) ← graph "2" "later();" "async function later() { await 0; unmodeled(); }"
  let p := a.installed
  let cert ← IO.ofExcept (check p p host [] 98 1 1 {both with answers := [yes]})
  let .ok () pending := cert.source.finish (.ok (.bool false))
    | throw (IO.userError "denial stopped before the checkpoint")
  if pending.jobs.isEmpty then throw (IO.userError "denial scheduled no job")
  unless Machine.drainJobs 100 100 pending matches .unknown _ _ do
    throw (IO.userError "expected an unmodeled interaction after await")
  unless check p p host [] 98 1 1 both matches .error "incomplete or different endings" do
    throw (IO.userError "identical job stops counted as equivalence")

private def thrownReply : IO Unit := do
  let (_, a) ← graph "0" "value = 2;"
  let (_, b) ← graph "1 - 1" "value = 2;"
  let cert ← IO.ofExcept (check a.installed b.installed host [] 98 1 1 both)
  let ⟨_realized⟩ ← IO.ofExcept (cert.checkRealization (.error (.str "offline")) (by simp [both]))
  let .throw (.str "offline") s := Machine.runProgram host [] 100 a.installed
    | throw (IO.userError "ordinary startup missed the host throw")
  unless checkReply (.throw (.str "offline") {s with region := s.region + 1})
      (.throw (.str "offline") s) matches .error "reply changed state" do
    throw (IO.userError "accepted the right throw with the wrong state")

private def readback : IO Unit := do
  let (input, initial) ← graph "1 + 1" "value = 2;"
    "const receipt = f(value === 1 ? 2 : 0); export const result = receipt ? 3 : 4;"
  let move := Operation.move ⟨"entry.mjs", "choice.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((applyAll (·.apply · []) initial [move]).mapError toString)
  let .isTrue strength := (inferInstance : Decidable (state.layout.strength = .allOutcomes))
    | throw (IO.userError "lost exact placement")
  let .isTrue empty := (inferInstance : Decidable (state.promises = []))
    | throw (IO.userError "unexpected promises")
  have allowed : HostPromise.Worlds state.promises host := by
    rw [empty]
    simp [HostPromise.Worlds]
  let (pair, ⟨startup⟩) ← IO.ofExcept (state.checkSavedStartup allowed strength)
  let cert ← IO.ofExcept (checkLinked pair host state.startupDisplay 98 1 1 both)
  let ⟨_realized⟩ ← IO.ofExcept (cert.checkRealization yes (by simp [both]))
  -- The value declaration and conditional separate the two calls.
  let twice ← IO.ofExcept (Two.checkLinked pair host state.startupDisplay 98 (1, 2) (1, 2) ⟨both, both⟩)
  let approved : Two.Reply both := ⟨yes, by simp [both]⟩
  let ⟨left⟩ ← IO.ofExcept (twice.source.checkReplies yes (some approved))
  let ⟨right⟩ ← IO.ofExcept (twice.target.checkReplies yes (some approved))
  let .waiting denied ← IO.ofExcept (twice.target.advance (.ok (.bool false)))
    | throw (IO.userError "denial skipped the second call")
  unless denied.request.args == [.num 0] do
    throw (IO.userError "second call missed the denial write")
  let .throw (.str "offline") _ := denied.call.dispatch denied.call.state
    | throw (IO.userError "expected the second handler to throw after denial")
  let checked := state.checked
  let mut parts : List EsmSplit.ModuleFiles.OutputPart := []
  for part in checked.parts do
    let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      checked.nodes part.file.source (some part.file.name) part.renames.display)
    parts := parts ++ [{
      programs
      source := part.file.source
      sourceNodes := part.file.nodes
      constructorOffsets := part.file.constructorOffsets
      writtenImports := part.file.writtenImports
      standIn := part.standIn
      renames := part.renames
    }]
  IO.FS.withTempDir fun root => do
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit) parts (root / "out") (root / "work")
      fun printed => do
        unless (printed.files.get? "choice.mjs").isSome do
          throw (IO.userError "missing moved file")
        IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
        let actual := GraphRealization.decode input state printed
        let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
        let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
        have files := state.readback (placementOnly := false) decoded installed (fun _ => startup)
        have _matched := cert.installed files.certified
        match rebuilt : reinstall actual state.templates with
        | .error reason => throw (IO.userError reason)
        | .ok output =>
          have strict : state.CertifiedOutput actual output := ⟨files, rebuilt⟩
          have _matchedPair := twice.installedRuns strict approved (some approved) left right
          let ⟨_⟩ ← IO.ofExcept (checkEnd (Machine.runProgram host state.startupDisplay 100 state.installed)
            (Machine.runProgram host state.startupDisplay 100 output))
          pure (.ok ())
    IO.ofExcept result

public def main : IO Unit := do
  comparePrograms
  stoppedJob
  thrownReply
  readback
