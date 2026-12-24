module

public import Checker.Machine.Exchange
public import Checker.Machine.Footprint.Escape
public import Checker.Machine.Footprint.Trace
public import Checker.Machine.Unreached
public import Checker.PromiseDomain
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
for the value it has at that point.

A named host promise says how the host answers a read. It is used only in the
host state in which initialization starts. A summarized statement leaves that
state alone. A write to `Math.min` goes to the host, so it has no summary, and
neither has a call that could perform one. Every promise therefore lapses at
the first statement without a summary, however the write is spelled. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineUnreached

variable {ps : List HostPromise} {ready : State World.probe} {pre : List LinkedUnit}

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

/-! ## Promised answers -/

/-- The answer that a promise gives to a read of `ref`. -/
def promised? (ps : List HostPromise) (ref : HostRef) : Option HostValue := ps.findSome? (·.reads.lookup ref)

private theorem reads_stable {p : HostPromise} {ref : HostRef} {value : HostValue}
    (found : p.reads.lookup ref = some value) {w : World} (h : p.Satisfied w) : w.StableRead ref value := by
  cases p with
  | observations _ facts => exact h.2.1 ref value found
  | intrinsic d =>
    simp only [HostPromise.reads, List.lookup_cons] at found
    split at found
    · rename_i same; cases found; exact (beq_iff_eq.mp same) ▸ h.1
    · split at found
      · contradiction
      · rename_i mutable
        simp only [List.lookup_cons, List.lookup_nil] at found
        split at found
        · rename_i same; cases found; exact (beq_iff_eq.mp same) ▸ h.2 (by simpa using mutable)
        · contradiction
  | importMetaAbsent key | unreplacedBinding name identity =>
    simp only [HostPromise.reads, List.lookup_cons, List.lookup_nil] at found
    split at found
    · rename_i same; cases found; exact (beq_iff_eq.mp same) ▸ h
    · contradiction
  | nativeArrayIteration | objectPrototypeOwnAbsent _ => cases found

theorem promised?_stable {ref : HostRef} {value : HostValue} (found : promised? ps ref = some value) {w : World}
    (hw : HostPromise.Worlds ps w) : w.StableRead ref value := by
  obtain ⟨p, mem, read⟩ := List.exists_of_findSome?_eq_some found
  exact reads_stable read (hw p mem)

@[expose] def Point.asks : Point → Bool
  | .answer .. => true
  | _ => false

private def Point.promised (ps : List HostPromise) : Point → Bool
  | .answer ref value => promised? ps ref == some value
  | _ => true

/-- After every run of the prefix, `regions` enclose the state, so the host
and unknown statements have reached nothing else. The named symbols stand for
values that refer only into these regions. -/
structure Escaped (ps : List HostPromise) (used : Bool) (ready : State World.probe) (pre : List LinkedUnit) where
  regions : Regions
  symbols : Std.HashSet String
  holds : ∀ w, Domain ps used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    Encloses regions t ∧ ∀ rest, ∀ name ∈ symbols, ∀ node ∈ (history ready (pre ++ rest) w d fuel name).nodes, regions.Inside node

structure Known (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) where
  state : State World.probe
  facts : Facts
  /-- Whether a summary of the prefix relied on a promised answer. -/
  used : Bool
  /-- Symbols keep their values while later statements run, so the valuation
  may come from any longer list. -/
  agrees : ∀ w, Domain ps used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    ∀ rest p, facts.holds p = true → p.view t = (p.view state).fill (history ready (pre ++ rest) w d fuel)
  /-- Every reached state is `state` itself, up to the world. This lasts
  until the first statement without a summary. -/
  linked : Option (PLift (∀ w, Domain ps used w → ∀ d fuel (t : State w),
    Machine.runUnits fuel pre (linkState w d ready) = .ok () t → t = linkState w d state))
  /-- Absent if something escaped whose own references are not known. -/
  escaped : Option (Escaped ps used ready pre)

@[expose] def Known.holds (k : Known ps ready pre) : Point → Bool := k.facts.holds

theorem view_link (w : World) (d : Display) (s : State World.probe) (p : Point) :
    p.view (linkState w d s) = p.view s := by cases p <;> rfl

theorem runAll_link (w : World) (d : Display) (es : List Edit) (s : State World.probe) :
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

def Known.start (ps : List HostPromise) (ready : State World.probe) : Known ps ready [] :=
  ⟨ready, ⟨fun p => (p.view ready).closed, {}⟩, false, fun w _ d fuel t ran _ p plain => by
    cases ran
    rw [Facts.holds_base] at plain
    rw [view_link, View.fill_closed plain], some ⟨fun _ _ _ _ _ ran => by cases ran; rfl⟩,
    if own : ready.world.handed = #[] then some ⟨{}, {}, fun w _ d fuel t ran => by
      cases ran
      exact ⟨⟨by simp [linkState, own], by simp, fun _ _ mem => by simp [Regions.Inside] at mem⟩, by simp⟩⟩
    else none⟩

/-- The state is known exactly, or at least at these points. An answer counts
only where the state is known exactly, so the host is still in its first state.
The proofs do not need this limit: a promise covers every host state. It keeps
the checker from relying on a promise that the program may have broken.
`FootprintTest` protects it. -/
def Known.covers (k : Known ps ready pre) (needs : List Point) : Bool :=
  if k.linked.isSome then needs.all (·.promised ps) else needs.all fun p => !p.asks && k.holds p

theorem Known.covers_nil (k : Known ps ready pre) : k.covers [] = true := by simp [covers]

theorem Known.covers_append (k : Known ps ready pre) (as bs : List Point) :
    k.covers (as ++ bs) = (k.covers as && k.covers bs) := by
  unfold covers; split <;> exact List.all_append

/-- The answers to assume at this point, under the same limit as `covers`. -/
def Known.answers (k : Known ps ready pre) : Answers := if k.linked.isSome then promised? ps else fun _ => none

/-- Whether results that rely on `needs` depend on the promises. -/
@[expose] def Known.uses (k : Known ps ready pre) (needs : List Point) : Bool := k.used || needs.any (·.asks)

private theorem Known.before (k : Known ps ready pre) {needs : List Point} {w : World} (hw : Domain ps (k.uses needs) w) :
    Domain ps k.used w := fun h => hw (by simp [uses, h])

private theorem Known.answered_linked (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true)
    (link : k.linked.isSome = true) {w : World} (hw : Domain ps (k.uses needs) w) (d : Display) :
    Answered needs (linkState w d k.state) := fun ref value mem => by
  simp only [covers, link, ↓reduceIte] at held
  have found := List.all_eq_true.mp held _ mem
  exact promised?_stable (by simpa [Point.promised] using found)
    (hw (by simp only [uses, Bool.or_eq_true, List.any_eq_true]; exact .inr ⟨_, mem, rfl⟩)) _

/-- A point that the prefix establishes. -/
private def Known.settled (k : Known ps ready pre) (p : Point) : Bool := k.linked.isSome || k.holds p

/-- The values of the symbols in one run. Until the first unknown statement
there are none. -/
private theorem Known.view (k : Known ps ready pre) {w : World} (hw : Domain ps k.used w)
    {d : Display} {fuel : Nat} {t : State w} (ran : Machine.runUnits fuel pre (linkState w d ready) = .ok () t) :
    ∃ σ, (∀ p, k.settled p = true → p.view t = (p.view k.state).fill σ) ∧
      ∀ name, ∀ node ∈ (σ name).nodes, node ∈ (history ready (pre ++ []) w d fuel name).nodes := by
  cases link : k.linked with
  | some h => exact ⟨Val.host, fun p _ => by rw [h.down w hw d fuel t ran, view_link, View.fill_same],
      fun _ _ mem => by simp [Val.nodes] at mem⟩
  | none => exact ⟨_, fun p known => k.agrees w hw d fuel t ran [] p (by simpa [settled, link, holds] using known), fun _ _ => id⟩

/-- Let more regions escape. -/
private def Known.escape? (k : Known ps ready pre) (roots : List Nat) : Option (Escaped ps k.used ready pre) := do
  let e ← k.escaped
  let added := reach k.state e.regions roots []
  if ok : joins k.state k.settled e.symbols e.regions added [] = true then
    return ⟨e.regions.insertMany added, e.symbols, fun w hw d fuel t ran => by
      obtain ⟨σ, view, values⟩ := k.view hw ran
      have ⟨old, names⟩ := e.holds w hw d fuel t ran
      exact ⟨Encloses.join ok view (fun name mem node there => names [] name mem node (values name node there))
          old.handed fun src dst inside _ edge => old.closed src dst inside edge,
        fun rest name mem node there => Std.HashSet.mem_insertMany_list.mpr (.inl (names rest name mem node there))⟩⟩
  else none

private theorem Known.covers_open (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true)
    (link : k.linked = none) : needs.all k.holds = true ∧ ∀ {w : World} (t : State w), Answered needs t := by
  simp only [covers, link, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, List.all_eq_true, Bool.and_eq_true] at held
  exact ⟨List.all_eq_true.mpr fun p mem => (held p mem).2, fun t ref value mem => by
    have := (held _ mem).1
    simp [Point.asks] at this⟩

theorem Known.agree (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true) {w : World}
    (hw : Domain ps (k.uses needs) w) {d : Display} {fuel : Nat} {t : State w}
    (ran : Machine.runUnits fuel pre (linkState w d ready) = .ok () t) :
    ∃ σ, Agree σ needs k.state t ∧ Answered needs t := by
  cases link : k.linked with
  | some h =>
    have reached := h.down w (k.before hw) d fuel t ran
    refine ⟨Val.host, fun p _ => ?_, ?_⟩
    · rw [reached, view_link, View.fill_same]
    · rw [reached]; exact k.answered_linked held (by simp [link]) hw d
  | none =>
    have ⟨known, host⟩ := k.covers_open held link
    exact ⟨_, fun p mem => k.agrees w (k.before hw) d fuel t ran [] p (List.all_eq_true.mp known p mem), host t⟩

private theorem Summary.after {s : State World.probe} {u : LinkedUnit} (x : Summary s u) (completes : x.throws = false)
    {w : World} {σ : Valuation} {fuel : Nat} {mid t : State w} (agree : Agree σ x.needs s mid)
    (host : Answered x.needs mid) (ran : Machine.runUnits fuel [u] mid = .ok () t) : t = { runAll (fillAll σ x.edits) mid with region := 0 } := by
  rw [x.runUnits completes agree host] at ran
  split at ran
  · contradiction
  · cases ran; rfl

private theorem view_region {w : World} (t : State w) (r : Nat) (p : Point) : p.view { t with region := r } = p.view t := by
  cases p <;> rfl

/-- A summarized statement: a point it writes is known once the edit's own
inputs are. -/
private def Known.follow (k : Known ps ready pre) {u : LinkedUnit} (x : Summary k.state u)
    (held : k.covers x.needs = true) (completes : x.throws = false) :
    { n : Known ps ready (pre ++ [u]) // n.used = k.uses x.needs } :=
  let next := { runAll x.edits k.state with region := 0 }
  match link : k.linked with
  | some ⟨same⟩ =>
    have reached w (hw : Domain ps (k.uses x.needs) w) d fuel (t : State w) (ran : Machine.runUnits fuel (pre ++ [u]) (linkState w d ready) = .ok () t) :
        t = linkState w d next := by
      obtain ⟨mid, first, last⟩ := split_last ran
      have agree : Agree Val.host x.needs k.state mid := fun p _ => by
        rw [same w (k.before hw) d fuel mid first, view_link, View.fill_same]
      have host : Answered x.needs mid := by
        rw [same w (k.before hw) d fuel mid first]; exact k.answered_linked held (by simp [link]) hw d
      rw [x.after completes agree host last, fillAll_same, same w (k.before hw) d fuel mid first, runAll_link]
      rfl
    ⟨{
      state := next
      facts := ⟨fun p => (p.view next).closed, {}⟩
      used := k.uses x.needs
      linked := some ⟨reached⟩
      escaped := none
      agrees := fun w hw d fuel t ran _ p plain => by
        rw [Facts.holds_base] at plain
        rw [reached w hw d fuel t ran, view_link, View.fill_closed plain] }, rfl⟩
  | none =>
    ⟨{
      state := next
      facts := k.facts.decide (merge [] (writesAll x.edits)) fun p => (beforeAll x.edits p).all k.holds
      used := k.uses x.needs
      linked := none
      escaped := none
      agrees := fun w hw d fuel t ran rest p known => by
        obtain ⟨mid, first, last⟩ := split_last ran
        have ⟨held, host⟩ := k.covers_open held link
        have agree {ps : List Point} (h : ps.all k.holds = true) :
            Agree (history ready (pre ++ [u] ++ rest) w d fuel) ps k.state mid := fun p mem => by
          rw [List.append_assoc]
          exact k.agrees w (k.before hw) d fuel mid first _ p (List.all_eq_true.mp h p mem)
        rw [x.after completes (agree held) (host mid) last, view_region, view_region]
        have fits := (x.runs w _ mid (agree held)).1
        rw [Facts.holds_decide] at known
        split at known
        · exact agreesAll x.fits fits (agree known)
        · rename_i away
          have away : p ∉ writesAll x.edits := fun mem => away (mem_merge.mpr (.inr mem))
          have kept : p.view next = p.view k.state := (view_region _ _ _).trans (frameAll x.fits away)
          rw [frameAll fits (by rwa [writesAll_fill]), kept]
          exact agree (ps := [p]) (by simpa [holds] using known) p (by simp) }, rfl⟩

/-- References that the statement stored in escaped regions let more regions escape. -/
private def Known.advance (k : Known ps ready pre) {u : LinkedUnit} (x : Summary k.state u)
    (held : k.covers x.needs = true) (completes : x.throws = false) : Known ps ready (pre ++ [u]) :=
  let ⟨after, uses⟩ := k.follow x held completes
  { after with escaped := do
      let e ← k.escaped
      let written := merge [] (writesAll x.edits)
      let added := reach after.state e.regions [] written
      if ok : joins after.state after.settled e.symbols e.regions added written = true then
        return ⟨e.regions.insertMany added, e.symbols, fun w hw d fuel t ran => by
          obtain ⟨σ, view, values⟩ := after.view hw ran
          rw [uses] at hw
          obtain ⟨mid, first, last⟩ := split_last ran
          have ⟨old, names⟩ := e.holds w (k.before hw) d fuel mid first
          obtain ⟨τ, agree, host⟩ := k.agree held hw first
          have fits := (x.runs w _ mid agree).1
          have done := x.after completes agree host last
          refine ⟨Encloses.join ok view
            (fun name mem node there => names ([u] ++ []) name mem node (by rw [← List.append_assoc]; exact values name node there))
            (by rw [done]; simpa only [runAll_world] using old.handed) fun src dst inside away edge => ?_,
            fun rest name mem node there => Std.HashSet.mem_insertMany_list.mpr
              (.inl (names ([u] ++ rest) name mem node (by rwa [← List.append_assoc])))⟩
          refine old.closed src dst inside (edge_of_view ?_ edge)
          rw [done, view_region]
          exact frameAll fits (by rw [writesAll_fill]; exact fun mem => away (mem_merge.mpr (.inr mem)))⟩
      else none }

/-- Give the binding at `a` a symbol for the value it holds here. Its linked
slot shows that it is initialized. -/
private def Known.name? (k : Known ps ready pre) (a : Addr) : Option (Known ps ready pre) :=
  match here : k.state.cellAt a with
  | some ⟨_, true⟩ =>
    if ok : writableAt ready a = true ∧ symbolOf? (symbolName pre.length a) = some (pre.length, a) then
      some {
        state := k.state.assign a (.host (symbolName pre.length a))
        facts := k.facts.decide [.binding a] fun _ => true
        used := k.used
        linked := none
        agrees := fun w hw d fuel t ran rest p known => by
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
            exact (k.agrees w hw d fuel t ran rest p held).trans (congrArg _ kept.symm)
        escaped := k.escaped.map fun e =>
          if inside : a.region ∈ e.regions then
            ⟨e.regions, e.symbols.insert (symbolName pre.length a), fun w hw d fuel t ran => by
              have ⟨old, names⟩ := e.holds w hw d fuel t ran
              refine ⟨old, fun rest name mem node there => ?_⟩
              rcases Std.HashSet.mem_insert.mp mem with same | mem
              · cases beq_iff_eq.mp same
                obtain ⟨v, live⟩ := Machine.runUnits_preservesWritable ran
                  (writable_of_writableAt (s := linkState w d ready) ok.1)
                simp only [history, ok.2, List.take_left', ran, live, Option.bind_some, Option.getD_some] at there
                exact old.closed (.cell a) node inside (.cell live (by simpa [Binding.nodes] using there))
              · exact names rest name mem node there⟩
          else e }
    else none
  | _ => none

/-- Cover the listed points, with symbols where only a binding's value is lost. -/
def Known.cover? (k : Known ps ready pre) : List Point → Option (Known ps ready pre)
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

/-- An unknown statement can reach the regions that already escaped, its own
region, and what it captures. Its callbacks reach no more. -/
private def Known.escapes? (k : Known ps ready pre) (u : LinkedUnit) :
    Option { e : Escaped ps k.used ready pre // Covers (· ∈ e.regions) u } := do
  let captures := (u.env.capture u.stmt.free).nodes
  let e ← k.escape? (0 :: (u.id+1) :: captures.map (·.addr.region))
  if ok : (e.regions.contains 0 ∧ e.regions.contains (u.id+1)) ∧
      captures.all (fun node => e.regions.contains node.addr.region) = true ∧ MachineScope.supported u.stmt = true then
    return ⟨e, ok.1.1, ok.1.2, fun node mem => List.all_eq_true.mp ok.2.1 node mem, ok.2.2⟩
  else none

/-- Whether the statement provably leaves a region alone: the region did not
escape, or the syntax of the statement confines it to its own region. -/
private def Known.keeps? (k : Known ps ready pre) (u : LinkedUnit)
    (escaped : Option { e : Escaped ps k.used ready pre // Covers (· ∈ e.regions) u })
    (confined : Thunk (Option (PLift (∀ w fuel, Local (u.id+1) (fun c => c.region ≠ k.state.cells.size+1)
      (Machine.execStmt fuel u.env u.stmt : M w Flow))))) (r : Nat) :
    Option (PLift (∀ w, Domain ps k.used w → ∀ d fuel (mid t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () mid →
      Machine.runUnits fuel [u] mid = .ok () t → Kept r mid t)) :=
  let byForm := do
    let ⟨row⟩ ← confined.get
    if away : r ≠ u.id+1 then return ⟨fun w _ _ fuel _ _ _ last => keepsRows away (row w fuel) last⟩ else none
  match escaped with
  | some ⟨e, covers⟩ =>
    if hidden : r ∈ e.regions then byForm
    else some ⟨fun w hw d fuel mid _ first last => (covers.kept (e.holds w hw d fuel mid first).1 last hidden).1⟩
  | none => byForm

/-- Without a summary the probe state does not advance. -/
private def Known.havoc (k : Known ps ready pre) (u : LinkedUnit) : Known ps ready (pre ++ [u]) :=
  let confined := Thunk.mk fun _ => MachineRegion.localFor? k.state.cells.size u
  let escaped := k.escapes? u
  { state := k.state
    used := k.used
    linked := none
    facts := {
      base := fun p => k.holds p && match p with
        | .slot a => (k.state.cellAt a).isSome
        | .bindingCount r | .objectCount r => r != u.id+1
        | .answer .. => false
        | .binding a | .object a => (k.keeps? u escaped confined a.region).isSome }
    agrees := by
      intro w hw d fuel t ran rest p known
      obtain ⟨mid, first, last⟩ := split_last ran
      rw [Facts.holds_base, Bool.and_eq_true] at known
      have before := k.agrees w hw d fuel mid first ([u] ++ rest) p known.1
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
        exact congrArg View.binding ((kept w hw d fuel mid t first last).cells a rfl)
      | answer => simp at known
      | object a =>
        obtain ⟨⟨kept⟩, _⟩ := Option.isSome_iff_exists.mp known.2
        exact congrArg View.object ((kept w hw d fuel mid t first last).objects a rfl)
    escaped := escaped.map fun ⟨e, covers⟩ => ⟨e.regions, e.symbols, fun w hw d fuel t ran => by
      obtain ⟨mid, first, last⟩ := split_last ran
      have ⟨old, names⟩ := e.holds w hw d fuel mid first
      obtain ⟨r, hidden⟩ := e.regions.exists_outside
      exact ⟨(covers.kept old last hidden).2, fun rest name mem node there =>
        names ([u] ++ rest) name mem node (by rwa [← List.append_assoc])⟩⟩ }

/-- Advance over a statement with a summary. A symbol replaces a stale value,
which the statement can then no longer inspect, so its needs stay the same
and one more attempt is enough. -/
private def Known.advance? (k : Known ps ready pre) (u : LinkedUnit) : Option (Known ps ready (pre ++ [u])) := do
  let x ← summary? k.answers k.state u
  if ok : k.covers x.needs = true ∧ x.throws = false then return k.advance x ok.1 ok.2
  else
    let k ← k.cover? x.needs
    let x ← summary? k.answers k.state u
    if ok : k.covers x.needs = true ∧ x.throws = false then return k.advance x ok.1 ok.2 else none

def Known.step (k : Known ps ready pre) (u : LinkedUnit) : Known ps ready (pre ++ [u]) :=
  (k.advance? u).getD (k.havoc u)

def Known.extend {pre : List LinkedUnit} (k : Known ps ready pre) : (us : List LinkedUnit) → Known ps ready (pre ++ us)
  | [] => (List.append_nil pre).symm ▸ k
  | u :: us => List.append_assoc pre [u] us ▸ (k.step u).extend us

/-- The second order reuses each summary from the first whose needs are unchanged. -/
private def sameOrders? (answers : Answers) (s : State World.probe) (us vs : List LinkedUnit) (reorder : List Row → List Row)
    (same : ∀ rows, rows.map (·.unit) = us → (reorder rows).map (·.unit) = vs) : Option (Same s us vs) := do
  let ⟨x, rows, kept⟩ ← trace? answers s us
  let ⟨y, _, _⟩ ← traceRows? answers s (reorder rows)
  return same rows kept ▸ (← x.same? y)

private theorem Known.equal (k : Known ps ready pre) {us vs : List LinkedUnit} (x : Same k.state us vs)
    (held : k.covers x.needs = true) (w : World) (hw : Domain ps (k.uses x.needs) w) (t : State w) (reached : Reaches ready pre t) (fuel : Nat) :
    Machine.runUnits fuel us t = Machine.runUnits fuel vs t := by
  obtain ⟨d, fuel', ran⟩ := reached
  obtain ⟨σ, agree, host⟩ := k.agree held hw ran
  exact x.equal w σ t agree host fuel

/-- Compare two lists after a prefix that may have called the host. Every row
that runs needs a summary, so a compared row consults the host only through a
promised read. The flag records whether the result relies on a promise. -/
def Known.compare? (k : Known ps ready pre) (us vs : List LinkedUnit) (reorder : List Row → List Row)
    (same : ∀ rows, rows.map (·.unit) = us → (reorder rows).map (·.unit) = vs) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ t : State w, Reaches ready pre t → ∀ fuel,
      Machine.runUnits fuel us t = Machine.runUnits fuel vs t)) := do
  let x ← sameOrders? k.answers k.state us vs reorder same
  if held : k.covers x.needs = true then return ⟨k.uses x.needs, ⟨k.equal x held⟩⟩
  else
    let k ← k.cover? x.needs
    let x ← sameOrders? k.answers k.state us vs reorder same
    if held : k.covers x.needs = true then return ⟨k.uses x.needs, ⟨k.equal x held⟩⟩ else none

end Debundle.Checker.Footprint
end
