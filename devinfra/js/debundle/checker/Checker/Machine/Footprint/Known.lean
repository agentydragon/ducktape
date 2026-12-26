module

public import Checker.Machine.Footprint.Trace
public import Checker.Machine.Footprint.Visible
public import Checker.Machine.Region
public import Checker.PromiseDomain
public import Std.Data.HashMap
import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

/-! What a linked prefix establishes about the state it reaches.

A summarized statement advances one probe state by its edits. Any other
statement may call the host, so its probe execution proves nothing about
other worlds. The probe state then stays as it was, and only points proved
to survive an arbitrary execution remain known. These include every region
that no opaque statement so far could reach ([Visible](Visible.lean)).

A linked binding that starts out initialized and mutable stays so, although
its value can be lost. A later statement that needs the binding gets a symbol
for the value it has at that point.

A named host promise says how the host answers a read. It is used only in the
host state in which initialization starts. A summarized statement leaves that
state alone. A write to `Math.min` goes to the host, so it has no summary, and
neither has a call that could perform one. Every promise therefore lapses at
the first statement without a summary, however the write is spelled. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine IsolatedInitializer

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

/-- Every point is known. These two scans see the table alone: written over a `Known`, their compiled loops
would take its list of statements too, and every caller would have to build it. -/
@[reducible] def Facts.all (f : Facts) (ps : List Point) : Bool := ps.all f.holds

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
  | importMetaAbsent key | importMetaAbsoluteRequire | unreplacedBinding name identity =>
    simp only [HostPromise.reads, List.lookup_cons, List.lookup_nil] at found
    split at found
    · rename_i same; cases found; exact (beq_iff_eq.mp same) ▸ h
    · contradiction

theorem promised?_stable {ref : HostRef} {value : HostValue} (found : promised? ps ref = some value) {w : World}
    (hw : HostPromise.Worlds ps w) : w.StableRead ref value := by
  obtain ⟨p, mem, read⟩ := List.exists_of_findSome?_eq_some found
  exact reads_stable read (hw p mem)

/-- The type that the promises give to a host value. -/
private def promisedType? (ps : List HostPromise) : HostValue → Option TypeofTag
  | .undef => some .undefined
  | .number _ => some .number
  | .identity id => (intrinsicType? id).orElse fun _ => ps.findSome? fun
    | .observations _ facts => facts.typeofIdentities.lookup id
    | _ => none

/-- The answer that the promises give to `typeof name`: the type of the global they describe, or `"undefined"` if they
say that there is none. -/
def promisedTypeof? (ps : List HostPromise) (name : String) : Option TypeofTag :=
  match promised? ps (.binding name) with
  | some value => promisedType? ps value
  | none => if ps.any (fun | .observations _ facts => facts.absent name | _ => false) then some .undefined else none

private theorem promisedType?_eq {value : HostValue} {tag : TypeofTag} (found : promisedType? ps value = some tag)
    {w : World} (hw : HostPromise.Worlds ps w) : value.typeof? w.hostTypeof = some tag.text := by
  cases value with
  | undef | number => cases found; rfl
  | identity id =>
    simp only [promisedType?] at found
    simp only [HostValue.typeof?]
    cases native : intrinsicType? id with
    | some t => rw [native] at found; cases found; rfl
    | none =>
      rw [native] at found
      obtain ⟨p, mem, row⟩ := List.exists_of_findSome?_eq_some found
      cases p with
      | observations _ facts => exact (hw _ mem).2.2.1 id tag row
      | _ => cases row

theorem promisedTypeof?_holds {name : String} {tag : TypeofTag} (found : promisedTypeof? ps name = some tag)
    {w : World} (hw : HostPromise.Worlds ps w) (state : w.σ) : (HostFact.typeof name tag).Holds w state := by
  unfold promisedTypeof? at found
  split at found
  · rename_i value bound
    simp [HostFact.Holds, World.observeBindingType, promised?_stable bound hw state, promisedType?_eq found hw]
  · split at found
    · rename_i gone
      cases found
      obtain ⟨p, mem, gone⟩ := List.any_eq_true.mp gone
      cases p with
      | observations _ facts =>
        have typed := gone
        simp only [HostPremises.absent, Bool.and_eq_true, beq_iff_eq] at typed
        simp [HostFact.Holds, World.observeBindingType, (hw _ mem).2.2.2 name gone state,
          (hw _ mem).1 name _ typed.1 state]
      | _ => simp at gone
    · cases found

/-- Whether the promises establish `fact`. -/
def promisedFact (ps : List HostPromise) : HostFact → Bool
  | .read ref value => promised? ps ref == some value
  | .typeof name tag => promisedTypeof? ps name == some tag

theorem promisedFact_holds {fact : HostFact} (found : promisedFact ps fact = true) {w : World}
    (hw : HostPromise.Worlds ps w) (state : w.σ) : fact.Holds w state := by
  cases fact with
  | read ref value => exact promised?_stable (by simpa [promisedFact] using found) hw state
  | typeof name tag => exact promisedTypeof?_holds (by simpa [promisedFact] using found) hw state

def promisedAnswers (ps : List HostPromise) : Answers := ⟨promised? ps, promisedTypeof? ps⟩

@[expose] def Point.asks : Point → Bool
  | .answer .. => true
  | _ => false

private def Point.promised (ps : List HostPromise) : Point → Bool
  | .answer fact => promisedFact ps fact
  | _ => true

/-- The regions that opaque statements of the prefix may have reached, and the
symbols whose values lie among them. Every other region is known. -/
structure Frontier (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) (used : Bool)
    (facts : Facts) where
  visible : Std.TreeSet Nat
  names : Std.HashSet String
  exact : ∀ p r, p.region? = some r → r ∉ visible → facts.holds p = true
  closed : ∀ w, Domain ps used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    Closed visible t
  known : ∀ w, Domain ps used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    ∀ rest, ∀ name ∈ names, ∀ n ∈ (history ready (pre ++ rest) w d fuel name).nodes, n.addr.region ∈ visible

structure Known (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) where
  state : Probe
  /-- Kept as a number, so that no code has to hold the list. -/
  count : Nat
  counted : count = pre.length
  facts : Facts
  /-- Whether a summary of the prefix relied on a promised answer. -/
  used : Bool
  /-- Symbols keep their values while later statements run, so the valuation
  may come from any longer list. -/
  agrees : ∀ w, Domain ps used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    ∀ rest p, facts.holds p = true → p.view t = (p.view state.state).fill (history ready (pre ++ rest) w d fuel)
  /-- Every reached state is `state` itself, up to the world. This lasts
  until the first statement without a summary. -/
  linked : Option (PLift (∀ w, Domain ps used w → ∀ d fuel (t : State w),
    Machine.runUnits fuel pre (linkState w d ready) = .ok () t → t = linkState w d state.state))
  /-- Tracked from the first statement without a summary. -/
  frontier : Option (Frontier ps ready pre used facts)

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
  ⟨.of ready, 0, rfl, ⟨fun p => ((Probe.of ready).view p).closed, {}⟩, false, fun w _ d fuel t ran _ p plain => by
    cases ran
    rw [Facts.holds_base, Probe.view_state, Probe.of_state] at plain
    rw [Probe.of_state, view_link, View.fill_closed plain], some ⟨fun _ _ _ _ _ ran => by cases ran; rw [Probe.of_state]⟩, none⟩

/-- Every point is known and none is left to the host. -/
def Facts.answer (f : Facts) (ps : List Point) : Bool := ps.all fun p => !p.asks && f.holds p

/-- The state is known exactly, or at least at these points. An answer counts
only where the state is known exactly, so the host is still in its first state.
The proofs do not need this limit: a promise covers every host state. It keeps
the checker from relying on a promise that the program may have broken.
`FootprintTest` protects it. -/
def Known.covers (k : Known ps ready pre) (needs : List Point) : Bool :=
  if k.linked.isSome then needs.all (·.promised ps) else k.facts.answer needs

theorem Known.covers_nil (k : Known ps ready pre) : k.covers [] = true := by simp [covers, Facts.answer]

theorem Known.covers_append (k : Known ps ready pre) (as bs : List Point) :
    k.covers (as ++ bs) = (k.covers as && k.covers bs) := by
  unfold covers; split <;> simp only [Facts.answer, List.all_append]

/-- The answers to assume at this point, under the same limit as `covers`. -/
def Known.answers (k : Known ps ready pre) : Answers := if k.linked.isSome then promisedAnswers ps else {}

/-- Whether results that rely on `needs` depend on the promises. -/
@[expose] def Known.uses (k : Known ps ready pre) (needs : List Point) : Bool := k.used || needs.any (·.asks)

private theorem Known.before (k : Known ps ready pre) {needs : List Point} {w : World} (hw : Domain ps (k.uses needs) w) :
    Domain ps k.used w := fun h => hw (by simp [uses, h])

private theorem Known.answered_linked (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true)
    (link : k.linked.isSome = true) {w : World} (hw : Domain ps (k.uses needs) w) (d : Display) :
    Answered needs (linkState w d k.state.state) := fun fact mem => by
  simp only [covers, link, ↓reduceIte] at held
  have found := List.all_eq_true.mp held _ mem
  exact promisedFact_holds (by simpa [Point.promised] using found)
    (hw (by simp only [uses, Bool.or_eq_true, List.any_eq_true]; exact .inr ⟨_, mem, rfl⟩)) _

private theorem Known.covers_open (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true)
    (link : k.linked = none) : needs.all k.holds = true ∧ ∀ {w : World} (t : State w), Answered needs t := by
  simp only [covers, Facts.answer, link, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, List.all_eq_true, Bool.and_eq_true] at held
  exact ⟨List.all_eq_true.mpr fun p mem => (held p mem).2, fun t fact mem => by
    have := (held _ mem).1
    simp [Point.asks] at this⟩

theorem Known.agree (k : Known ps ready pre) {needs : List Point} (held : k.covers needs = true) {w : World}
    (hw : Domain ps (k.uses needs) w) {d : Display} {fuel : Nat} {t : State w}
    (ran : Machine.runUnits fuel pre (linkState w d ready) = .ok () t) :
    ∃ σ, Agree σ needs k.state.state t ∧ Answered needs t := by
  cases link : k.linked with
  | some h =>
    have reached := h.down w (k.before hw) d fuel t ran
    refine ⟨Val.host, fun p _ => ?_, ?_⟩
    · rw [reached, view_link, View.fill_same]
    · rw [reached]; exact k.answered_linked held (by simp [link]) hw d
  | none =>
    have ⟨known, host⟩ := k.covers_open held link
    exact ⟨_, fun p mem => k.agrees w (k.before hw) d fuel t ran [] p (List.all_eq_true.mp known p mem), host t⟩

private theorem Summary.after {s : Probe} {u : LinkedUnit} (x : Summary s u) (completes : x.throws = false)
    {w : World} {σ : Valuation} {fuel : Nat} {mid t : State w} (agree : Agree σ x.needs s.state mid)
    (host : Answered x.needs mid) (ran : Machine.runUnits fuel [u] mid = .ok () t) : t = { runAll (fillAll σ x.edits) mid with region := 0 } := by
  rw [x.runUnits completes agree host] at ran
  split at ran
  · contradiction
  · cases ran; rfl

private theorem view_region {w : World} (t : State w) (r : Nat) (p : Point) : p.view { t with region := r } = p.view t := by
  cases p <;> rfl

private theorem before_region {e : Edit} {p q : Point} {r : Nat} (at_p : p.region? = some r) (mem : q ∈ e.before p) :
    q.region? = some r := by
  unfold Edit.before at mem
  split at mem
  · rename_i written
    cases e <;> cases p <;> simp_all [Edit.writes, Point.region?]
  · simp_all

private theorem beforeAll_region {es : List Edit} {p q : Point} {r : Nat} (at_p : p.region? = some r)
    (mem : q ∈ beforeAll es p) : q.region? = some r := by
  induction es generalizing q with
  | nil => simp_all [beforeAll]
  | cons e es ih =>
    obtain ⟨m, later, first⟩ := List.mem_flatMap.mp mem
    exact before_region (ih later) first

/-- Continue the frontier over a statement with a summary. A region joins when
the statement stores a reference to it in a visible region. -/
private def Frontier.advance? {used used' : Bool} {facts facts' : Facts} (f : Frontier ps ready pre used facts) {u : LinkedUnit}
    (state : Probe) (written : List Point) (weaken : ∀ {w}, Domain ps used' w → Domain ps used w)
    (agrees : ∀ w, Domain ps used' w → ∀ d fuel (t : State w), Machine.runUnits fuel (pre ++ [u]) (linkState w d ready) = .ok () t →
      ∀ rest p, facts'.holds p = true → p.view t = (p.view state.state).fill (history ready (pre ++ [u] ++ rest) w d fuel))
    (exact : ∀ p r, p.region? = some r → r ∉ f.visible → facts'.holds p = true)
    (same : ∀ w, Domain ps used' w → ∀ d fuel (mid t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () mid →
      Machine.runUnits fuel [u] mid = .ok () t → t.world.handed = mid.world.handed ∧
        ∀ p ∉ written, p.view t = p.view mid) :
    Option (Frontier ps ready (pre ++ [u]) used' facts') :=
  let inside := written.filter fun p => p.region?.any f.visible.contains
  let added := (reachable state f.visible {} (inside.flatMap (targets state))).toList
  if ok : added.all (regionOk f.names (f.visible.insertMany added) state) = true ∧
      inside.all (fun q => facts'.holds q && pointOk f.names (f.visible.insertMany added) state q) = true then
    have keep {r : Nat} (h : r ∈ f.visible) : r ∈ f.visible.insertMany added :=
      Std.TreeSet.mem_insertMany_list.mpr (.inl h)
    some {
      visible := f.visible.insertMany added
      names := f.names
      exact := fun p r at_p away => exact p r at_p fun h => away (keep h)
      known := fun w hw d fuel t ran rest name mem n node => by
        obtain ⟨mid, first, _⟩ := split_last ran
        rw [List.append_assoc] at node
        exact keep (f.known w (weaken hw) d fuel mid first _ name mem n node)
      closed := fun w hw d fuel t ran => by
        obtain ⟨mid, first, last⟩ := split_last ran
        have ⟨handed, same⟩ := same w hw d fuel mid t first last
        refine Closed.grow (f.closed w (weaken hw) d fuel mid first) handed (written := inside) ?_
          (agrees w hw d fuel t ran []) exact ?_ ok.1 ok.2
        · intro p r at_p mem away
          exact same p fun written => away (List.mem_filter.mpr ⟨written, by
            simpa [at_p] using Std.TreeSet.mem_iff_contains.mp mem⟩)
        · intro name mem n node
          rw [List.append_assoc] at node
          exact f.known w (weaken hw) d fuel mid first _ name mem n node }
  else none

/-- A summarized statement: a point it writes is known once the edit's own
inputs are. -/
private def Known.advance (k : Known ps ready pre) {u : LinkedUnit} (x : Summary k.state u)
    (held : k.covers x.needs = true) (completes : x.throws = false) : Known ps ready (pre ++ [u]) :=
  let next := (k.state.runAll x.edits).enter 0
  have next_state : next.state = { runAll x.edits k.state.state with region := 0 } := by
    rw [Probe.enter_state, Probe.runAll_state]
  have next_view (p : Point) : p.view next.state = p.view (runAll x.edits k.state.state) :=
    next_state ▸ view_region _ _ _
  match link : k.linked with
  | some ⟨same⟩ =>
    have reached w (hw : Domain ps (k.uses x.needs) w) d fuel (t : State w) (ran : Machine.runUnits fuel (pre ++ [u]) (linkState w d ready) = .ok () t) :
        t = linkState w d next.state := by
      obtain ⟨mid, first, last⟩ := split_last ran
      have agree : Agree Val.host x.needs k.state.state mid := fun p _ => by
        rw [same w (k.before hw) d fuel mid first, view_link, View.fill_same]
      have host : Answered x.needs mid := by
        rw [same w (k.before hw) d fuel mid first]; exact k.answered_linked held (by simp [link]) hw d
      rw [x.after completes agree host last, fillAll_same, same w (k.before hw) d fuel mid first, runAll_link, next_state]
      rfl
    { state := next
      count := k.count+1
      counted := by simp [k.counted]
      facts := ⟨fun p => (next.view p).closed, {}⟩
      used := k.uses x.needs
      linked := some ⟨reached⟩
      frontier := none
      agrees := fun w hw d fuel t ran _ p plain => by
        rw [Facts.holds_base, Probe.view_state] at plain
        rw [reached w hw d fuel t ran, view_link, View.fill_closed plain] }
  | none =>
    let facts := k.facts.decide (merge [] (writesAll x.edits)) fun p => k.facts.all (beforeAll x.edits p)
    have agrees : ∀ w, Domain ps (k.uses x.needs) w → ∀ d fuel (t : State w),
        Machine.runUnits fuel (pre ++ [u]) (linkState w d ready) = .ok () t → ∀ rest p, facts.holds p = true →
          p.view t = (p.view next.state).fill (history ready (pre ++ [u] ++ rest) w d fuel) := fun w hw d fuel t ran rest p known => by
      obtain ⟨mid, first, last⟩ := split_last ran
      have ⟨held, host⟩ := k.covers_open held link
      have agree {ps : List Point} (h : ps.all k.holds = true) :
          Agree (history ready (pre ++ [u] ++ rest) w d fuel) ps k.state.state mid := fun p mem => by
        rw [List.append_assoc]
        exact k.agrees w (k.before hw) d fuel mid first _ p (List.all_eq_true.mp h p mem)
      rw [x.after completes (agree held) (host mid) last, view_region, next_view]
      have fits := (x.runs w _ mid (agree held)).1
      rw [Facts.holds_decide] at known
      split at known
      · exact agreesAll x.fits fits (agree known)
      · rename_i away
        have away : p ∉ writesAll x.edits := fun mem => away (mem_merge.mpr (.inr mem))
        have kept : p.view (runAll x.edits k.state.state) = p.view k.state.state := frameAll x.fits away
        rw [frameAll fits (by rwa [writesAll_fill]), kept]
        exact agree (ps := [p]) (by simpa [holds] using known) p (by simp)
    { state := next, count := k.count+1, counted := by simp [k.counted], facts, used := k.uses x.needs, linked := none, agrees
      frontier := k.frontier.bind fun f => f.advance? next (writesAll x.edits) k.before agrees
        (fun p r at_p away => by
          rw [Facts.holds_decide]
          split
          · exact List.all_eq_true.mpr fun q mem => f.exact q r (beforeAll_region at_p mem) away
          · exact f.exact p r at_p away)
        fun w hw d fuel mid t first last => by
          have ⟨held, host⟩ := k.covers_open held link
          have agree : Agree (history ready (pre ++ []) w d fuel) x.needs k.state.state mid := fun p mem =>
            k.agrees w (k.before hw) d fuel mid first [] p (List.all_eq_true.mp held p mem)
          rw [x.after completes agree (host mid) last]
          exact ⟨congrArg (·.handed) (runAll_world _ mid), fun p away => (view_region _ _ _).trans
            (frameAll (x.runs w _ mid agree).1 (by rwa [writesAll_fill]))⟩ }

/-- Give the binding at `a` a symbol for the value it holds here. Its linked
slot shows that it is initialized. -/
private def Known.name? (k : Known ps ready pre) (a : Addr) : Option (Known ps ready pre) :=
  match here : k.state.cellAt a with
  | some ⟨_, true⟩ =>
    let name := symbolName k.count a
    if ok : writableAt ready a = true ∧ symbolOf? name = some (k.count, a) then
      have value {w : World} {d : Display} {fuel : Nat} {t : State w}
          (ran : Machine.runUnits fuel pre (linkState w d ready) = .ok () t) (rest : List LinkedUnit) :
          t.cellAt a = some ⟨some (history ready (pre ++ rest) w d fuel name), true⟩ := by
        obtain ⟨v, live⟩ := Machine.runUnits_preservesWritable ran
          (writable_of_writableAt (s := linkState w d ready) ok.1)
        rw [live]
        simp only [history, ok.2, k.counted, List.take_left', ran, live, Option.bind_some, Option.getD_some]
      some {
        state := k.state.run (.assign a (.host name))
        count := k.count
        counted := k.counted
        facts := k.facts.decide [.binding a] fun _ => true
        used := k.used
        linked := none
        agrees := fun w hw d fuel t ran rest p known => by
          by_cases at_a : p = .binding a
          · subst at_a
            simp only [Probe.run_state, Edit.run, Point.view, State.cellAt_assign_self, Probe.state_cellAt, here,
              value ran rest, View.fill, Option.map_some]
            simp only [fill, Option.map_some, fillVal, ok.2, Option.isSome_some, ↓reduceIte]
          · have held : k.facts.holds p = true := by simpa [Facts.holds_decide, at_a] using known
            have kept := Edit.frame (e := .assign a (.host name)) (t := k.state.state) trivial
              (p := p) (by simpa [Edit.writes] using at_a)
            exact (k.agrees w hw d fuel t ran rest p held).trans (congrArg _ (k.state.run_state _ ▸ kept.symm))
        frontier := k.frontier.bind fun f =>
          if inside : a.region ∈ f.visible then some {
            visible := f.visible
            names := f.names.insert name
            exact := fun p r at_p away => by
              rw [Facts.holds_decide]
              split
              · rfl
              · exact f.exact p r at_p away
            closed := f.closed
            known := fun w hw d fuel t ran rest name mem n node => by
              rcases Std.HashSet.mem_insert.mp mem with same | old
              · obtain rfl := eq_of_beq same
                exact (f.closed w hw d fuel t ran).closed (.cell a) n inside
                  (.cell (value ran rest) (by simpa [Binding.nodes] using node))
              · exact f.known w hw d fuel t ran rest name old n node }
          else none }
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

/-- Before the first statement without a summary, nothing has been reached. -/
private def Known.track (k : Known ps ready pre) : Known ps ready pre :=
  match k.linked with
  | none => k
  | some ⟨same⟩ =>
    if ok : (k.state.base.world.handed.isEmpty = true ∧ k.state.state.cells.all (·.all closed) = true) ∧
        k.state.state.heap.all (·.all closed) = true then
      have plain (p : Point) (σ : Valuation) : (p.view k.state.state).fill σ = p.view k.state.state := by
        cases p with
        | binding a =>
          simp only [Point.view, State.cellAt]
          cases found : (k.state.state.cells[a.region]?).bind (·[a.index]?) with
          | none => rfl
          | some b =>
            obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
            exact congrArg (fun b => View.binding (some b)) (Fill.fixed (Array.all_eq_true_iff_forall_mem.mp
              (Array.all_eq_true_iff_forall_mem.mp ok.1.2 row (Array.mem_of_getElem? hr)) b (Array.mem_of_getElem? hi)) σ)
        | object a =>
          simp only [Point.view, State.objAt]
          cases found : (k.state.state.heap[a.region]?).bind (·[a.index]?) with
          | none => rfl
          | some b =>
            obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
            exact congrArg (fun o => View.object (some o)) (Fill.fixed (Array.all_eq_true_iff_forall_mem.mp
              (Array.all_eq_true_iff_forall_mem.mp ok.2 row (Array.mem_of_getElem? hr)) b (Array.mem_of_getElem? hi)) σ)
        | _ => rfl
      { state := k.state, count := k.count, counted := k.counted, facts := ⟨fun _ => true, {}⟩, used := k.used, linked := some ⟨same⟩
        agrees := fun w hw d fuel t ran _ p _ => by
          rw [same w hw d fuel t ran, view_link, plain]
        frontier := some {
          visible := {}
          names := {}
          exact := fun p _ _ _ => Facts.holds_base _ p
          known := fun _ _ _ _ _ _ _ _ mem => by simp at mem
          closed := fun w hw d fuel t ran => by
            rw [same w hw d fuel t ran]
            have none : k.state.state.world.handed = #[] := Array.isEmpty_iff.mp ok.1.1
            exact ⟨fun a mem => by simp [linkState, none] at mem, by simp, fun _ _ inside => by simp [MachineUnreached.Reached] at inside⟩ } }
    else k

/-- What an opaque statement can reach, and what it therefore keeps. -/
private structure Reach (k : Known ps ready pre) (u : LinkedUnit) where
  visible : Std.TreeSet Nat
  names : Std.HashSet String
  own : u.id+1 ∈ visible
  exact : ∀ p r, p.region? = some r → r ∉ visible → k.facts.holds p = true
  known : ∀ w, Domain ps k.used w → ∀ d fuel (t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () t →
    ∀ rest, ∀ name ∈ names, ∀ n ∈ (history ready (pre ++ rest) w d fuel name).nodes, n.addr.region ∈ visible
  kept : ∀ w, Domain ps k.used w → ∀ d fuel (mid t : State w), Machine.runUnits fuel pre (linkState w d ready) = .ok () mid →
    Machine.runUnits fuel [u] mid = .ok () t → Closed visible t ∧ ∀ r ∉ visible, Kept r mid t

/-- Everything that the statement can name joins the visible regions. -/
private def Known.reach? (k : Known ps ready pre) (u : LinkedUnit) : Option (Reach k u) :=
  match k.frontier with
  | none => none
  | some f =>
    let captured := (u.env.capture u.stmt.free).nodes.map (·.addr.region)
    let added := (reachable k.state f.visible {} (0 :: (u.id+1) :: captured)).toList
    let visible := f.visible.insertMany added
    if ok : (visible.contains 0 = true ∧ visible.contains (u.id+1) = true) ∧ captured.all visible.contains = true ∧
        MachineScope.supported u.stmt = true ∧ added.all (regionOk f.names visible k.state) = true then
      have keep {r : Nat} (h : r ∈ f.visible) : r ∈ visible := Std.TreeSet.mem_insertMany_list.mpr (.inl h)
      have covers : MachineUnreached.Covers (· ∈ visible) u :=
        ⟨Std.TreeSet.mem_iff_contains.mpr ok.1.1, Std.TreeSet.mem_iff_contains.mpr ok.1.2, fun n mem =>
          Std.TreeSet.mem_iff_contains.mpr (List.all_eq_true.mp ok.2.1 _ (List.mem_map.mpr ⟨n, mem, rfl⟩)), ok.2.2.1⟩
      some {
        visible
        names := f.names
        own := covers.own
        exact := fun p r at_p away => f.exact p r at_p fun h => away (keep h)
        known := fun w hw d fuel t ran rest name mem n node => keep (f.known w hw d fuel t ran rest name mem n node)
        kept := fun w hw d fuel mid t first last => by
          have grown : Closed visible mid := Closed.grow (written := []) (f.closed w hw d fuel mid first) rfl
            (fun _ _ _ _ _ => rfl) (fun p h => k.agrees w hw d fuel mid first [] p h) f.exact
            (f.known w hw d fuel mid first []) ok.2.2.2 rfl
          obtain ⟨r, _, _, outside, _⟩ := existsUnusedRegion mid (visible.toList.map fun r => .cell ⟨r, 0⟩)
          have away : r ∉ visible := fun mem =>
            outside (.cell ⟨r, 0⟩) (List.mem_map.mpr ⟨r, Std.TreeSet.mem_toList.mpr mem, rfl⟩) rfl
          exact ⟨(covers.kept grown last away).2, fun r away => (covers.kept grown last away).1⟩ }
    else none

/-- Without a summary the probe state does not advance. A region outside the
reach of the statement survives, and so does every other region if the syntax
of the statement confines it to its own. -/
private def Known.keep (k : Known ps ready pre) (u : LinkedUnit) : Known ps ready (pre ++ [u]) :=
  let confined := Thunk.mk fun _ => MachineRegion.localFor? k.state.base.cells.size u
  let reach := k.reach? u
  let facts : Facts := {
    -- `k.holds` may ask every earlier statement, so it comes last. Outside the reach it is true.
    base := fun p => (p.region?.any fun r => reach.any fun x => !x.visible.contains r) || (match p with
      | .slot a => (k.state.cellAt a).isSome
      | .bindingCount r | .objectCount r => r != u.id+1
      | .answer .. => false
      | .binding a | .object a => a.region != u.id+1 && confined.get.isSome) && k.holds p }
  { state := k.state
    count := k.count+1
    counted := by simp [k.counted]
    used := k.used
    linked := none
    facts
    frontier := match here : reach with
      | none => none
      | some x => some {
        visible := x.visible
        names := x.names
        exact := fun p r at_p away => by
          have outside : x.visible.contains r = false :=
            Bool.eq_false_iff.mpr fun mem => away (Std.TreeSet.mem_iff_contains.mpr mem)
          rw [Facts.holds_base, here, at_p]
          simp only [Option.any_some, outside, Bool.not_false, Bool.true_or]
        closed := fun w hw d fuel t ran => by
          obtain ⟨mid, first, last⟩ := split_last ran
          exact (x.kept w hw d fuel mid t first last).1
        known := fun w hw d fuel t ran rest name mem n node => by
          obtain ⟨mid, first, _⟩ := split_last ran
          rw [List.append_assoc] at node
          exact x.known w hw d fuel mid first _ name mem n node }
    agrees := by
      intro w hw d fuel t ran rest p known
      obtain ⟨mid, first, last⟩ := split_last ran
      rw [Facts.holds_base, Bool.or_eq_true, Bool.and_eq_true] at known
      have held : k.holds p = true := known.elim (fun hidden => by
        obtain ⟨r, at_p, hidden⟩ := (Option.any_eq_true ..).mp hidden
        obtain ⟨x, _, away⟩ := (Option.any_eq_true ..).mp hidden
        exact x.exact p r at_p fun mem => by simp [Std.TreeSet.mem_iff_contains.mp mem] at away) (·.2)
      have before := k.agrees w hw d fuel mid first ([u] ++ rest) p held
      rw [← List.append_assoc] at before
      have layout := keepsLayout last
      refine .trans ?_ before
      rcases known with hidden | ⟨known, _⟩
      · cases at_p : p.region? with
        | none => simp [at_p] at hidden
        | some r =>
          simp only [at_p, Option.any_some] at hidden
          cases here : reach with
          | none => simp [here] at hidden
          | some x =>
            rw [here, Option.any_some, Bool.not_eq_true'] at hidden
            have away : r ∉ x.visible := fun mem => by
              rw [Std.TreeSet.mem_iff_contains.mp mem] at hidden; cases hidden
            have kept := (x.kept w hw d fuel mid t first last).2 r away
            have other : r ≠ u.id+1 := fun same => away (same ▸ x.own)
            cases p with
            | binding a => cases at_p; exact congrArg View.binding (kept.cells a rfl)
            | slot a => cases at_p; exact congrArg (fun b => View.slot (b.map (·.mutable))) (kept.cells a rfl)
            | object a => cases at_p; exact congrArg View.object (kept.objects a rfl)
            | bindingCount r => cases at_p; exact congrArg View.count (layout.rows r other).2
            | objectCount r => cases at_p; exact congrArg View.count (layout.rows r other).1
            | answer => cases at_p
      · have alone {r : Nat} (h : (r != u.id+1 && confined.get.isSome) = true) : Kept r mid t := by
          rw [Bool.and_eq_true, bne_iff_ne] at h
          obtain ⟨⟨row⟩, _⟩ := Option.isSome_iff_exists.mp h.2
          exact keepsRows h.1 (row w fuel) last
        cases p with
        | slot a =>
          simp only [Point.view, View.fill, View.slot.injEq] at before ⊢
          obtain ⟨b, here⟩ := Option.isSome_iff_exists.mp known
          rw [Probe.state_cellAt, here] at before
          obtain ⟨c, there, same⟩ := Option.map_eq_some_iff.mp before
          obtain ⟨v, after⟩ := layout.bindings a c there
          simp only [after, there, Option.map_some]
        | bindingCount r => exact congrArg View.count (layout.rows r (by simpa using known)).2
        | objectCount r => exact congrArg View.count (layout.rows r (by simpa using known)).1
        | binding a => exact congrArg View.binding ((alone known).cells a rfl)
        | answer => simp at known
        | object a => exact congrArg View.object ((alone known).objects a rfl) }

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
  (k.advance? u).getD (k.track.keep u)

/-- `pre` with one more statement. Only proofs read the statements followed so far, but compiled code passes them
along, and `pre ++ [u]` would copy them at every step. A function that no code calls costs nothing. -/
@[expose, reducible, noinline] def snoc (pre : Unit → List LinkedUnit) (u : LinkedUnit) : Unit → List LinkedUnit := fun _ => pre () ++ [u]

private def Known.extendFrom (pre : Unit → List LinkedUnit) (k : Known ps ready (pre ())) :
    (us : List LinkedUnit) → Known ps ready (pre () ++ us)
  | [] => (List.append_nil _).symm ▸ k
  | u :: us => List.append_assoc _ [u] us ▸ extendFrom (snoc pre u) (k.step u) us

def Known.extend {pre : List LinkedUnit} (k : Known ps ready pre) (us : List LinkedUnit) : Known ps ready (pre ++ us) :=
  k.extendFrom (fun _ => pre) us

/-- The second order reuses each summary from the first whose needs are unchanged. -/
private def sameOrders? (answers : Answers) (s : Probe) (us vs : List LinkedUnit) (reorder : List Row → List Row)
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
