module

public import Checker.Compare.Effect
public import Checker.Compare.Refusal
public import Checker.Statement.Segments
import CoreJS.Equivalence.UnitMatch

public section

/-! Stage 3: run both orders as one product program.

Between two synchronization points each order follows its own statements. The
orders synchronize at every statement that neither can follow. It may do
anything, but it does the same in both orders if it starts from the same
memory. After it, only local memory is still known; `Known`
also gives symbolic values to bindings it may have replaced.

There is one pass over each order and no search for a sequence of swaps. A
synchronization compares whole effects, so no rule here looks at the form of a
statement. Every accepted pair ends in the same way, and
one order runs forever only if the other does. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine CoreJS.Machine.Suspending Debundle.Checker Debundle.Checker.Footprint

variable {ps : List HostPromise} {ready : State World.probe} {pre us vs as bs : List LinkedUnit} {used other : Bool}

/-- After `pre`, both lists end in the same way. -/
abbrev Equal (ps : List HostPromise) (used : Bool) (ready : State World.probe) (pre : List LinkedUnit)
    (us vs : List LinkedUnit) : Prop :=
  ∀ w, Domain ps used w → ∀ t : State w, Reaches ready pre t → SameEnd us vs t

private theorem dom_left {w : World} (h : Domain ps (used || other) w) : Domain ps used w := fun e => h (by simp [e])
private theorem dom_right {w : World} (h : Domain ps (used || other) w) : Domain ps other w := fun e => h (by simp [e])

private theorem Equal.cast (left : as = us) (right : bs = vs) (h : Equal ps used ready pre as bs) :
    Equal ps used ready pre us vs := left ▸ right ▸ h

private theorem region_kept {w : World} {fuel : Nat} {s t : State w} (root : s.region = 0)
    (ran : Machine.runUnits fuel us s = .ok () t) : t.region = 0 := by
  induction us generalizing s with
  | nil => cases ran; exact root
  | cons u us ih =>
    obtain ⟨_, mid, first, rest⟩ := bind_ok ran
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state first
    exact ih rfl rest

private theorem reach_more {w : World} {t t' : State w} (reach : Reaches ready pre t)
    (ran : UnitsEnd us t (.ok () t')) : Reaches ready (pre ++ us) t' := by
  obtain ⟨d, fuel, first⟩ := reach
  obtain ⟨n, all, _⟩ := UnitsEnd.append ⟨fuel, first, nofun⟩ ran
  exact ⟨d, n, all⟩

/-- Lists that end in the same way may precede others that do so from the state they reach. -/
private theorem _root_.CoreJS.Machine.Suspending.SameEnd.append {w : World} {t : State w} (first : SameEnd as bs t)
    (rest : ∀ mid, UnitsEnd as t (.ok () mid) → SameEnd us vs mid) : SameEnd (as ++ us) (bs ++ vs) t := by
  have one {as bs us vs : List LinkedUnit} (first : SameEnd as bs t)
      (rest : ∀ mid, UnitsEnd as t (.ok () mid) → SameEnd us vs mid) {r} : UnitsEnd (as ++ us) t r → UnitsEnd (bs ++ vs) t r := by
    rintro ⟨n, ran, nf⟩
    rw [MachineExchange.append, M.bind_apply] at ran
    cases head : Machine.runUnits n as t with
    | ok _ mid =>
      rw [head] at ran
      have reached : UnitsEnd as t (.ok () mid) := ⟨n, head, nofun⟩
      exact ((first _).mp reached).append ((rest mid reached _).mp ⟨n, ran, nf⟩)
    | fuel => rw [head] at ran; exact (nf ran.symm).elim
    | _ =>
      rw [head] at ran
      obtain ⟨m, other, _⟩ := (first _).mp ⟨n, head, nofun⟩
      exact ⟨m, by rw [MachineExchange.append, M.bind_apply, other]; exact ran, nf⟩
  exact fun r => ⟨one first rest, one (fun r => (first r).symm) fun mid h r => (rest mid ((first _).mpr h) r).symm⟩

/-- Both orders run the same statements from the same state, so nothing
about them has to be known. -/
private theorem Equal.common (rest : Equal ps used ready (pre ++ as) us vs) : Equal ps used ready pre (as ++ us) (as ++ vs) :=
  fun w hw t reach => .append (fun _ => .rfl) fun mid ran => rest w hw mid (reach_more reach ran)

/-! ## Statements the orders run differently -/

/-- The part of one order followed since the last synchronization point. -/
private structure Side (k : Known ps ready pre) (us : List LinkedUnit) where
  done : List LinkedUnit
  rest : List LinkedUnit
  split : done ++ rest = us
  effect : Effect k.state done
  held : k.covers effect.needs = true

private def Side.start (k : Known ps ready pre) (us : List LinkedUnit) : Side k us :=
  ⟨[], us, rfl, .nil _, (Effect.nil_needs _).symm ▸ k.covers_nil⟩

private inductive Next (k : Known ps ready pre) (us : List LinkedUnit) where
  /-- The order ended, threw, or reached a statement it cannot follow. -/
  | wait
  | grew (id : Nat) (side : Side k us)
  /-- The statement passes on a value the host may have replaced. -/
  | named (k : Known ps ready pre)

private def Side.next {k : Known ps ready pre} (x : Side k us) (root : k.state.region = 0) : Next k us :=
  match rest : x.rest with
  | [] => .wait
  | u :: more =>
    if going : x.effect.stop = none then
      match summary? k.answers x.effect.now u with
      | none => .wait
      | some y =>
        if held : k.covers (x.effect.before y.needs) = true then
          .grew u.id ⟨x.done ++ [u], more, (List.append_assoc ..).trans ((congrArg (x.done ++ ·) rest.symm).trans x.split),
            x.effect.append root going y, by rw [Effect.append_needs, k.covers_append, x.held, held]; rfl⟩
        else match k.cover? (x.effect.before y.needs) with
          | some k => .named k
          | none => .wait
    else .wait

private def Side.move? {k : Known ps ready pre} (x : Side k us) (k' : Known ps ready pre) : Option (Side k' us) := do
  let ⟨effect, _⟩ ← x.effect.move? k'.state
  if held : k'.covers effect.needs = true then return ⟨x.done, x.rest, x.split, effect, held⟩ else none

private theorem Equal.met {k : Known ps ready pre} (root : ready.region = 0) (x : Effect k.state as) (y : Effect k.state bs)
    (m : SameEffect x y) (held : k.covers m.needs = true) (ends : x.stop = y.stop)
    (rest : x.stop = none → Equal ps other ready (pre ++ as) us vs) :
    Equal ps (k.uses m.needs || other) ready pre (as ++ us) (bs ++ vs) := by
  intro w hw t reach
  obtain ⟨d, _, first⟩ := id reach
  have still : t.region = 0 := region_kept (s := linkState w d ready) root first
  obtain ⟨σ, agree, host⟩ := k.agree held (dom_left hw) first
  have left := (x.runs w σ t still (agree.mono m.left)).2 (host.mono m.left)
  have right := (y.runs w σ t still (agree.mono m.right)).2 (host.mono m.right)
  rw [← ends, ← m.same w σ t still agree] at right
  refine .append (.of_end left right) fun mid ran => ?_
  cases stops : x.stop with
  | none => exact rest stops w (dom_right hw) mid (reach_more reach ran)
  | some e => rw [stops] at left; cases left.unique ran

/-! ## The product -/

/-- Replay the answers available on entry to this statement. Stop at any
world call: the linker's dummy primitive reply would let the probe keep
using those answers after a possible host effect. The probe already
declines writes and conversations. -/
private def Side.stop? {k : Known ps ready pre} (x : Side k us) : Option Stop := do
  guard x.effect.stop.isNone
  let u ← x.rest.head?
  let answers := k.answers
  let w := { World.probe with
    step := fun fn _ _ st => (.unknown s!"host function {fn} is called", st)
    hostRef := fun ref st => (answers.read ref).map fun v => (v, st)
    globalTypeof := fun name st => (answers.typeof name).map fun tag => (.ret (.str tag.text), st) }
  return stopAt w (k.linked.isSome && !ps.isEmpty) x.effect.now.state u

/-- The first two statements of `x` that `order` runs the other way round and
where one writes what the other uses. This only serves the explanation. -/
private def Side.swapped? {k : Known ps ready pre} (x : Side k us) (order : List LinkedUnit) : Option (Nat × Nat) := do
  let place : Std.HashMap Nat Nat := .ofList (order.zipIdx.map fun (u, i) => (u.id, i))
  let mut now := k.state
  let mut users : Std.HashMap Point (List (Nat × Bool)) := {}
  for u in x.done do
    let y ← summary? k.answers now u
    let touched := y.needs.map (·, false) ++ (writesAll y.edits).map (·, true)
    for (p, writes) in touched do
      for (v, wrote) in (users.getD p []).reverse do
        if (writes || wrote) && place.getD v 0 > place.getD u.id 0 then return (v, u.id)
    for (p, writes) in touched do
      users := users.insert p ((u.id, writes) :: users.getD p [])
    now := (now.runAll y.edits).enter 0
  none

private def refuse {k : Known ps ready pre} (x : Side k us) (y : Side k vs) (why : Why) : Refusal :=
  let ids (us : List LinkedUnit) := us.map (·.id)
  let name := match why with
    | .memory p | .lost p => nameOf? p (x.done ++ y.done ++ x.rest.take 1 ++ y.rest.take 1)
    | _ => none
  { why, name, left := x.stop?, right := y.stop?
    onlyLeft := ids x.done |>.filter (!(ids y.done).contains ·), onlyRight := ids y.done |>.filter (!(ids x.done).contains ·) }

/-- Where two orders synchronized, and what is left to compare. -/
private inductive Found (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) (us vs : List LinkedUnit) where
  | closed (used : Bool) (proof : Equal ps used ready pre us vs)
  | more {pre' : List LinkedUnit} (k : Known ps ready pre') (left right : List LinkedUnit)
      (used : Bool) (lift : ∀ other, Equal ps other ready pre' left right → Equal ps (used || other) ready pre us vs)

private def synchronize (root : ready.region = 0) (k : Known ps ready pre) (still : k.state.region = 0)
    (x : Side k us) (y : Side k vs) : Except Why (Found ps ready pre us vs) := do
  let m ← (coincide x.effect y.effect still).mapError .memory
  if held : k.covers m.needs = true then
    if ends : x.effect.stop = y.effect.stop then
      if stops : x.effect.stop = none then
        return .more (k.extend x.done) x.rest y.rest (k.uses m.needs) fun _ rest =>
          .cast x.split y.split (.met root x.effect y.effect m held ends fun _ => rest)
      else
        return .closed (k.uses m.needs || false)
          (.cast x.split y.split (.met root x.effect y.effect m held ends fun h => absurd h stops))
    else throw .throws
  else throw (.lost ((m.needs.find? fun p => !k.covers [p]).getD (.bindingCount 0)))

/-- Follow both orders, the shorter side first, until they synchronize. They
may do so once they have run the same statements; they must when neither can go
on. `pending` holds the statements that only one side has run. -/
private def segment (root : ready.region = 0) : Nat → (k : Known ps ready pre) → Side k us → Side k vs →
    (stuck : Bool × Bool) → (count : Nat × Nat) → (pending : Std.HashSet Nat) → Except Refusal (Found ps ready pre us vs)
  | 0, _, x, y, _, _, _ => throw (refuse x y .work)
  | gas+1, k, x, y, stuck, count, pending =>
    if still : k.state.region = 0 then
      let toggle (id : Nat) := if pending.contains id then pending.erase id else pending.insert id
      let rename (k' : Known ps ready pre) := match x.move? k', y.move? k' with
        | some x, some y => segment root gas k' x y (false, false) count pending
        | _, _ => throw (refuse x y .work)
      let grown (x : Side k us) (y : Side k vs) (count : Nat × Nat) (pending : Std.HashSet Nat) :=
        -- Defer the recursive call: successful synchronization skips the remaining search.
        let go (_ : Unit) := segment root gas k x y stuck count pending
        if pending.isEmpty then match synchronize root k still x y with
          | .ok found => .ok found
          | .error _ => go ()
        else go ()
      if stuck.1 && stuck.2 then
        if count = (0, 0) then throw (refuse x y .order)
        else (synchronize root k still x y).mapError fun why =>
          let refusal := refuse x y why
          -- Even before a common stop, earlier writes can differ in order.
          if (refusal.left.isNone && refusal.right.isNone) || (refusal.onlyLeft.isEmpty && refusal.onlyRight.isEmpty) then
            { refusal with swapped := x.swapped? y.done }
          else refusal
      else if !stuck.1 && (stuck.2 || count.1 ≤ count.2) then match x.next still with
        | .wait => segment root gas k x y (true, stuck.2) count pending
        | .named k' => rename k'
        | .grew id x => grown x y (count.1+1, count.2) (toggle id)
      else match y.next still with
        | .wait => segment root gas k x y (stuck.1, true) count pending
        | .named k' => rename k'
        | .grew id y => grown x y (count.1, count.2+1) (toggle id)
    else throw { why := .scope "a prefix ends inside a statement" }

private def commonLength : List LinkedUnit → List LinkedUnit → Nat
  | u :: us, v :: vs => if u.id = v.id then commonLength us vs + 1 else 0
  | _, _ => 0

private def product (root : ready.region = 0) : Nat → {pre : List LinkedUnit} → (k : Known ps ready pre) →
    (us vs : List LinkedUnit) → Except Refusal ((used : Bool) × PLift (Equal ps used ready pre us vs))
  | 0, _, _, us, vs => throw { why := .work }
  | gas+1, _, k, us, vs => do
    let n := commonLength us vs
    if n = 0 then
      if done : us = [] ∧ vs = [] then return ⟨false, ⟨by rw [done.1, done.2]; exact fun _ _ _ _ _ => .rfl⟩⟩
      else
        match ← segment root (4 * (us.length + vs.length) + 1000) k (.start k us) (.start k vs) (false, false) (0, 0) {} with
        | .closed used proof => return ⟨used, ⟨proof⟩⟩
        | .more k left right used lift =>
          let ⟨other, ⟨rest⟩⟩ ← product root gas k left right
          return ⟨used || other, ⟨lift other rest⟩⟩
    else
      let some ⟨same⟩ := sameUnits? (us.take n) (vs.take n) | throw { why := .scope "changed suffix" }
      -- Nothing has to be known about statements that no comparison follows.
      let ⟨used, ⟨rest⟩⟩ : (used : Bool) × PLift (Equal ps used ready (_ ++ us.take n) (us.drop n) (vs.drop n)) ←
        if done : us.drop n = [] ∧ vs.drop n = [] then
          pure ⟨false, ⟨by rw [done.1, done.2]; exact fun _ _ _ _ _ => .rfl⟩⟩
        else product root gas (k.extend (us.take n)) (us.drop n) (vs.drop n)
      return ⟨used, ⟨by
        have := Equal.common rest
        rwa [List.take_append_drop, same, List.take_append_drop] at this⟩⟩

/-- Compare two orders from the state in which startup begins. The flag says
whether the result relies on a host promise. -/
def compare (ps : List HostPromise) (ready : State World.probe) (us vs : List LinkedUnit) :
    Except Refusal ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d, SameEnd us vs (linkState w d ready))) := do
  if root : ready.region = 0 then
    let ⟨used, ⟨same⟩⟩ ← product root (us.length + vs.length + 1) (.start ps ready) us vs
    return ⟨used, ⟨fun w hw d => same w hw _ ⟨d, 0, rfl⟩⟩⟩
  else throw { why := .scope "linking does not end between statements" }

end Debundle.Checker.Relational
end
