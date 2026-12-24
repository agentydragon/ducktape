module

public import Checker.IsolatedInitializer
public import Checker.Machine.Exchange
public import Checker.Machine.Footprint.Trace
import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

/-! What a linked prefix establishes about the state it reaches.

A summarized statement advances one probe state by its edits. Any other
statement may call the host, so its probe execution proves nothing about
other worlds. The probe state then stays as it was, and only points proved
to survive an arbitrary execution remain known. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine IsolatedInitializer

variable {ready : State World.probe} {pre : List LinkedUnit}

/-- Successful states of the actual prefix, at any world, display and fuel. -/
@[expose] def Reaches (ready : State World.probe) (pre : List LinkedUnit) {w : World} (t : State w) : Prop :=
  ∃ d fuel, Machine.runUnits fuel pre (linkState w d ready) = .ok () t

structure Known (ready : State World.probe) (pre : List LinkedUnit) where
  state : State World.probe
  holds : Point → Bool
  agrees : ∀ w (t : State w), Reaches ready pre t → ∀ p, holds p = true → p.view t = p.view state
  /-- Every reached state is `state` itself, up to the world. This lasts
  until the first statement without a summary. -/
  linked : Option (PLift (∀ w d fuel (t : State w),
    Machine.runUnits fuel pre (linkState w d ready) = .ok () t → t = linkState w d state))

private theorem runAll_link (w : World) (d : Display) (es : List Edit) (s : State World.probe) :
    runAll es (linkState w d s) = linkState w d (runAll es s) := by
  induction es generalizing s with
  | nil => rfl
  | cons e es ih =>
    change runAll es (e.run (linkState w d s)) = linkState w d (runAll es (e.run s))
    rw [← ih]
    cases e <;> rfl

private theorem split_last {w : World} {fuel : Nat} {u : LinkedUnit} {s t : State w}
    (ran : Machine.runUnits fuel (pre ++ [u]) s = .ok () t) :
    ∃ mid, Machine.runUnits fuel pre s = .ok () mid ∧ Machine.runUnits fuel [u] mid = .ok () t := by
  rw [MachineExchange.append] at ran
  obtain ⟨_, mid, first, last⟩ := bind_ok ran
  exact ⟨mid, first, last⟩

def Known.start (ready : State World.probe) : Known ready [] :=
  ⟨ready, fun _ => true, by
    rintro w t ⟨d, fuel, ran⟩ p -
    cases ran
    cases p <;> rfl, some ⟨fun _ _ _ _ ran => by cases ran; rfl⟩⟩

private theorem Known.agree (k : Known ready pre) {ps : List Point} (held : ps.all k.holds = true) {w : World}
    {t : State w} (reached : Reaches ready pre t) : Agree ps k.state t :=
  fun p mem => k.agrees w t reached p (List.all_eq_true.mp held p mem)

/-- A summarized statement: a point it writes is known once the edit's own
inputs are. -/
private def Known.advance (k : Known ready pre) {u : LinkedUnit} (x : Summary k.state u)
    (held : x.needs.all k.holds = true) (completes : x.throws = false) : Known ready (pre ++ [u]) :=
  have after {w : World} {fuel : Nat} {mid t : State w} (agree : Agree x.needs k.state mid)
      (ran : Machine.runUnits fuel [u] mid = .ok () t) : t = { runAll x.edits mid with region := 0 } := by
    rw [x.runUnits completes agree] at ran
    split at ran
    · contradiction
    · cases ran; rfl
  { state := { runAll x.edits k.state with region := 0 }
    holds := fun p => k.linked.isSome || (beforeAll x.edits p).all k.holds
    linked := k.linked.map fun ⟨link⟩ => ⟨by
      intro w d fuel t ran
      obtain ⟨mid, first, last⟩ := split_last ran
      rw [after (k.agree held ⟨d, fuel, first⟩) last, link w d fuel mid first, runAll_link]
      rfl⟩
    agrees := by
      rintro w t ⟨d, fuel, ran⟩ p known
      obtain ⟨mid, first, last⟩ := split_last ran
      have agree := k.agree held ⟨d, fuel, first⟩
      rw [after agree last]
      have inputs : Agree (beforeAll x.edits p) k.state mid := by
        cases link : k.linked with
        | some h =>
          rw [h.down w d fuel mid first]
          intro q _
          cases q <;> rfl
        | none =>
          simp only [link, Option.isSome_none, Bool.false_or] at known
          exact k.agree known ⟨d, fuel, first⟩
      have same := agreesAll (x.runs _ k.state (.refl _ _)).1 (x.runs w mid agree).1 inputs
      cases p <;> exact same }

/-! ## Statements without a summary -/

/-- Any statement keeps every binding's existence and mutability, and the
size of every row except its own. A callback can rewrite reachable values,
but allocation always goes to the running statement's region. -/
theorem keepsLayout {w : World} {fuel : Nat} {u : LinkedUnit} {s t : State w}
    (ran : Machine.runUnits fuel [u] s = .ok () t) : SameLayout { s with region := u.id+1 } t := by
  obtain ⟨_, _, first, rest⟩ := bind_ok ran
  cases rest
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state first
  let start := { s with region := u.id+1 }
  obtain ⟨r, nz, outside, safe, access⟩ := existsUnusedRegion start u.env.nodes
  have away : Away r (fun _ => False) (fun node => node.addr.region ≠ r) := ⟨fun _ h => h, fun _ _ h => h⟩
  have frames := machineFrames (W := w) (G := fun _ => True) fuel away
    (fun _ h => h.1) (fun _ h => h.1) (fun _ => Ne.symm nz)
  have statement := (frames.execute [] (by simp) (.stmt u.env u.stmt, []) ⟨safe, savedRoots_nil⟩).bind
    fun _ ok => ok.flow_frame
  have kept := (statement.preserves start access ⟨outside, trivial⟩).mapState (P := SameLayout start)
    fun _ h => h.layout
  change Machine.execStmt fuel u.env u.stmt start = .ok _ mid at done
  change (Machine.execStmt fuel u.env u.stmt start).StateOutcome (SameLayout start) at kept
  rw [done] at kept
  exact ⟨kept.rows, kept.bindings⟩

/-- A statement confined to its own row leaves every other row alone. -/
theorem keepsRows {w : World} {s t : State w} {r fuel : Nat} {u : LinkedUnit} (away : r ≠ u.id+1)
    {R : Addr → Prop} (confined : Local (u.id+1) R (Machine.execStmt fuel u.env u.stmt : M w Flow))
    (ran : Machine.runUnits fuel [u] s = .ok () t) : Kept r s t := by
  obtain ⟨_, _, first, rest⟩ := bind_ok ran
  cases rest
  obtain ⟨H, C, rfl⟩ := confined.inRegion_put first
  refine ⟨fun a h => ?_, fun a h => ?_⟩
  · change (s.put (u.id+1) H C).cellAt a = _
    simp [State.cellAt_put, h, away]
  · change (s.put (u.id+1) H C).objAt a = _
    simp [State.objAt_put, h, away]

/-- The rows an opaque statement provably leaves alone: those its call
cannot reach from the exactly known state, or all others when its own
syntax confines it. -/
private def Known.keeps? (k : Known ready pre) (u : LinkedUnit)
    (confined : Option (PLift (∀ w fuel, Local (u.id+1) (fun c => c.region ≠ k.state.cells.size+1)
      (Machine.execStmt fuel u.env u.stmt : M w Flow)))) (r : Nat) :
    Option (PLift (∀ w d fuel (mid t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () mid →
      Machine.runUnits fuel [u] mid = .ok () t → Kept r mid t)) :=
  let byCall := do
    let ⟨link⟩ ← k.linked
    let ⟨kept⟩ ← IsolatedInitializer.check? k.state ⟨r, 0⟩ u
    return ⟨by
      intro w d fuel mid t first last
      cases link w d fuel mid first
      have h := kept w d fuel t last
      exact ⟨h.cells, h.objects⟩⟩
  match confined with
  | some ⟨row⟩ =>
    if away : r ≠ u.id+1 then some ⟨fun w _ fuel _ _ _ last => keepsRows away (row w fuel) last⟩ else byCall
  | none => byCall

/-- Without a summary the probe state does not advance. -/
private def Known.keep (k : Known ready pre) (u : LinkedUnit) : Known ready (pre ++ [u]) :=
  let confined := Thunk.mk fun _ => MachineRegion.localFor? k.state.cells.size u
  { state := k.state
    linked := none
    holds := fun p => k.holds p && match p with
      | .slot a => (k.state.cellAt a).isSome
      | .bindingCount r | .objectCount r => r != u.id+1
      | .binding a | .object a => (k.keeps? u confined.get a.region).isSome
    agrees := by
      rintro w t ⟨d, fuel, ran⟩ p known
      obtain ⟨mid, first, last⟩ := split_last ran
      simp only [Bool.and_eq_true] at known
      have before := k.agrees w mid ⟨d, fuel, first⟩ p known.1
      have layout := keepsLayout last
      refine .trans ?_ before
      cases p with
      | slot a =>
        simp only [Point.view, View.slot.injEq] at before ⊢
        obtain ⟨b, here⟩ := Option.isSome_iff_exists.mp known.2
        rw [here] at before
        obtain ⟨c, there, same⟩ := Option.map_eq_some_iff.mp before
        obtain ⟨v, after⟩ := layout.bindings a c there
        simp only [after, there, Option.map_some]
      | bindingCount r =>
        exact congrArg View.count (layout.rows r (by simpa using known.2)).2
      | objectCount r =>
        exact congrArg View.count (layout.rows r (by simpa using known.2)).1
      | binding a =>
        obtain ⟨⟨kept⟩, _⟩ := Option.isSome_iff_exists.mp known.2
        exact congrArg View.binding ((kept w d fuel mid t first last).cells a rfl)
      | object a =>
        obtain ⟨⟨kept⟩, _⟩ := Option.isSome_iff_exists.mp known.2
        exact congrArg View.object ((kept w d fuel mid t first last).objects a rfl) }

def Known.step (k : Known ready pre) (u : LinkedUnit) : Known ready (pre ++ [u]) :=
  match summary? k.state u with
  | some x =>
    if ok : x.needs.all k.holds = true ∧ x.throws = false then k.advance x ok.1 ok.2 else k.keep u
  | none => k.keep u

def Known.extend {pre : List LinkedUnit} (k : Known ready pre) : (us : List LinkedUnit) → Known ready (pre ++ us)
  | [] => (List.append_nil pre).symm ▸ k
  | u :: us => List.append_assoc pre [u] us ▸ (k.step u).extend us

/-- Compare two lists after a prefix that may have called the host. Every
row that runs needs a summary, so no compared row can consult the host. The
second order reuses each summary from the first whose needs are unchanged. -/
def Known.compare? (k : Known ready pre) (us vs : List LinkedUnit) (reorder : List Row → List Row)
    (same : ∀ rows, rows.map (·.unit) = us → (reorder rows).map (·.unit) = vs) :
    Option (PLift (∀ w (t : State w), Reaches ready pre t → ∀ fuel,
      Machine.runUnits fuel us t = Machine.runUnits fuel vs t)) := do
  let ⟨x, rows, kept⟩ ← trace? k.state us
  let ⟨y, _, _⟩ ← traceRows? k.state (reorder rows)
  let ⟨needs, equal⟩ ← x.same? y
  if held : needs.all k.holds = true then
    return ⟨fun w t reached fuel => (equal w t (k.agree held reached) fuel).trans (by rw [same rows kept])⟩
  else none

end Debundle.Checker.Footprint
end
