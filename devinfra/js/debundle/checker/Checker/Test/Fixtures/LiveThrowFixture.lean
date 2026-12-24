module

import Checker.Test.Fixtures.SavedStartup
public import Checker.Scalar.Tree
public import Checker.Startup.Transfer
public import Checker.Machine.Client

open Debundle.Request EsmSplit

namespace Debundle.Checker.LiveThrowFixture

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
      stageFull input initial final out work fun tree actual same physical => do
        let ⟨q, installed, target⟩ ← (physical.strict start applied).outputFrom actual same
        let original ← final.originalLink
        let pair : CheckedProbePair final.installed final.layout.installed := ⟨original.link, ← final.layout.link⟩
        have ps := (GraphState.applyAll_context applied).2.2.trans (GraphState.init_promises start)
        have hw : HostPromise.Worlds final.promises World.probe := by simp [ps, HostPromise.Worlds]
        let d := final.startupDisplay
        let ⟨sourceRun⟩ ← checkLinkedStartup hw (pair.before.forWorld World.probe d)
        let layout : CheckedSchedule _ _ _ := ⟨pair, final.layout.proof⟩
        match tag : final.layout.proof with
        | .initial _ | .certified _ | .behavioral .. => throw "live counter requires an ordered layout"
        | .ordered _ =>
          have level : final.layout.proof.strength = .allOutcomes := by rw [tag]; rfl
          let decision := layout.prepareStartup sourceRun level
          match hit : decision.atReference with
          | .error why => throw why
          | .ok ⟨startup⟩ =>
            let ⟨family⟩ ← decision.publicationFamily (by rw [hit]; rfl)
            let files := final.readback (placementOnly := false) physical.decoded
              (installed.trans (congrArg Except.ok target)) (fun _ => ⟨_, _, startup⟩)
            have published := files.publishStartup family
            have checked := published.family q installed
            have normal := sourceRun.transfer (checked.before World.probe hw d referenceFuel)
            client ⟨input, final, tree, q, ⟨published.toReadback, installed⟩, normal,
              pair.before.forWorld World.probe d, target.symm ▸ pair.after.forWorld World.probe d⟩

private abbrev Lookup := CoreJS.Name → Option Addr

private def readerAt (ns : Lookup) : M World.probe Val := do
  let some count := ns "count" | unknown "missing count"
  let some snapshot := ns "snapshot" | unknown "missing snapshot"
  if ns "alias" = some count ∧ count ≠ snapshot then MachineClient.read ns "read"
  else unknown "wrong alias or snapshot address"

private def expect (ns : Lookup) (step name : String) (n : Float) : M World.probe Unit := do
  let value ← MachineClient.read ns name
  if value == .num n then pure () else unknown s!"{step}: expected {name} = {n}"

private def check (ns : Lookup) (reader : Val) (step : String) (n : Float) : M World.probe Unit := do
  let current ← MachineClient.read ns "read"
  if ← lift (strictEq current reader World.probe.hostObject) then
    let answer ← Machine.call 128 reader .undef []
    if answer == .num n then
      expect ns step "count" n
      expect ns step "alias" n
      expect ns step "snapshot" 0
    else unknown s!"{step}: read() did not return {n}"
  else unknown s!"{step}: read changed identity"

private theorem read_same {ns name s t v} (h : MachineClient.read ns name (w := World.probe) s = .ok v t) :
    t = s := by
  cases address : ns name with
  | none => simp [MachineClient.read, address, unknown] at h
  | some a =>
    simp only [MachineClient.read, address] at h
    cases hb : s.cellAt a with
    | none => simp [readCell, M.bind_apply, getState, hb, throwErr, throwVal] at h
    | some b =>
      obtain ⟨value, mutableFlag⟩ := b
      cases value <;> simp [readCell, M.bind_apply, getState, hb, pure, throwErr, throwVal] at h
      exact h.2.symm

private theorem readerAt_ok {ns s reader t} (ok : readerAt ns s = .ok reader t) :
    ∃ count snapshot, ns "count" = some count ∧ ns "alias" = some count ∧
      ns "snapshot" = some snapshot ∧ count ≠ snapshot ∧
      MachineClient.read ns "read" s = .ok reader s ∧ t = s := by
  cases live : ns "count" with
  | none => simp [readerAt, live, unknown] at ok
  | some count =>
    cases stale : ns "snapshot" with
    | none => simp [readerAt, live, stale, unknown] at ok
    | some snapshot =>
      simp only [readerAt, live, stale] at ok
      split at ok
      next addresses =>
        have same := read_same ok
        subst t
        exact ⟨count, snapshot, rfl, addresses.1, rfl, addresses.2, ok, rfl⟩
      next => cases ok

private theorem expect_ok {ns step name n s t} (ok : expect ns step name n s = .ok () t) :
    MachineClient.read ns name s = .ok (.num n) s ∧ t = s := by
  unfold expect at ok
  obtain ⟨v, mid, read, branch⟩ := bind_ok ok
  have same := read_same read
  subst mid
  split at branch
  next eq => simp only [beq_iff_eq] at eq; subst v; cases branch; exact ⟨read, rfl⟩
  next => cases branch

/-- A fresh export lookup identifies the retained reader by JavaScript strict
equality. Read all three bindings in the state returned by that call. -/
@[expose] public def Reading (ns : CoreJS.Name → Option Addr) (reader : Val) (n : Float)
    (s t : State World.probe) : Prop :=
  ∃ current, MachineClient.read ns "read" s = .ok current s ∧
    strictEq current reader World.probe.hostObject = .ok true ∧
    Machine.call 128 reader .undef [] s = .ok (.num n) t ∧
    MachineClient.read ns "count" t = .ok (.num n) t ∧
    MachineClient.read ns "alias" t = .ok (.num n) t ∧
    MachineClient.read ns "snapshot" t = .ok (.num 0) t

private theorem reading {ns reader step n s t} (ok : check ns reader step n s = .ok () t) :
    Reading ns reader n s t := by
  unfold check at ok
  obtain ⟨current, mid, read, compare⟩ := bind_ok ok
  have state := read_same read
  subst mid
  obtain ⟨same, next, identity, guarded⟩ := bind_ok compare
  cases test : strictEq current reader World.probe.hostObject with
  | error reason => cases reason <;> simp [test, lift, throwErr, throwVal, unknown] at identity
  | ok flag =>
    simp only [test, lift] at identity
    cases identity
    cases same with
    | false => cases guarded
    | true =>
      simp only [ite_true] at guarded
      obtain ⟨v, afterCall, call, result⟩ := bind_ok guarded
      split at result
      next value =>
        simp only [beq_iff_eq] at value
        subst v
        obtain ⟨_, first, count, tail⟩ := bind_ok result
        obtain ⟨_, second, alias, snapshot⟩ := bind_ok tail
        obtain ⟨c, rfl⟩ := expect_ok count
        obtain ⟨a, rfl⟩ := expect_ok alias
        obtain ⟨stale, rfl⟩ := expect_ok snapshot
        exact ⟨current, read, test, call, c, a, stale⟩
      next => cases result

private def writer (ns : Lookup) (n : Float) : M World.probe Val :=
  MachineClient.invoke ns "writeThenThrow" 128 .undef [.num n]

private def afterThrow (ns : Lookup) (reader : Val) (n : Float) : M World.probe Unit := do
  let caught ← MachineClient.catchUser (do
    let _ ← writer ns n
    unknown s!"writeThenThrow({n}) returned") pure
  if caught == .num 7 then check ns reader s!"writeThenThrow({n})" n
  else unknown s!"writeThenThrow({n}) did not throw 7"

public def exercise (ns : CoreJS.Name → Option Addr) : M World.probe Unit := do
  let reader ← readerAt ns
  check ns reader "initial" 0
  let written ← MachineClient.invoke ns "write" 128 .undef [.num 2]
  if written == .num 2 then
    check ns reader "write(2)" 2
    afterThrow ns reader 5
    afterThrow ns reader 9
  else unknown "write(2) did not return 2"

/-- The very state returned by the raw throw feeds the retained reader and live-cell checks. -/
@[expose] public def ThrowRead (ns : CoreJS.Name → Option Addr) (reader : Val) (n : Float)
    (s finish : State World.probe) : Prop :=
  ∃ t, MachineClient.invoke ns "writeThenThrow" 128 .undef [.num n] s = .throw (.num 7) t ∧
    Reading ns reader n t finish

private theorem throwRead_of_ok {ns reader n s finish} (ok : afterThrow ns reader n s = .ok () finish) :
    ThrowRead ns reader n s finish := by
  cases raw : writer ns n s with
  | throw e t =>
    by_cases seven : e = .num 7
    · subst e
      refine ⟨t, raw, reading (step := s!"writeThenThrow({n})") ?_⟩
      simpa [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, Val.engineError, pure] using ok
    · cases user : e.engineError <;>
      simp [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, user, seven, unknown, throwVal, pure] at ok
  | _ => simp [afterThrow, MachineClient.catchUser, M.bind_apply, attempt, raw, unknown] at ok

/-- One reader and one pair of distinct live and snapshot cells throughout the exercise. -/
@[expose] public def Steps (ns : CoreJS.Name → Option Addr) (s finish : State World.probe) : Prop :=
  ∃ count snapshot reader initial written checked five,
    ns "count" = some count ∧ ns "alias" = some count ∧
    ns "snapshot" = some snapshot ∧ count ≠ snapshot ∧
    MachineClient.read ns "read" s = .ok reader s ∧ Reading ns reader 0 s initial ∧
    MachineClient.invoke ns "write" 128 .undef [.num 2] initial = .ok (.num 2) written ∧
    Reading ns reader 2 written checked ∧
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
    obtain ⟨count, snapshot, live, alias, stale, distinct, read, rfl⟩ := readerAt_ok h
    exact ⟨count, snapshot, reader, initial, written, checked, five, live, alias, stale, distinct,
      read, reading i, w, reading c, throwRead_of_ok f, throwRead_of_ok n⟩
  next => cases ok

/-- The two pure results identify the common namespace and drained state without running
another client at test time. -/
@[expose] public def SharedProgress (disk : Disk) (owner : CoreJS.Name) (rows : EntryExports.Bindings) : Prop :=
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

end Debundle.Checker.LiveThrowFixture
