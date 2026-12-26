module

public import Checker.Machine.Footprint.Summary
public import Checker.Machine.Segments
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

/-! Summaries compose over lists of statements, and two lists are compared
by their composed summaries. The lists need not be permutations. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {s : Probe} {us vs : List LinkedUnit} {u : LinkedUnit}

/-! ## Equal effects -/

private def viewMatch : (x y : View) → Option (PLift (x = y))
  | .binding a, .binding b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | .slot a, .slot b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | .object a, .object b => (SyntaxMatch.optionEq StateMatch.objMatch a b).map fun (h : PLift (a = b)) => ⟨h.down ▸ rfl⟩
  | .count a, .count b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | _, _ => none

/-- The two states look alike at every listed point. -/
def agree? (s t : Probe) : (ps : List Point) → Option (PLift (Alike ps s.state t.state))
  | [] => some ⟨fun _ mem => nomatch mem⟩
  | p :: ps => do
    let ⟨here⟩ ← viewMatch (t.view p) (s.view p)
    let ⟨rest⟩ ← agree? s t ps
    return ⟨fun q mem => (List.mem_cons.mp mem).elim (· ▸ t.view_state p ▸ s.view_state p ▸ here) (rest q)⟩

/-- What must agree for the points `ps` to agree after either sequence. -/
@[expose] def inputs (es fs : List Edit) (ps : List Point) : List Point :=
  ps.flatMap fun p => beforeAll es p ++ beforeAll fs p

/-- Two edit sequences have the same effect at every state that agrees with
`s` on their inputs, once their results on `s` are equal at the written
points. Results that hold the same symbols are equal under every valuation.
The sequences may overwrite each other or allocate in different orders. -/
theorem sameEffect {w : World} {s : State World.probe} {σ : Valuation} {es fs : List Edit} {ps : List Point} {t : State w}
    (all : ∀ p, p ∈ writesAll es ∨ p ∈ writesAll fs → p ∈ ps) (es_s : FitsAll es s)
    (fs_s : FitsAll fs s) (es_t : FitsAll (fillAll σ es) t) (fs_t : FitsAll (fillAll σ fs) t)
    (same : Alike ps (runAll es s) (runAll fs s)) (agree : Agree σ (inputs es fs ps) s t) :
    runAll (fillAll σ es) t = runAll (fillAll σ fs) t := by
  refine runAll_ext fun p => ?_
  by_cases mem : p ∈ ps
  · have from_inputs {q} (h : q ∈ beforeAll es p ++ beforeAll fs p) : q.view t = (q.view s).fill σ :=
      agree q (List.mem_flatMap.mpr ⟨p, mem, h⟩)
    rw [agreesAll es_s es_t fun q h => from_inputs (List.mem_append_left _ h),
      agreesAll fs_s fs_t fun q h => from_inputs (List.mem_append_right _ h), same p mem]
  · have mem := not_or.mp (mem ∘ all p)
    rw [frameAll es_t (by simpa using mem.1), frameAll fs_t (by simpa using mem.2)]

/-! ## Composition -/

/-- Leave `region` current, or the one already current for an empty list. -/
@[expose] def settle {w : World} (region : Option Nat) (t : State w) : State w :=
  { t with region := region.getD t.region }

@[expose] def finish {w : World} (stop : Option Val) (t : State w) : Res w Unit :=
  match stop with
  | none => .ok () t
  | some v => .throw v t

/-- The composed summary of a list. Each statement starts with the same fuel,
so the list exhausts below the largest threshold of the rows it reaches. A
throw ends the list, and later rows contribute nothing. -/
structure Trace (s : Probe) (us : List LinkedUnit) where
  needs : List Point
  edits : List Edit
  stop : Option Val
  region : Option Nat
  threshold : Nat
  runs : ∀ w σ (t : State w), Agree σ needs s.state t → FitsAll (fillAll σ edits) t ∧ (Answered needs t → ∀ fuel,
    Machine.runUnits fuel us t =
      if fuel < threshold then .fuel else finish stop (settle region (runAll (fillAll σ edits) t)))

theorem Trace.fits (x : Trace s us) : FitsAll x.edits s.state := by
  have := (x.runs _ Val.host s.state (.refl _ _)).1
  rwa [fillAll_same] at this

@[expose] def Trace.next (x : Trace s us) : Probe := (s.runAll x.edits).enter (x.region.getD s.region)

theorem Trace.next_state (x : Trace s us) : x.next.state = settle x.region (runAll x.edits s.state) := by
  simp only [next, settle, Probe.enter_state, Probe.runAll_state, Footprint.runAll_region, Probe.state_region]

def Trace.nil (s : Probe) : Trace s [] :=
  ⟨[], [], none, none, 0, fun _ _ _ _ => ⟨trivial, fun _ _ => rfl⟩⟩

private theorem agree_settle {w w' : World} {σ : Valuation} {ps : List Point} {s : State w} {t : State w'} (r q : Option Nat) :
    Agree σ ps (settle r s) (settle q t) ↔ Agree σ ps s t := agree_setRegion _ _

private theorem Summary.single (x : Summary s u) {w : World} {σ : Valuation} {t : State w} (agree : Agree σ x.needs s.state t)
    (host : Answered x.needs t) (fuel : Nat) : Machine.runUnits fuel [u] t = if fuel < x.threshold then .fuel else
      match x.exit with
      | .ok _ => .ok () { runAll (fillAll σ x.edits) t with region := 0 }
      | .error v => .throw v { runAll (fillAll σ x.edits) t with region := u.id+1 } := by
  have step := (x.runs w σ t agree).2 host fuel
  obtain ⟨id, stmt, env⟩ := u
  change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel []) t = _
  change CoreJS.inRegion id (Machine.execStmt fuel env stmt) t = _ at step
  by_cases short : fuel < x.threshold
  · simp only [M.bind_apply, step, short, ↓reduceIte]
  · cases h : x.exit <;> simp only [M.bind_apply, step, short, ↓reduceIte, h, ending] <;> rfl

/-- Append one statement, summarized at the state the list reaches. -/
def Trace.append (x : Trace s us) (y : Summary x.next u) : Trace s (us ++ [u]) :=
  match stopped : x.stop with
  | some v =>
    ⟨x.needs, x.edits, some v, x.region, x.threshold, fun w σ t agree => by
      obtain ⟨fits, run⟩ := x.runs w σ t agree
      refine ⟨fits, fun host fuel => ?_⟩
      rw [MachineExchange.append, M.bind_apply, run host fuel, stopped]
      by_cases short : fuel < x.threshold <;> simp only [short, ↓reduceIte, finish]⟩
  | none =>
    ⟨x.needs ++ y.needs.flatMap (beforeAll x.edits), x.edits ++ y.edits,
      (match y.exit with | .ok _ => none | .error v => some v),
      some (match y.exit with | .ok _ => 0 | .error _ => u.id+1), max x.threshold y.threshold, fun w σ t agree => by
      obtain ⟨fits, run⟩ := x.runs w σ t (agree.mono fun p mem => List.mem_append_left _ mem)
      have reached : Agree σ y.needs x.next.state (settle x.region (runAll (fillAll σ x.edits) t)) :=
        x.next_state ▸ (agree_settle _ _).mpr fun p mem => agreesAll x.fits fits fun q inner =>
          agree q (List.mem_append_right _ (List.mem_flatMap.mpr ⟨p, mem, inner⟩))
      have fits' := (y.runs w σ _ reached).1
      rw [fillAll_append]
      refine ⟨fitsAll_append.mpr ⟨fits, (fitsAll_setRegion _).mp fits'⟩, fun host fuel => ?_⟩
      rw [MachineExchange.append, M.bind_apply, run (host.mono fun p mem => List.mem_append_left _ mem) fuel, stopped]
      by_cases short : fuel < x.threshold
      · simp only [short, ↓reduceIte, show fuel < max x.threshold y.threshold by omega]
      · simp only [short, ↓reduceIte, finish]
        rw [y.single reached (Answered.world (t := runAll (fillAll σ x.edits) t)
          (host.mono fun p mem => List.mem_append_right _ mem).after rfl) fuel]
        simp only [show (fuel < max x.threshold y.threshold) ↔ fuel < y.threshold by omega]
        have edits : runAll (fillAll σ y.edits) (settle x.region (runAll (fillAll σ x.edits) t)) =
            settle x.region (runAll (fillAll σ x.edits ++ fillAll σ y.edits) t) := by
          rw [runAll_append]
          exact (runAll_setRegion _ _ _).trans (by simp [settle])
        split
        · rfl
        · rw [edits]; cases y.exit <;> rfl⟩

/-- A summary holds at any other state that agrees with its needs. -/
def Summary.move? (x : Summary s u) (t : Probe) : Option (Summary t u) := do
  let ⟨same⟩ ← agree? s t x.needs
  return ⟨x.needs, x.edits, x.exit, x.threshold, fun w σ r agree => x.runs w σ r fun p mem =>
    (agree p mem).trans (congrArg (View.fill σ) (same p mem))⟩

/-- A statement with its latest summary, to be reused in another order. -/
structure Row where
  unit : LinkedUnit
  last : Option ((s : Probe) × Summary s unit) := none

private def Row.at? (answers : Answers) (r : Row) (s : Probe) : Option (Summary s r.unit) :=
  (do (← r.last).2.move? s) <|> summary? answers s r.unit

/-- A composed summary, and its rows with the summaries it used. -/
structure Traced (s : Probe) (us : List LinkedUnit) where
  trace : Trace s us
  rows : List Row
  units : rows.map (·.unit) = us

/-- Rows behind a throw never run, but still need a summary here. -/
def traceRows? (answers : Answers) (s : Probe) (rows : List Row) : Option (Traced s (rows.map (·.unit))) :=
  go (.nil s) [] rfl rows
where
  go {pre : List LinkedUnit} (x : Trace s pre) (done : List Row) (same : done.map (·.unit) = pre) :
      (rows : List Row) → Option (Traced s (pre ++ rows.map (·.unit)))
    | [] => some ⟨(List.append_nil pre).symm ▸ x, done, by simpa using same⟩
    | r :: rows => do
      let y ← r.at? answers x.next
      let all ← go (x.append y) (done ++ [⟨r.unit, some ⟨_, y⟩⟩]) (by simp [same]) rows
      return List.append_assoc pre [r.unit] _ ▸ all

def trace? (answers : Answers) (s : Probe) (us : List LinkedUnit) : Option (Traced s us) := do
  let all ← traceRows? answers s (us.map (⟨·, none⟩))
  return (show (us.map fun u => (⟨u, none⟩ : Row)).map (·.unit) = us by simp [Function.comp_def]) ▸ all

/-! ## Comparison -/

/-- The two lists have equal results at every fuel, from every state of any
world that agrees with `s` at `needs` and gives the answers listed there. -/
structure Same (s : Probe) (us vs : List LinkedUnit) where
  needs : List Point
  equal : ∀ w σ (t : State w), Agree σ needs s.state t → Answered needs t →
    ∀ fuel, Machine.runUnits fuel us t = Machine.runUnits fuel vs t

/-- Equal composed summaries. This covers independent statements, equal or
overwritten writes, and allocations of different rows in either order. -/
def Trace.same? (x : Trace s us) (y : Trace s vs) : Option (Same s us vs) := do
  if shape : x.threshold = y.threshold ∧ x.stop = y.stop ∧ x.region = y.region then
    let points := merge (merge [] (writesAll x.edits)) (writesAll y.edits)
    let ⟨same⟩ ← agree? (s.runAll x.edits) (s.runAll y.edits) points
    return ⟨x.needs ++ y.needs ++ inputs x.edits y.edits points, fun w σ t agree host fuel => by
      have ax : Agree σ x.needs s.state t := agree.mono fun p mem => by simp [mem]
      have ay : Agree σ y.needs s.state t := agree.mono fun p mem => by simp [mem]
      have ⟨fx, rx⟩ := x.runs w σ t ax
      have ⟨fy, ry⟩ := y.runs w σ t ay
      rw [rx (host.mono fun p mem => by simp [mem]) fuel, ry (host.mono fun p mem => by simp [mem]) fuel, shape.1, shape.2.1, shape.2.2, sameEffect (ps := points)
        (fun p mem => by simpa [points, mem_merge] using mem) x.fits y.fits fx fy (by simpa only [s.runAll_state] using same) (agree.mono fun p mem => List.mem_append_right _ mem)]⟩
  else none

end Debundle.Checker.Footprint
end
