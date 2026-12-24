module

public import Checker.IsolatedInitializer
public import Checker.Machine.Exchange
public import Checker.Machine.Footprint.Trace
public import Std.Data.HashMap
import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

/-! What a linked prefix establishes about the state it reaches.

A summarized statement advances one probe state by its edits. Any other
statement may call the host, so its probe execution proves nothing about
other worlds. The probe state then stays as it was, and only points proved
to survive an arbitrary execution remain known.

A linked binding that starts out initialized and mutable stays so, although
its value can be lost. A later statement that needs the binding gets a symbol
for the value it has at that point. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine IsolatedInitializer

variable {ready : State World.probe} {pre : List LinkedUnit}

/-- Successful states of the actual prefix, at any world, display and fuel. -/
@[expose] def Reaches (ready : State World.probe) (pre : List LinkedUnit) {w : World} (t : State w) : Prop :=
  ∃ d fuel, Machine.runUnits fuel pre (linkState w d ready) = .ok () t

/-- The value each symbol has in one run of `us`: what its binding holds after
the number of statements it names. -/
@[expose] def history (ready : State World.probe) (us : List LinkedUnit) (w : World) (d : Display) (fuel : Nat) :
    Valuation := fun name =>
  match symbolOf? name with
  | none => .host name
  | some (step, a) =>
    match Machine.runUnits fuel (us.take step) (linkState w d ready) with
    | .ok () t => ((t.cellAt a).bind (·.value)).getD .undef
    | _ => .undef

/-- The points whose probe view is known. The table decides each point written
since `base`, so a query does not walk the statements in between. -/
structure Facts where
  base : Point → Bool
  decided : Std.HashMap Point Bool := {}

@[expose] def Facts.holds (f : Facts) (p : Point) : Bool := f.decided[p]?.getD (f.base p)

@[expose] def Facts.decide (f : Facts) (ps : List Point) (known : Point → Bool) : Facts :=
  { f with decided := ps.foldl (fun table p => table.insert p (known p)) f.decided }

theorem Facts.holds_base (g : Point → Bool) (p : Point) : (Facts.mk g {}).holds p = g p := by
  simp [holds]

theorem Facts.holds_decide (f : Facts) (ps : List Point) (known : Point → Bool) (p : Point) :
    (f.decide ps known).holds p = if p ∈ ps then known p else f.holds p := by
  obtain ⟨base, table⟩ := f
  simp only [holds, decide]
  induction ps generalizing table with
  | nil => simp
  | cons q ps ih =>
    rw [List.foldl_cons, ih, Std.HashMap.getElem?_insert]
    by_cases later : p ∈ ps
    · simp [later]
    · by_cases same : q = p
      · subst same; simp
      · simp [later, same, Ne.symm same]

structure Known (ready : State World.probe) (pre : List LinkedUnit) where
  state : State World.probe
  facts : Facts
  /-- Symbols keep their values while later statements run, so the valuation
  may come from any longer list. -/
  agrees : ∀ w d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    ∀ rest p, facts.holds p = true → p.view t = (p.view state).fill (history ready (pre ++ rest) w d fuel)
  /-- Every reached state is `state` itself, up to the world. This lasts
  until the first statement without a summary. -/
  linked : Option (PLift (∀ w d fuel (t : State w),
    Machine.runUnits fuel pre (linkState w d ready) = .ok () t → t = linkState w d state))

@[expose] def Known.holds (k : Known ready pre) : Point → Bool := k.facts.holds

private theorem view_link (w : World) (d : Display) (s : State World.probe) (p : Point) :
    p.view (linkState w d s) = p.view s := by cases p <;> rfl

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
  ⟨ready, ⟨fun p => (p.view ready).closed, {}⟩, fun w d fuel t ran _ p plain => by
    cases ran
    rw [Facts.holds_base] at plain
    rw [view_link, View.fill_closed plain], some ⟨fun _ _ _ _ ran => by cases ran; rfl⟩⟩

/-- The state is known exactly, or at least at these points. -/
@[expose] def Known.covers (k : Known ready pre) (ps : List Point) : Bool := k.linked.isSome || ps.all k.holds

private theorem Known.agree (k : Known ready pre) {ps : List Point} (held : k.covers ps = true) {w : World}
    {d : Display} {fuel : Nat} {t : State w} (ran : Machine.runUnits fuel pre (linkState w d ready) = .ok () t) :
    ∃ σ, Agree σ ps k.state t := by
  cases link : k.linked with
  | some h =>
    refine ⟨Val.host, fun p _ => ?_⟩
    rw [h.down w d fuel t ran, view_link, View.fill_same]
  | none =>
    simp only [covers, link, Option.isSome_none, Bool.false_or] at held
    exact ⟨_, fun p mem => k.agrees w d fuel t ran [] p (List.all_eq_true.mp held p mem)⟩

private theorem Summary.after {s : State World.probe} {u : LinkedUnit} (x : Summary s u) (completes : x.throws = false)
    {w : World} {σ : Valuation} {fuel : Nat} {mid t : State w} (agree : Agree σ x.needs s mid)
    (ran : Machine.runUnits fuel [u] mid = .ok () t) : t = { runAll (fillAll σ x.edits) mid with region := 0 } := by
  rw [x.runUnits completes agree] at ran
  split at ran
  · contradiction
  · cases ran; rfl

private theorem view_region {w : World} (t : State w) (r : Nat) (p : Point) : p.view { t with region := r } = p.view t := by
  cases p <;> rfl

/-- A summarized statement: a point it writes is known once the edit's own
inputs are. -/
private def Known.advance (k : Known ready pre) {u : LinkedUnit} (x : Summary k.state u)
    (held : k.covers x.needs = true) (completes : x.throws = false) : Known ready (pre ++ [u]) :=
  let next := { runAll x.edits k.state with region := 0 }
  match link : k.linked with
  | some ⟨same⟩ =>
    have reached w d fuel (t : State w) (ran : Machine.runUnits fuel (pre ++ [u]) (linkState w d ready) = .ok () t) :
        t = linkState w d next := by
      obtain ⟨mid, first, last⟩ := split_last ran
      have agree : Agree Val.host x.needs k.state mid := fun p _ => by
        rw [same w d fuel mid first, view_link, View.fill_same]
      rw [x.after completes agree last, fillAll_same, same w d fuel mid first, runAll_link]
      rfl
    { state := next
      facts := ⟨fun p => (p.view next).closed, {}⟩
      linked := some ⟨reached⟩
      agrees := fun w d fuel t ran _ p plain => by
        rw [Facts.holds_base] at plain
        rw [reached w d fuel t ran, view_link, View.fill_closed plain] }
  | none =>
    { state := next
      facts := k.facts.decide (merge [] (writesAll x.edits)) fun p => (beforeAll x.edits p).all k.holds
      linked := none
      agrees := fun w d fuel t ran rest p known => by
        obtain ⟨mid, first, last⟩ := split_last ran
        simp only [covers, link, Option.isSome_none, Bool.false_or] at held
        have agree {ps : List Point} (h : ps.all k.holds = true) :
            Agree (history ready (pre ++ [u] ++ rest) w d fuel) ps k.state mid := fun p mem => by
          rw [List.append_assoc]
          exact k.agrees w d fuel mid first _ p (List.all_eq_true.mp h p mem)
        rw [x.after completes (agree held) last, view_region, view_region]
        have fits := (x.runs w _ mid (agree held)).1
        rw [Facts.holds_decide] at known
        split at known
        · exact agreesAll x.fits fits (agree known)
        · rename_i away
          have away : p ∉ writesAll x.edits := fun mem => away (mem_merge.mpr (.inr mem))
          have kept : p.view next = p.view k.state := (view_region _ _ _).trans (frameAll x.fits away)
          rw [frameAll fits (by rwa [writesAll_fill]), kept]
          exact agree (ps := [p]) (by simpa [holds] using known) p (by simp) }

/-- Give the binding at `a` a symbol for the value it holds here. Its linked
slot shows that it is initialized. -/
private def Known.name? (k : Known ready pre) (a : Addr) : Option (Known ready pre) :=
  match here : k.state.cellAt a with
  | some ⟨_, true⟩ =>
    if ok : writableAt ready a = true ∧ symbolOf? (symbolName pre.length a) = some (pre.length, a) then
      some {
        state := k.state.assign a (.host (symbolName pre.length a))
        facts := k.facts.decide [.binding a] fun _ => true
        linked := none
        agrees := fun w d fuel t ran rest p known => by
          by_cases at_a : p = .binding a
          · subst at_a
            obtain ⟨v, live⟩ := Machine.runUnits_preservesWritable ran
              (writable_of_writableAt (s := linkState w d ready) ok.1)
            have value : history ready (pre ++ rest) w d fuel (symbolName pre.length a) = v := by
              simp only [history, ok.2, List.take_left', ran, live, Option.bind_some, Option.getD_some]
            simp only [Point.view, State.cellAt_assign_self, here, live, View.fill, Option.map_some]
            simp only [fill, Option.map_some, fillVal, ok.2, Option.isSome_some, ↓reduceIte, value]
          · have held : k.facts.holds p = true := by simpa [Facts.holds_decide, at_a] using known
            have kept := Edit.frame (e := .assign a (.host (symbolName pre.length a))) (t := k.state) trivial
              (p := p) (by simpa [Edit.writes] using at_a)
            exact (k.agrees w d fuel t ran rest p held).trans (congrArg _ kept.symm) }
    else none
  | _ => none

/-- Cover the listed points, with symbols where only a binding's value is lost. -/
private def Known.cover? (k : Known ready pre) : List Point → Option (Known ready pre)
  | [] => some k
  | p :: ps =>
    if k.covers [p] then k.cover? ps
    else match p with
      | .binding a => do (← k.name? a).cover? ps
      | _ => none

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
    facts := {
      base := fun p => k.holds p && match p with
        | .slot a => (k.state.cellAt a).isSome
        | .bindingCount r | .objectCount r => r != u.id+1
        | .binding a | .object a => (k.keeps? u confined.get a.region).isSome }
    agrees := by
      intro w d fuel t ran rest p known
      obtain ⟨mid, first, last⟩ := split_last ran
      rw [Facts.holds_base, Bool.and_eq_true] at known
      have before := k.agrees w d fuel mid first ([u] ++ rest) p known.1
      rw [← List.append_assoc] at before
      have layout := keepsLayout last
      refine .trans ?_ before
      cases p with
      | slot a =>
        simp only [Point.view, View.fill, View.slot.injEq] at before ⊢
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

/-- Advance over a statement with a summary. A symbol replaces a stale value,
which the statement can then no longer inspect, so its needs stay the same
and one more attempt is enough. -/
private def Known.advance? (k : Known ready pre) (u : LinkedUnit) : Option (Known ready (pre ++ [u])) := do
  let x ← summary? k.state u
  if ok : k.covers x.needs = true ∧ x.throws = false then return k.advance x ok.1 ok.2
  else
    let k ← k.cover? x.needs
    let x ← summary? k.state u
    if ok : k.covers x.needs = true ∧ x.throws = false then return k.advance x ok.1 ok.2 else none

def Known.step (k : Known ready pre) (u : LinkedUnit) : Known ready (pre ++ [u]) :=
  (k.advance? u).getD (k.keep u)

def Known.extend {pre : List LinkedUnit} (k : Known ready pre) : (us : List LinkedUnit) → Known ready (pre ++ us)
  | [] => (List.append_nil pre).symm ▸ k
  | u :: us => List.append_assoc pre [u] us ▸ (k.step u).extend us

/-- The second order reuses each summary from the first whose needs are unchanged. -/
private def sameOrders? (s : State World.probe) (us vs : List LinkedUnit) (reorder : List Row → List Row)
    (same : ∀ rows, rows.map (·.unit) = us → (reorder rows).map (·.unit) = vs) : Option (Same s us vs) := do
  let ⟨x, rows, kept⟩ ← trace? s us
  let ⟨y, _, _⟩ ← traceRows? s (reorder rows)
  return same rows kept ▸ (← x.same? y)

private theorem Known.equal (k : Known ready pre) {us vs : List LinkedUnit} (x : Same k.state us vs)
    (held : k.covers x.needs = true) (w : World) (t : State w) (reached : Reaches ready pre t) (fuel : Nat) :
    Machine.runUnits fuel us t = Machine.runUnits fuel vs t := by
  obtain ⟨d, fuel', ran⟩ := reached
  obtain ⟨σ, agree⟩ := k.agree held ran
  exact x.equal w σ t agree fuel

/-- Compare two lists after a prefix that may have called the host. Every row
that runs needs a summary, so no compared row can consult the host. -/
def Known.compare? (k : Known ready pre) (us vs : List LinkedUnit) (reorder : List Row → List Row)
    (same : ∀ rows, rows.map (·.unit) = us → (reorder rows).map (·.unit) = vs) :
    Option (PLift (∀ w (t : State w), Reaches ready pre t → ∀ fuel,
      Machine.runUnits fuel us t = Machine.runUnits fuel vs t)) := do
  let x ← sameOrders? k.state us vs reorder same
  if held : k.covers x.needs = true then return ⟨k.equal x held⟩
  else
    let k ← k.cover? x.needs
    let x ← sameOrders? k.state us vs reorder same
    if held : k.covers x.needs = true then return ⟨k.equal x held⟩ else none

end Debundle.Checker.Footprint
end
