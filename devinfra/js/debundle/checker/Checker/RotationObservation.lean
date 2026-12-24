module

public import Checker.Host.LocalExchange
public import Checker.Machine.Compose
import Checker.Host.Completion

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

/-- Every actual ending occurs again above the cut. Only there do we
compare the two executions, including any effects of the FIFO drain. -/
theorem equivalentAt {k : Nat} {worlds : World → Prop}
    (same : ∀ w, worlds w → ∀ d n, k ≤ n →
      SameAt (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q)) :
    Equivalent .upToStop worlds p q := by
  have runs (w) (hw : worlds w) (d n) (high : k ≤ n) :
      SameAt (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
    rw [MachineCheckpoint.finish, MachineCheckpoint.finish]
    exact (same w hw d n high).bind _
  constructor
  · intro w hw d final
    constructor
    · rintro ⟨n,hit,nf⟩
      exact ⟨n+k+2, ((runs w hw d (n+k) (by omega)).normal final).mp
        (fuel_mono hit nf (by omega)), nf⟩
    · rintro ⟨n,hit,nf⟩
      exact ⟨n+k+2, ((runs w hw d (n+k) (by omega)).normal final).mpr
        (fuel_mono hit nf (by omega)), nf⟩
  · intro exit w hw d obs
    constructor
    · rintro ⟨r,⟨n,hit,nf⟩,seen⟩
      refine reaches_iff_run.mpr ⟨n+k+2, ((runs w hw d (n+k) (by omega)).visible exit obs).mp ?_⟩
      rw [fuel_mono hit nf (show n ≤ n+k+2 by omega)]
      exact seen
    · rintro ⟨r,⟨n,hit,nf⟩,seen⟩
      refine reaches_iff_run.mpr ⟨n+k+2, ((runs w hw d (n+k) (by omega)).visible exit obs).mpr ?_⟩
      rw [fuel_mono hit nf (show n ≤ n+k+2 by omega)]
      exact seen

theorem scheduleSame {pair : CheckedProbePair p q} {count n : Nat}
    (sched : Schedule pair count) (w : World) (d : Display)
    (runs : SameAt
      (Machine.runUnits (n+2) ((active pair.before).take count) (linkState w d pair.before.ready))
      (Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready))) :
    SameAt (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q) := by
  have initial : (linkState w d pair.before.ready).region = 0 := sched.root
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
    ← sched.ready]
  rw [filter_inert n (unitsOf pair.before.linked) _ initial,
    filter_inert n (unitsOf pair.after.linked) _ initial]
  let us := active pair.before
  let vs := active pair.after
  change SameAt (Machine.runUnits (n+2) us _) (Machine.runUnits (n+2) vs _)
  rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
    MachineExchange.append, MachineExchange.append, sched.tail.runs w n]
  exact runs.bind _

/-- All rotation laws cover active rows. Restore the common suffix and
transfer the budget to the installed programs at this single boundary. -/
def finish? (work : Prepared p q) (ps : List HostPromise)
    (proof : Except ExactProjectedSwap.ExchangeRefusal (Rotation ps work.pair.before.ready work.left work.right)) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let ⟨ticks,⟨runs⟩⟩ ← proof
  let ⟨sched⟩ ← work.suffix.get.mapError fun reason => {reason}
  return ⟨by
    apply equivalentAt (k := ticks)
    intro w hw d n enough
    apply scheduleSame sched
    rw [← work.left_active, ← work.right_active]
    exact runs w hw d n (by omega)⟩

private structure Residual (ps : List HostPromise) (s : State World.probe) (xs : List LinkedUnit) where
  ticks : Nat
  next : State World.probe
  pending : List LinkedUnit
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) xs (linkState w d s))
      (Machine.runUnits (n+2) pending (linkState w d next))

/-- Only a proved frame survives a state change. Delaying another row
leaves the state unchanged, so we can keep the traversal as a hint. -/
private inductive Window (s : State World.probe) (pending : List LinkedUnit) where
  | unchecked
  | growing (seen : Std.HashSet Nat) (todo : List Nat)
  | reading (frame : PeerFrame s pending)
  | allocation (frame : AllocationFrame s pending)

private structure Cursor where
  state : State World.probe
  pending : List LinkedUnit
  roots : Option (PeerRoots pending)
  cache : Window state pending := .unchecked
  scope : Option ScopeIndex := none

private def Cursor.delay {s pending} (roots : Option (PeerRoots pending)) (cache : Window s pending)
    (row : LinkedUnit) (scope : ScopeIndex) : Cursor :=
  let extended := roots.bind (·.extend? [row])
  let next : Window s (pending ++ [row]) := match cache, extended with
    | .allocation saved, some (_,added) => .growing saved.visible added
    | .growing seen todo, some (_,added) => .growing seen (added ++ todo)
    | _, _ => .unchecked
  ⟨s,pending ++ [row],extended.map Prod.fst,next,some scope⟩

/-- A missed move leaves the checkpoint unchanged. Return any traversal
the declaration attempted, even if no plan could use its result. -/
private def advanceWindow (work : Prepared p q) (ps : List HostPromise) (s : State World.probe)
    (pending : List LinkedUnit) (roots : Option (PeerRoots pending)) (cache : Window s pending) (row : LinkedUnit)
    (scope : {i : ScopeIndex // i.vars = row.env.vars}) :
    Except (Window s pending) (Unit → (h : Across ps s pending row) × Window h.next pending) := do
  if empty : pending = [] then
    let some b := completionStep? ps s row | throw cache
    return fun _ => ⟨⟨b.threshold,b.next,b.run,by
      intro w hw d n enough
      rw [empty,List.nil_append,cons _ row,M.bind_apply,b.run w hw d n enough]
      exact .refl _⟩,.unchecked⟩
  let scopes := Thunk.mk fun _ => roots
  let declaration := Thunk.mk fun _ => declaration? work ps s row
  let mut onMiss := cache
  let plan := Thunk.mk fun _ => roots.map fun index => match cache with
    | .allocation saved => saved.proposal
    | .growing seen todo => index.resume s seen todo
    | _ => index.propose s
  if let some row := completes? s row then
    if let some envelope := plan.get then
      if let some ⟨h,next⟩ := envelope.frame?.bind (row.ahead? ps) then
        return fun _ => ⟨h.across,.allocation next⟩
      if !(cache matches .reading _) then onMiss := .growing envelope.visible []
  -- A failed extension clears both the index and the frame. Keep the
  -- declaration lazy in that case and still try the single-call rules.
  if let (.decl _ _ init, some index) := (row.stmt, roots) then
    if !(cache matches .allocation _) then
      let frame := Thunk.mk fun _ => match cache with
        | .reading kept => some ⟨kept⟩
        | _ => peerFrame? s pending index
      if let some ⟨h,kept⟩ := acrossReading? ps pending s row frame then
        return fun _ => ⟨h,.reading kept⟩
    if allocationCandidate init || declaration.get.isSome then
      let some envelope := plan.get | throw onMiss
      if let some finish := prepareAllocation? ps s pending row (Thunk.mk fun _ => some envelope) (some scope) then
        return fun _ =>
          let ⟨h,next⟩ := finish ()
          ⟨h.across,.allocation next⟩
      if let some decl := declaration.get then
        if let some ⟨h,next⟩ := localWindow? decl envelope then
          return fun _ => ⟨h,.allocation next⟩
      onMiss := .growing envelope.visible []
  let some h := commute? work ps s pending row scopes (tryAllocation := false) (declaration := declaration)
    | throw onMiss
  return fun _ => ⟨h,.unchecked⟩

/-- A sufficient-bound cursor carries earlier opaque effects verbatim.
Only a proof against every one of them can advance the current row. -/
private def observationLaws (held : Std.HashSet Nat) (work : Prepared p q) (ps : List HostPromise) :
    Compose.Driver Cursor (fun c xs => Residual ps c.state (c.pending ++ xs)) where
  stop := fun c xs => ⟨0,c.state,c.pending ++ xs,fun _ _ _ _ _ => .refl _⟩
  step := fun ⟨s,pending,roots,cache,previous⟩ row => do
    if pending.isEmpty && (terminal? [row]).isSome then none
    -- Consecutive units can share a scope. Recheck the ordered
    -- bindings even when the preceding row was delayed.
    let scope := ScopeIndex.of row.env.vars previous
    let result := if held.contains row.id then .error cache else advanceWindow work ps s pending roots cache row scope
    match result with
    | .error prev =>
      return fun _ => ⟨Cursor.delay roots prev row scope.val,fun xs tail => by
        change Residual ps s ((pending ++ [row]) ++ xs) at tail
        simpa only [List.append_assoc,List.singleton_append] using tail⟩
    | .ok finish =>
      return fun _ =>
        let ⟨⟨ticks,state,_,move⟩,next⟩ := finish ()
        ⟨⟨state,pending,roots,next,some scope.val⟩,fun xs tail =>
          ⟨max ticks tail.ticks,tail.next,tail.pending,by
            intro w hw d n enough
            have one := (move w hw d n (by omega)).bind (fun _ => Machine.runUnits (n+2) xs)
            change SameAt
              ((Machine.runUnits (n+2) (pending ++ [row]) >>= fun _ => Machine.runUnits (n+2) xs) (linkState w d s))
              ((Machine.runUnits (n+2) pending >>= fun _ => Machine.runUnits (n+2) xs) (linkState w d state)) at one
            rw [← MachineExchange.append, ← MachineExchange.append, List.append_assoc, List.singleton_append] at one
            exact one.trans (tail.run w hw d n (by omega))⟩⟩

/-- Weaken a completed exact budget without executing its rows again.
Only the pending word can acquire further sufficient-bound evidence. -/
private def continueAt (held : Std.HashSet Nat) (work : Prepared p q) (ps : List HostPromise)
    {s xs} (cut : Compose.Front (Compose.Budget ps) s xs) : Residual ps s xs :=
  let start := cut.budget.2
  let tail : Residual ps start.next cut.rest :=
    (observationLaws held work ps).scan {state := start.next, pending := [], roots := some .empty} cut.rest
  ⟨max start.threshold tail.ticks,tail.next,tail.pending,by
    intro w hw d n enough
    conv => lhs; rw [cut.split, MachineExchange.append, M.bind_apply,
      start.run (n+2) w (fun _ => hw) d, ite_eq_right (by omega)]
    exact tail.run w hw d n (by omega)⟩

/-- One join for the two scans. The continuation must agree at the
shared state; an actual terminal pair instead compares visible exits. -/
def reordered? (work : Prepared p q) (ps : List HostPromise)
    (cuts : Compose.Cuts ps work.pair.before.ready work.left work.right)
    (frame : ∀ s xs ys, Except ExactProjectedSwap.ExchangeRefusal (Rotation ps s xs ys)) :
    Except ExactProjectedSwap.ExchangeRefusal (Rotation ps work.pair.before.ready work.left work.right) := do
  let some (l,r) := Compose.align (fun held => continueAt held work ps cuts.left)
    (fun held => continueAt held work ps cuts.right) (·.pending) (·.pending)
    (fun xs => (terminal? xs).isSome) {} (work.left.length+1)
    | throw ("the two orders leave different units unproved" : ExactProjectedSwap.ExchangeRefusal)
  let close : Except ExactProjectedSwap.ExchangeRefusal ((bound : Nat) × PLift (∀ w, HostPromise.Worlds ps w → ∀ d n, bound ≤ n+2 →
      SameAt (Machine.runUnits (n+2) l.pending (linkState w d l.next))
        (Machine.runUnits (n+2) r.pending (linkState w d r.next)))) := do
    if let some ⟨exit⟩ := compareTerminal? l.next r.next l.pending r.pending then
      return ⟨4, ⟨fun w _ d n => exit w d (n+2)⟩⟩
    let some ⟨same⟩ := StateMatch.probe l.next r.next
      | throw ("the two orders reach different states before their unproved units" : ExactProjectedSwap.ExchangeRefusal)
    let ⟨cost,⟨proof⟩⟩ ← frame l.next l.pending r.pending
    return ⟨cost,⟨by rw [← same]; exact proof⟩⟩
  let ⟨bound,⟨same⟩⟩ ← close
  return ⟨max bound (max l.ticks r.ticks),⟨by
    intro w hw d n enough
    exact (l.run w hw d n (by omega)).trans
      ((same w hw d n (by omega)).trans (r.run w hw d n (by omega)).symm)⟩⟩

end Debundle.Checker.HostRotation
end
