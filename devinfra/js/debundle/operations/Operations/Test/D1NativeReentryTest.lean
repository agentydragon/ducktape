module

public import Operations.Callback.Queue
public import Operations.SuspendExchange
import Operations.Graph.Trace
import Operations.Rename
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.ESTreeUnits
import NativeJs.Input

@[expose] public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

namespace NativeReentry

inductive Reply where
  | grant | deny | refuse
  deriving Repr, DecidableEq

inductive Phase where
  | start
  | registered (writer : Nat)
  | writing (writer first : Nat)
  | answered (writer first : Nat)
  | observed (writer first seen : Nat)
  | retrying (writer first seen last : Nat)
  | returned (writer first seen last : Nat)
  | finished (writer first seen last final : Nat)

/-- No recordings. Only the decision reply varies. Both reentries must
return the same scalar even though their arguments are different objects. -/
abbrev host (reply : Reply) : World where
  σ := Phase
  init := .start
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s =>
      if ["register", "decide", "report", "retry"].contains name then some (.identity name, s) else none
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, .start =>
      (.done (.prim .undef), .registered k)
    | .host "decide" (.prim .undef) [.handle a] false, .registered k =>
      (.call (.handle k) (.prim .undef) [.handle a], .writing k a)
    | .value (.prim (.num 7)), .writing k a =>
      (if reply = .refuse then .throw (.prim (.str "refused")) else .done (.prim (.bool (reply == .grant))),
        .answered k a)
    | .host "report" (.prim .undef) [.handle b] false, .answered k a =>
      (.done (.prim .undef), .observed k a b)
    | .host "retry" (.prim .undef) [.handle c] false, .observed k a b =>
      (.call (.handle k) (.prim .undef) [.handle c], .retrying k a b c)
    | .value (.prim (.num 7)), .retrying k a b c =>
      (.done (.prim (.num 7)), .returned k a b c)
    | .host "report" (.prim .undef) [.handle z] false, .returned k a b c =>
      (.done (.prim .undef), .finished k a b c z)
    | _, s => (.unknown "unexpected interaction", s)


/-- Compare named identities within the real linked scope. A later call
erases the denial write, so the final cell and return value alone cannot
tell whether the first report observed the right object. -/
def snapshot (p : Program) (d : Display) {r} (s t : State (host r)) : Option Bool := do
  let cells ← readExports p (link p (initialState (host r) p.regions d))
  let live ← cells.lookup "current"
  guard (cells.lookup "mirror" == some live)
  let watch ← cells.lookup "watch"
  let .obj promise ← (s.cellAt watch).bind Binding.value | none
  guard (SuspendExchange.waiting s watch promise false && t.jobs.isEmpty && t.microtaskErrors.isEmpty)
  guard ((t.cellAt watch).bind Binding.value == some (.obj promise))
  guard ((t.objAt promise).bind Obj.promise == some (.fulfilled (.num 7)))
  let .answered k a := s.world.state | none
  let .finished writer first seen last final := t.world.state | none
  guard (writer == k && first == a)
  let fn ← s.world.handed[k]?
  let x ← s.world.handed[a]?
  let y ← t.world.handed[seen]?
  let z ← t.world.handed[last]?
  guard (t.world.handed[final]? == some z && t.world.handed[k]? == some fn && t.world.handed[a]? == some x)
  let denial ← cells.lookup "denied"
  let .obj other ← (s.cellAt denial).bind Binding.value | none
  guard ([fn, x, other, z].eraseDups.length == 4 && (y == x || y == other))
  for state in [s,t] do
    for (name, obj) in [("send", fn), ("first", x), ("denied", other), ("last", z)] do
      let cell ← cells.lookup name
      guard ((state.cellAt cell).bind Binding.value == some (.obj obj))
  guard (s.cellAt live == some ⟨some (.obj y), true⟩ && t.cellAt live == some ⟨some (.obj z), true⟩)
  return y == other

def exit {w} (r : Reply) (paused final : State w) : Res w Unit :=
  if r = .refuse then .throw (.str "refused") paused else .ok () final

/-- On refusal the machine exits with the job still queued. Only a
separate host checkpoint executes the two reports and intervening retry. -/
theorem machine {w d fuel p r} {paused final : State w}
    (ready : beforeJobs w d fuel p = exit r paused paused)
    (drain : Machine.drainJobs fuel fuel paused = .ok () final) :
    Machine.runProgram w d fuel p = exit r paused final := by
  rw [CallbackQueue.machine, ready]
  cases r <;> first | rfl | exact drain

def Saw (p : Program) (d : Display) (fuel : Nat) (r : Reply) (denial : Bool) : Prop :=
  ∃ paused final : State (host r),
    beforeJobs (host r) d fuel p = exit r paused paused ∧
    Machine.drainJobs fuel fuel paused = .ok () final ∧
    Machine.runProgram (host r) d fuel p = exit r paused final ∧
    snapshot p d paused final = some denial

/-- The checkpoint and its host drain are deterministic even when the
production run itself ends in the throw. -/
theorem unique {p d fuel r x y} (left : Saw p d fuel r x) (right : Saw p d fuel r y) : x = y := by
  obtain ⟨s, t, sync, jobs, _, a⟩ := left
  obtain ⟨s', t', sync', jobs', _, b⟩ := right
  have equal := sync.symm.trans sync'
  have same : s = s' := by cases r <;> simp [exit] at equal <;> exact equal
  subst s'
  have sameEnd := jobs.symm.trans jobs'
  cases sameEnd
  exact Option.some.inj (a.symm.trans b)

def Matches (p q : Program) (d : Display) (fuel : Nat) : Prop :=
  ∀ r, ∃ bit, Saw p d fuel r bit ∧ Saw q d fuel r bit

theorem denialFault {p q d fuel} (original : Saw p d fuel .deny true)
    (mutant : Saw q d fuel .deny false) : ¬ Matches p q d fuel := by
  intro same
  obtain ⟨_, left, right⟩ := same .deny
  exact (by decide : true ≠ false) ((unique original left).trans (unique right mutant))

end NativeReentry

end

open CoreJS EsmSplit EsmSplit.Approaches.Operations NativeReentry

private def trial (p : Program) (d : Display) (fuel : Nat) (r : Reply) (bit : Bool) :
    Except String (PLift (Saw p d fuel r bit)) := do
  let finish (s : State (host r)) (sync : beforeJobs (host r) d fuel p = NativeReentry.exit r s s) :
      Except String (PLift (Saw p d fuel r bit)) := do
    match done : Machine.drainJobs fuel fuel s with
    | .ok () t =>
      if seen : snapshot p d s t = some bit then
        return ⟨⟨s, t, sync, done, machine sync done, seen⟩⟩
      throw "unexpected alias, promise or callback"
    | _ => throw "checkpoint did not finish"
  match run : beforeJobs (host r) d fuel p with
  | .ok () s =>
    if h : r ≠ .refuse then finish s (by simpa [NativeReentry.exit, h] using run)
    else throw "missing refusal"
  | .throw v s =>
    if h : r = .refuse ∧ v = .str "refused" then finish s (by simpa [NativeReentry.exit, h.1, h.2] using run)
    else throw "unexpected throw"
  | _ => throw "incomplete synchronous run"


private def entry := "entry.mjs"
private def tokens := "main/tokens.mjs"
private def slot := "main/slot.mjs"

private def load (root : System.FilePath) : IO (GraphState × GraphState) := do
  let parsed ← NativeJs.readModule (root / entry)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let ops := [Operation.batch [⟨entry, tokens, [0,2,4], .declared []⟩,
    ⟨entry, slot, [1,3], .declared []⟩] [(entry, [tokens, slot])],
    .rename ⟨slot, "write", "publish"⟩]
  let final ← IO.ofExcept ((applyAll (·.apply · []) initial ops).mapError (·.refusal.reason))
  let [part] := final.checked.parts | throw (IO.userError "unexpected input modules")
  let mut files : ESTree.Files := ∅
  for name in [entry, tokens, slot] do
    let read ← NativeJs.readModule (root / "out" / name)
    files := files.insert name (restoreProgram part.renames.restore (· != entry) name read.program)
  let actual := ConstructedOutput.decodeConstructedOutput files final.checked.program
    input.profile (some (.single entry file.nodes)) [entry]
  discard <| IO.ofExcept (ConstructedOutput.checkDecodedOutput actual final.checked.program)
  discard <| IO.ofExcept (final.checkInstallation actual)
  return (initial, final)


private def compareTrials (p q : Program) (d : Display) (fuel : Nat) (faulty : Bool) :
    Except String (PLift (Matches p q d fuel)) := do
  let pair (r : Reply) : Except String (PLift (∃ bit, Saw p d fuel r bit ∧ Saw q d fuel r bit)) := do
    let expected := r == .deny && !faulty
    let ⟨original⟩ ← (trial p d fuel r expected).mapError fun e => s!"input {repr r}: {e}"
    let ⟨split⟩ ← (trial q d fuel r expected).mapError fun e => s!"output {repr r}: {e}"
    return ⟨⟨expected, original, split⟩⟩
  let ⟨g⟩ ← pair .grant
  let ⟨d⟩ ← pair .deny
  let ⟨r⟩ ← pair .refuse
  return ⟨fun | .grant => g | .deny => d | .refuse => r⟩

public def main (args : List String) : IO Unit := do
  let [good, bad] := args | throw (IO.userError "expected two workspaces")
  let (source, out) ← load good
  let (fault, mutant) ← load bad
  let d := out.startupDisplay
  let fuel := 512
  let .error _ := compareTrials source.installed source.installed d 0 false
    | throw (IO.userError "accepted matching exhaustion")
  discard <| IO.ofExcept (compareTrials source.installed out.layout.installed d fuel false)
  discard <| IO.ofExcept (compareTrials fault.installed mutant.layout.installed d fuel true)
  let ⟨left⟩ ← IO.ofExcept (trial source.installed d fuel .deny true)
  let ⟨right⟩ ← IO.ofExcept (trial mutant.layout.installed d fuel .deny false)
  have _negative := denialFault left right
  let .error _ := compareTrials source.installed mutant.layout.installed d fuel false
    | throw (IO.userError "accepted a denial fault")
