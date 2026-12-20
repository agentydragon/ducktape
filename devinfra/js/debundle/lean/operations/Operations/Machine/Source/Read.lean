module

public import Operations.Machine.Region
public import Operations.Source.Allocation

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceReadFrame

open CoreJS SourceAllocation

variable {W : World} {s t : State W}

structure Kept (rows : List Nat) (s t : State W) : Prop where
  cell : ∀ a : Addr, a.region ∈ rows → t.cellAt a = s.cellAt a
  obj : ∀ a : Addr, a.region ∈ rows → t.objAt a = s.objAt a
  display : t.display = s.display

variable {rows : List Nat}

theorem Kept.trans (first : Kept rows s t) {u : State W} (rest : Kept rows t u) : Kept rows s u :=
  ⟨fun a h => (rest.cell a h).trans (first.cell a h),
   fun a h => (rest.obj a h).trans (first.obj a h), rest.display.trans first.display⟩

/-- Only the write region matters. Running against the same state satisfies
the read agreement for every predicate, including reads of the protected rows. -/
theorem Kept.ofLocal {r : Nat} {R : Addr → Prop} {m : M W α} {v : α}
    (away : r ∉ rows) (here : s.region = r) (frame : Local r R m)
    (ran : m s = .ok v t) : Kept rows s t := by
  obtain ⟨H, C, rfl, _⟩ := frame _ _ _ _ (Sees.refl here) ran
  have outside (a : Addr) (mem : a.region ∈ rows) : a.region ≠ r := fun eq => away (eq ▸ mem)
  exact ⟨fun a ha => (State.cellAt_put s r H C a).trans (ite_eq_right (outside a ha)),
    fun a ha => (State.objAt_put s r H C a).trans (ite_eq_right (outside a ha)), rfl⟩

theorem Kept.inRegion {id : Nat} {R : Addr → Prop} {m : M W α} {v : α}
    (away : id + 1 ∉ rows) (frame : Local (id + 1) R m)
    (ran : CoreJS.inRegion id m s = .ok v t) : Kept rows s t := by
  obtain ⟨_, exec, rfl⟩ := inRegion_ok_state ran
  have kept := Kept.ofLocal away rfl frame exec
  exact ⟨kept.cell, kept.obj, kept.display⟩

/-- Use the declaration's own row as the excluded read region. This admits
external reads such as a const alias or an array of earlier references.
Every admitted destination and allocation is outside the protected rows. -/
def machinePreserves? (w : World) (n : Nat) (rows : List Nat) : (xs : List LinkedUnit) →
    Option (PLift (∀ s t : State w, Machine.runUnits (n + 8) xs s = .ok () t → Kept rows s t))
  | [] => some ⟨by intro s t ran; cases ran; exact ⟨fun _ _ => rfl, fun _ _ => rfl, rfl⟩⟩
  | (id, stmt, env) :: us => do
    if away : id + 1 ∉ rows then
      let ⟨frame⟩ ← MachineRegion.local? w n id (id, stmt, env)
      let ⟨rest⟩ ← machinePreserves? w n rows us
      return ⟨by
        intro s t ran
        rw [Machine.runUnits] at ran
        obtain ⟨_, mid, head, tail⟩ := bind_ok ran
        exact (Kept.inRegion away frame head).trans (rest mid t tail)⟩
    else none

/-- The exact code and environment live at the address stored in the
reader's binding. The captured parameter is a separate mutable cell. -/
structure ReaderAt (d : Shape) (env : Env) (binding addr param : Addr) (arg : Val)
    (s : State W) : Prop where
  bound : s.cellAt binding = some ⟨some (.obj addr), false⟩
  live : Live s addr env d.child
  capture : (captured env d.child).vars.lookup d.param = some param
  value : s.cellAt param = some ⟨some arg, true⟩

def footprint (binding addr param : Addr) : List Nat :=
  [binding.region, addr.region, param.region, functionToString.region]

variable {d : Shape} {env : Env} {binding addr param : Addr} {arg : Val}

theorem ReaderAt.carry (before : ReaderAt d env binding addr param arg s)
    (frame : Kept (footprint binding addr param) s t) :
    ReaderAt d env binding addr param arg t := by
  obtain ⟨o, found, plain, code⟩ := before.live
  exact ⟨(frame.cell binding (by simp [footprint])).trans before.bound,
    ⟨o, (frame.obj addr (by simp [footprint])).trans found, plain, code⟩, before.capture,
    (frame.cell param (by simp [footprint])).trans before.value⟩

/-- A zero-argument reader of a simple variable has no implicit frame
when the body mentions neither arguments nor new.target. -/
theorem ReaderAt.call (atRead : ReaderAt d env binding addr param arg s)
    (args : (freeStmts d.child.body).contains "arguments" = false)
    (target : (freeStmts d.child.body).contains newTargetName = false) (n : Nat) :
    Machine.call (n + 7) (.obj addr) .undef [] s = .ok arg s := by
  refine Live.call (display := d.inner) (x := d.param) (key := d.key)
    atRead.live ?_ atRead.capture atRead.value n
  change enterFunction d.child (captured env d.child) .undef [] .undef s = _
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, target,
    Bool.and_false, Bool.false_eq_true, ↓reduceIte, pure_bind]
  rfl

end EsmSplit.Approaches.Operations.SourceReadFrame

namespace EsmSplit.Approaches.Operations.SourceStartupOrigin

open CoreJS ModuleFiles SourceAllocation SourceReadFrame LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c}

abbrev S := State World.probe

/-- The same obligations at the intrinsic boundary, discharged either by a
prefix proof or by revalidating the live receiver for harder schedules. -/
def AtRead {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (s : S) (env : Env) (name : Name) (k : Nat) : Prop :=
  readVar env name s = .ok (.obj a.addr) s ∧
  Live s a.addr a.env origin.d.child ∧
  Machine.call (k + 7) (.obj a.addr) .undef [] s = .ok arg s ∧
  dispatch c.view (k + 4) (.obj functionToString) (.obj a.addr) [] s = .ok (.str origin.text) s

/-- Check the saved binding, capture, method and display once at initialization.
The frame proves they survive to the read. Only the destination scope needs
a lookup there, to rule out shadowing. -/
def protectedRows? {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (env : Env) (name : Name) (saved : S)
    (initialized : initVar env name (.obj a.addr) a.state = .ok () saved)
    (destEnv : Env) (k : Nat) :
    Option {rows : List Nat // ∀ inside : S, Kept rows saved inside → AtRead a inside destEnv name k} := do
  let some binding := env.vars.lookup name | none
  let ⟨dest⟩ ← SyntaxMatch.scalarEq (destEnv.vars.lookup name) (some binding)
  let ⟨slot⟩ ← SyntaxMatch.scalarEq (env.vars.lookup name) (some binding)
  let ⟨bound⟩ ← SyntaxMatch.scalarEq (saved.cellAt binding) (some ⟨some (.obj a.addr), false⟩)
  let closed := captured a.env origin.d.child
  let some param := closed.vars.lookup origin.d.param | none
  let ⟨cap⟩ ← SyntaxMatch.scalarEq (closed.vars.lookup origin.d.param) (some param)
  let ⟨value⟩ ← SyntaxMatch.scalarEq (saved.cellAt param) (some ⟨some arg, true⟩)
  let ⟨args⟩ ← SyntaxMatch.scalarEq ((freeStmts origin.d.child.body).contains "arguments") false
  let ⟨target⟩ ← SyntaxMatch.scalarEq ((freeStmts origin.d.child.body).contains newTargetName) false
  let ⟨shown⟩ ← SyntaxMatch.scalarEq saved.display p.final.startupDisplay
  let some method := saved.objAt functionToString | none
  let ⟨found⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (saved.objAt functionToString) (some method)
  let ⟨plain⟩ ← SyntaxMatch.scalarEq method.proxy none
  let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch method.code
    (some (.host IntrinsicName.functionPrototypeToString))
  return ⟨footprint binding a.addr param, by
    intro inside kept
    have initial : ReaderAt origin.d a.env binding a.addr param arg saved := by
      refine ⟨bound, ?_, cap, value⟩
      obtain ⟨o, atAddr, ordinary, closure⟩ := a.live
      simp only [initVar, slot, setCell] at initialized
      cases initialized
      exact ⟨o, atAddr, ordinary, closure⟩
    have current := initial.carry kept
    refine ⟨?_, current.live, current.call args target k, ?_⟩
    · simp only [readVar, dest, M.bind_apply, getState, current.bound]
      rfl
    · obtain ⟨o, atAddr, ordinary, closure⟩ := current.live
      have methodAt := (kept.obj functionToString (by simp [footprint])).trans found
      rw [dispatch_lookup c.view (kept.display.trans shown)
        methodAt plain code atAddr ordinary closure (by rfl) (key := origin.d.key) (by rfl), origin.row]⟩

/-- When the endpoint is already known, only a preservation proof is needed. -/
def carriedWith? {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (env : Env) (name : Name) (saved : S)
    (initialized : initVar env name (.obj a.addr) a.state = .ok () saved)
    (destEnv : Env) (inside : S) (k : Nat)
    (frame? : ∀ rows, Option (PLift (Kept rows saved inside))) :
    Option (PLift (AtRead a inside destEnv name k)) := do
  let ⟨rows, carry⟩ ← protectedRows? a env name saved initialized destEnv k
  let ⟨kept⟩ ← frame? rows
  return ⟨carry inside kept⟩

/-- The machine prefix starts after the initializer's region reset. Entering
the read region also leaves the cells, objects and display unchanged. -/
def machineCarried? {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (env : Env) (name : Name) (saved : S)
    (initialized : initVar env name (.obj a.addr) a.state = .ok () saved)
    (n : Nat) (pre : List LinkedUnit) (before : S)
    (reached : Machine.runUnits (n + 8) pre { saved with region := 0 } = .ok () before)
    (id : Nat) (destEnv : Env) (k : Nat) :
    Option (PLift (AtRead a { before with region := id + 1 } destEnv name k)) :=
  carriedWith? a env name saved initialized destEnv { before with region := id + 1 } k fun rows => do
    let ⟨preserves⟩ ← machinePreserves? World.probe n rows pre
    return ⟨by
      have kept := preserves _ _ reached
      exact ⟨kept.cell, kept.obj, kept.display⟩⟩

end EsmSplit.Approaches.Operations.SourceStartupOrigin

end
