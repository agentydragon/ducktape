module

public import Operations.ScalarTree
public import Operations.StartupTransfer
import Operations.MachineClient

namespace EsmSplit.Approaches.Operations.LiveThrowFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit ModuleFiles

public def entry := "entry.mjs"
public def counter := "counter.mjs"

/-- Both writers move with the binding they update. Declare every output request in this batch. -/
public def ops : List Operation :=
  [.batch [⟨entry, counter, [0, 1, 2], .declared []⟩] [(entry, [counter])] .checked]

/-- Everything the post-startup client consumes is about the actual readback. -/
public structure Disk where
  input : GraphInput
  final : GraphState
  tree : Readback
  q : Program
  files : final.CertifiedOutput (GraphRealization.decode input final tree) q
  startup : StartupAt final.promises final.installed q final.startupDisplay World.probe referenceFuel
  before : CheckedLink final.installed World.probe final.startupDisplay
  after : CheckedLink q World.probe final.startupDisplay

/-- Give the client the original installed program and the program actually
reinstalled from the reread files. The callback runs before promotion. -/
public def stage (source out work : System.FilePath) (client : Disk → Except String α) :
    IO (Except String α) := do
  let parsed ← loadModule source
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program parsed.writtenImports)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match start : GraphState.init [] entry input with
  | .error why => return .error why
  | .ok initial =>
    match applied : applyAll (·.apply · []) initial ops with
    | .error why => return .error (toString why)
    | .ok final =>
      let shape := final.checked.program.modules.map fun m =>
        (m.name, m.body.map Prod.fst, (m.imports.map (·.source)).eraseDups)
      let expected := [(entry, [3,4], [counter]), (counter, [0,1,2], [])]
      unless decide (shape.Perm expected) && final.startupDisplay.isEmpty do
        return .error s!"unexpected layout: {repr shape}"
      certifyOutput (← IO.ofExcept (ScalarTree.outputParts input final)) out work fun tree => pure do
        let ⟨physical⟩ ← GraphRealization.check input initial final tree
        let ⟨q, installed, target⟩ ← (physical.strict start applied).output
        let original ← final.originalLink
        let pair : CheckedProbePair final.installed final.layout.installed := ⟨original.link, ← final.layout.link⟩
        have ps := (GraphState.applyAll_context applied).2.2.trans (GraphState.init_promises start)
        have hw : HostPromise.Worlds final.promises World.probe := by simp [ps, HostPromise.Worlds]
        let d := final.startupDisplay
        let ⟨sourceRun⟩ ← checkLinkedStartup hw (pair.before.forWorld World.probe d)
        let layout : CheckedSchedule _ _ _ := ⟨pair, final.layout.proof⟩
        match tag : final.layout.proof with
        | .behavioral .. => throw "live counter requires an ordered layout"
        | .ordered _ =>
          have level : final.layout.proof.strength = .allOutcomes := by rw [tag]; rfl
          match hit : checkStartupAt sourceRun layout level with
          | .error why => throw why
          | .ok ⟨startup⟩ =>
            let ⟨family⟩ ← layout.publicationFamily (completed := sourceRun) (level := level)
              (by rw [hit]; rfl)
            let files := final.readback (placementOnly := false) physical.decoded
              (installed.trans (congrArg Except.ok target)) (fun _ => ⟨_, _, startup⟩)
            have published := files.publishStartup family
            have checked := published.family q installed (by rw [tag])
            have normal := sourceRun.transfer (checked.before World.probe hw d referenceFuel)
            client ⟨input, final, tree, q, ⟨published.toReadback, installed⟩, normal,
              pair.before.forWorld World.probe d, target.symm ▸ pair.after.forWorld World.probe d⟩

private abbrev Lookup := Name → Option Addr
private abbrev Heap := State World.probe

private def readerAt (ns : Lookup) : M World.probe Val := do
  let some count := ns "count" | unknown "missing count"
  let some snapshot := ns "snapshot" | unknown "missing snapshot"
  unless ns "alias" == some count && count != snapshot do unknown "wrong alias or snapshot address"
  MachineClient.read ns "read"

private def check (ns : Lookup) (reader : Val) (step : String) (n : Float) : M World.probe Unit := do
  unless ← lift (strictEq (← MachineClient.read ns "read") reader World.probe.hostObject) do
    unknown s!"{step}: read changed identity"
  unless (← Machine.call 128 reader .undef []) == .num n do
    unknown s!"{step}: read() did not return {n}"
  for name in ["count", "alias", "snapshot"] do
    let expected := if name == "snapshot" then 0 else n
    unless (← MachineClient.read ns name) == .num expected do
      unknown s!"{step}: expected {name} = {expected}"

private def writer (ns : Lookup) (n : Float) : M World.probe Val :=
  MachineClient.invoke ns "writeThenThrow" 128 .undef [.num n]

private def afterThrow (ns : Lookup) (reader : Val) (n : Float) : M World.probe Unit := do
  let caught ← MachineClient.catchUser (do
    let _ ← writer ns n
    unknown s!"writeThenThrow({n}) returned") pure
  if caught == .num 7 then check ns reader s!"writeThenThrow({n})" n
  else unknown s!"writeThenThrow({n}) did not throw 7"

private def exercise (ns : Lookup) : M World.probe Unit := do
  let reader ← readerAt ns
  check ns reader "initial" 0
  let written ← MachineClient.invoke ns "write" 128 .undef [.num 2]
  if written == .num 2 then
    check ns reader "write(2)" 2
    afterThrow ns reader 5
    afterThrow ns reader 9
  else unknown "write(2) did not return 2"

/-- The very state returned by the raw throw feeds the retained reader and live-cell checks. -/
private def ThrowRead (ns : Lookup) (reader : Val) (n : Float) (s finish : Heap) : Prop :=
  ∃ t, writer ns n s = .throw (.num 7) t ∧
    check ns reader s!"writeThenThrow({n})" n t = .ok () finish

private theorem throwRead_of_ok {ns reader n s finish} (ok : afterThrow ns reader n s = .ok () finish) :
    ThrowRead ns reader n s finish := by
  cases raw : writer ns n s with
  | throw e t =>
    by_cases seven : e = .num 7
    · subst e
      refine ⟨t, raw, ?_⟩
      simpa [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, Val.engineError, pure] using ok
    · cases user : e.engineError <;>
      simp [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, user, seven, unknown, throwVal, pure] at ok
  | _ => simp [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, unknown] at ok

private def Steps (ns : Lookup) (s finish : Heap) : Prop :=
  ∃ reader held initial written checked five,
    readerAt ns s = .ok reader held ∧ check ns reader "initial" 0 held = .ok () initial ∧
    MachineClient.invoke ns "write" 128 .undef [.num 2] initial = .ok (.num 2) written ∧
    check ns reader "write(2)" 2 written = .ok () checked ∧
    ThrowRead ns reader 5 checked five ∧ ThrowRead ns reader 9 five finish

private theorem steps_of_ok {ns s finish} (ok : exercise ns s = .ok () finish) : Steps ns s finish := by
  unfold exercise at ok
  obtain ⟨reader, held, h, ok⟩ := bind_ok ok
  obtain ⟨_, initial, i, ok⟩ := bind_ok ok
  obtain ⟨v, written, w, ok⟩ := bind_ok ok
  split at ok
  next two =>
    have : v = .num 2 := by simpa using two
    subst v
    obtain ⟨_, checked, c, ok⟩ := bind_ok ok
    obtain ⟨_, five, f, n⟩ := bind_ok ok
    exact ⟨reader, held, initial, written, checked, five, h, i, w, c, throwRead_of_ok f, throwRead_of_ok n⟩
  next => cases ok

/-- Keep the exercise and its step witnesses private while exposing the audited claim.
The two pure results identify the common namespace and drained state without running
another client at test time. -/
public def SharedProgress (disk : Disk) (owner : Name) (rows : EntryExports.Bindings) : Prop :=
  ∀ finish, MachineClient.run disk.before owner referenceFuel exercise = .ok () finish →
    MachineClient.run disk.after owner referenceFuel exercise = .ok () finish ∧
    ∃ s, MachineClient.run disk.before owner referenceFuel pure = .ok (fun name => rows.lookup name) s ∧
      MachineClient.run disk.after owner referenceFuel pure = .ok (fun name => rows.lookup name) s ∧
      Steps (fun name => rows.lookup name) s finish

/-- One source success gives the same completed exercise and every checked successor on disk. -/
public theorem sharedSteps (disk : Disk) {owner : CoreJS.Module} (member : owner ∈ disk.final.before.modules)
    {rows} (resolved : EntryExports.resolve owner.name disk.before.linked = .ok rows)
    (unique : (rows.map Prod.fst).Nodup) : SharedProgress disk owner.name rows := by
  intro finish ok
  have same := MachineClient.installed disk.files disk.startup disk.before disk.after member resolved unique exercise
  obtain ⟨s, normal, _⟩ := disk.startup.normal
  have start : MachineClient.run disk.before owner.name referenceFuel pure = .ok (fun name => rows.lookup name) s := by
    simp only [MachineClient.run, normal, Res.bindM, resolved]; rfl
  have entered := MachineClient.installed disk.files disk.startup disk.before disk.after member resolved unique
    (fun ns => (pure ns : M World.probe Lookup))
  exact ⟨same.symm.trans ok, s, start, entered.symm.trans start,
    steps_of_ok (by simpa only [MachineClient.run, normal, Res.bindM, resolved] using ok)⟩

public def observe (disk : Disk) : Except String Unit := do
  match found : disk.final.before.modules.find? (·.name == entry) with
  | none => throw "original entry missing"
  | some owner =>
    match resolved : EntryExports.resolve owner.name disk.before.linked with
    | .error why => throw why
    | .ok rows =>
      let .isTrue unique := (inferInstance : Decidable (rows.map Prod.fst).Nodup)
        | throw "duplicate original export name"
      let requireOk (side : String) : Res World.probe Unit → Except String Unit
        | .ok () _ => pure ()
        | .unknown why _ => throw s!"{side}: {why}"
        | .fuel => throw s!"{side}: exhausted fuel"
        | .violated why => throw s!"{side}: violated promise: {why}"
        | .throw _ _ => throw s!"{side}: uncaught exception"
      match ok : MachineClient.run disk.before owner.name referenceFuel exercise with
      | .ok () _ =>
        have _steps := sharedSteps disk (List.mem_of_find?_eq_some found) resolved unique _ ok
        requireOk "disk" (MachineClient.run disk.after owner.name referenceFuel exercise)
      | other => requireOk "source" other

end EsmSplit.Approaches.Operations.LiveThrowFixture
