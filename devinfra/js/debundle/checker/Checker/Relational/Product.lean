module

public import Checker.Relational.Effect
public import Checker.Relational.Refusal
public import Checker.Machine.Segments
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! Stage 3: run both orders as one product program.

Between two synchronization points each order follows its own statements. The
orders synchronize at every statement that neither can follow. It may do
anything, but it does the same in both orders if it starts from the same
memory with the same fuel. After it, only local memory is still known; `Known`
also gives symbolic values to bindings it may have replaced.

There is one pass over each order and no search for a sequence of swaps. A
synchronization compares whole effects, so no rule here looks at the form of a
statement. Every accepted pair is equal at every fuel. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine Debundle.Checker Debundle.Checker.Footprint

variable {ps : List HostPromise} {ready : State World.probe} {pre us vs as bs : List LinkedUnit} {used other : Bool}
  {floor : Nat}

/-- After `pre`, both lists have the same result at every fuel from `floor`
up. A run that got through `pre` had at least that much. -/
abbrev Equal (ps : List HostPromise) (used : Bool) (ready : State World.probe) (pre : List LinkedUnit) (floor : Nat)
    (us vs : List LinkedUnit) : Prop :=
  ∀ w, Domain ps used w → ∀ t : State w, Reaches ready pre t → ∀ fuel, floor ≤ fuel →
    Machine.runUnits fuel us t = Machine.runUnits fuel vs t

private theorem dom_left {w : World} (h : Domain ps (used || other) w) : Domain ps used w := fun e => h (by simp [e])
private theorem dom_right {w : World} (h : Domain ps (used || other) w) : Domain ps other w := fun e => h (by simp [e])

private theorem Equal.cast (left : as = us) (right : bs = vs) (h : Equal ps used ready pre floor as bs) :
    Equal ps used ready pre floor us vs := left ▸ right ▸ h

private theorem region_kept {w : World} {fuel : Nat} {s t : State w} (root : s.region = 0)
    (ran : Machine.runUnits fuel us s = .ok () t) : t.region = 0 := by
  induction us generalizing s with
  | nil => cases ran; exact root
  | cons u us ih =>
    obtain ⟨_, mid, first, rest⟩ := bind_ok ran
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state first
    exact ih rfl rest

private theorem more_fuel {w : World} {n m : Nat} (le : n ≤ m) {s t : State w} (ran : Machine.runUnits n us s = .ok () t) :
    Machine.runUnits m us s = .ok () t := by
  rcases Suspending.runUnits_le le us s with h | h
  · rw [ran] at h; cases h
  · rw [← h, ran]

private theorem reach_more {w : World} {t t' : State w} {n : Nat} (reach : Reaches ready pre t)
    (ran : ∀ fuel, n ≤ fuel → Machine.runUnits fuel us t = .ok () t') : Reaches ready (pre ++ us) t' := by
  obtain ⟨d, fuel, first⟩ := reach
  refine ⟨d, max fuel n, ?_⟩
  rw [MachineExchange.append, M.bind_apply, more_fuel (Nat.le_max_left ..) first]
  exact ran _ (Nat.le_max_right ..)

/-! ## Statements both orders run next -/

/-- What is known after `us`, and the least fuel of a run that got past them. -/
structure Past (ps : List HostPromise) (ready : State World.probe) (pre us : List LinkedUnit) where
  known : Known ps ready (pre ++ us)
  used : Bool
  least : Nat
  spent : ∀ w, Domain ps used w → ∀ t : State w, Reaches ready pre t → ∀ fuel t',
    Machine.runUnits fuel us t = .ok () t' → least ≤ fuel

/-- `pre` is a function for the reason in `snoc`. A run needs fuel `floor` anyway, so only a larger bound counts. -/
private def past (pre : Unit → List LinkedUnit) (k : Known ps ready (pre ())) (floor : Nat) :
    (us : List LinkedUnit) → Past ps ready (pre ()) us
  | [] => ⟨(List.append_nil _).symm ▸ k, false, 0, fun _ _ _ _ _ _ _ => Nat.zero_le _⟩
  | u :: us =>
    let e := early k.answers k.state u floor
    let r := past (snoc pre u) (k.step u) (max floor e.bound) us
    have later {w : World} (hw : Domain ps r.used w) {t : State w} (reach : Reaches ready (pre ()) t) {fuel : Nat} {t' : State w}
        (ran : Machine.runUnits fuel (u :: us) t = .ok () t') : r.least ≤ fuel := by
      rw [show u :: us = [u] ++ us from rfl, MachineExchange.append] at ran
      obtain ⟨_, mid, first, rest⟩ := bind_ok ran
      exact r.spent w hw mid (reach_more reach fun m le => more_fuel le first) fuel t' rest
    let known : Known ps ready (pre () ++ u :: us) := List.append_assoc _ [u] us ▸ r.known
    if held : k.covers e.needs = true then
      ⟨known, k.uses e.needs || r.used, max e.bound r.least, fun w hw t reach fuel t' ran =>
        have enough : e.bound ≤ fuel := Nat.le_of_not_lt fun short => by
          obtain ⟨_, _, first⟩ := id reach
          obtain ⟨σ, agree, host⟩ := k.agree held (dom_left hw) first
          have never := e.runs w σ t agree host fuel short us
          rw [ran] at never
          contradiction
        Nat.max_le.mpr ⟨enough, later (dom_right hw) reach ran⟩⟩
    else ⟨known, r.used, r.least, fun w hw t reach fuel t' ran => later hw reach ran⟩

/-- Both orders run corresponding statements from the same state, so nothing
about them has to be known. -/
private theorem Equal.common (two : 2 ≤ floor) (same : MachineExchange.Ordered as bs) {least : Nat}
    (spent : ∀ w, Domain ps used w → ∀ t : State w, Reaches ready pre t → ∀ fuel t',
      Machine.runUnits fuel as t = .ok () t' → least ≤ fuel)
    (rest : Equal ps other ready (pre ++ as) (max floor least) us vs) :
    Equal ps (used || other) ready pre floor (as ++ us) (bs ++ vs) := by
  intro w hw t reach fuel le
  obtain ⟨n, rfl⟩ : ∃ n, fuel = n+2 := ⟨fuel-2, by omega⟩
  rw [MachineExchange.append, MachineExchange.append, ← same.runs w n, M.bind_apply, M.bind_apply]
  cases ran : Machine.runUnits (n+2) as t with
  | ok _ mid =>
    exact rest w (dom_right hw) mid (reach_more reach fun m le => more_fuel le ran) _
      (Nat.max_le.mpr ⟨le, spent w (dom_left hw) t reach _ _ ran⟩)
  | _ => rfl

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
    (m : SameEffect x y) (held : k.covers m.needs = true) (goes : x.stop = none ∧ y.stop = none)
    (steps : max x.threshold floor = max y.threshold floor ∨ ∀ w, Domain ps used w → ∀ t : State w,
      Reaches ready (pre ++ as) t → ∀ fuel, fuel < max x.threshold y.threshold → Machine.runUnits fuel us t = .fuel)
    (rest : Equal ps other ready (pre ++ as) (max floor (min x.threshold y.threshold)) us vs) :
    Equal ps ((k.uses m.needs || used) || other) ready pre floor (as ++ us) (bs ++ vs) := by
  intro w hw t reach fuel le
  obtain ⟨d, _, first⟩ := id reach
  have still : t.region = 0 := region_kept (s := linkState w d ready) root first
  obtain ⟨σ, agree, host⟩ := k.agree held (dom_left (dom_left hw)) first
  have left := (x.runs w σ t still (agree.mono m.left)).2 (host.mono m.left)
  have right := (y.runs w σ t still (agree.mono m.right)).2 (host.mono m.right)
  have reached : Reaches ready (pre ++ as) (runAll (fillAll σ x.edits) t) :=
    reach_more (n := x.threshold) reach fun m le => by rw [left, goes.1, ite_eq_right (by omega)]; rfl
  have suffix := rest w (dom_right hw) _ reached fuel
  rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, left, right, goes.1, goes.2,
    ← m.same w σ t still agree]
  by_cases hx : fuel < x.threshold <;> by_cases hy : fuel < y.threshold <;> simp only [hx, hy, ↓reduceIte, finish]
  · rcases steps with same | short
    · omega
    · rw [← suffix (by omega), short w (dom_right (dom_left hw)) _ reached fuel (by omega)]
  · rcases steps with same | short
    · omega
    · rw [short w (dom_right (dom_left hw)) _ reached fuel (by omega)]
  · exact suffix (by omega)

private theorem Equal.stopped {k : Known ps ready pre} (root : ready.region = 0) (x : Effect k.state as) (y : Effect k.state bs)
    (m : SameEffect x y) (held : k.covers m.needs = true) {e : Val × Nat} (stops : x.stop = some e ∧ y.stop = some e)
    (steps : max x.threshold floor = max y.threshold floor) :
    Equal ps (k.uses m.needs) ready pre floor (as ++ us) (bs ++ vs) := by
  intro w hw t reach fuel le
  obtain ⟨d, _, first⟩ := reach
  have still : t.region = 0 := region_kept (s := linkState w d ready) root first
  obtain ⟨σ, agree, host⟩ := k.agree held hw first
  have left := (x.runs w σ t still (agree.mono m.left)).2 (host.mono m.left)
  have right := (y.runs w σ t still (agree.mono m.right)).2 (host.mono m.right)
  rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, left, right, stops.1, stops.2,
    ← m.same w σ t still agree]
  by_cases hx : fuel < x.threshold <;> by_cases hy : fuel < y.threshold <;>
    first | omega | simp only [hx, hy, ↓reduceIte, finish]

/-! ## The product -/

private def Side.stop? {k : Known ps ready pre} (x : Side k us) : Option Stop :=
  if x.effect.stop.isSome then none else x.rest.head?.map (stopAt x.effect.now.state)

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
private inductive Found (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) (floor : Nat)
    (us vs : List LinkedUnit) where
  | closed (used : Bool) (proof : Equal ps used ready pre floor us vs)
  | more {pre' : List LinkedUnit} (k : Known ps ready pre') (floor' : Nat) (le : floor ≤ floor') (left right : List LinkedUnit)
      (used : Bool) (lift : ∀ other, Equal ps other ready pre' floor' left right → Equal ps (used || other) ready pre floor us vs)

private def synchronize (root : ready.region = 0) (k : Known ps ready pre) (still : k.state.region = 0) (floor : Nat)
    (x : Side k us) (y : Side k vs) : Except Why (Found ps ready pre floor us vs) := do
  let m ← (coincide x.effect y.effect still).mapError .memory
  if held : k.covers m.needs = true then
    let same := max x.effect.threshold floor = max y.effect.threshold floor
    match hx : x.effect.stop, hy : y.effect.stop with
    | none, none =>
      let k' := k.extend x.done
      let floor' := max floor (min x.effect.threshold y.effect.threshold)
      if steps : same then
        return .more k' floor' (Nat.le_max_left ..) x.rest y.rest (k.uses m.needs || false) fun _ rest =>
          .cast x.split y.split (.met root x.effect y.effect m held ⟨hx, hy⟩ (.inl steps) rest)
      else match rest : x.rest with
        | [] => throw .steps
        | u :: more =>
          let e := early k'.answers k'.state u (max x.effect.threshold y.effect.threshold - 1)
          if ok : k'.covers e.needs = true ∧ max x.effect.threshold y.effect.threshold ≤ e.bound then
            return .more k' floor' (Nat.le_max_left ..) (u :: more) y.rest (k.uses m.needs || k'.uses e.needs) fun _ tail =>
              .cast ((congrArg (x.done ++ ·) rest.symm).trans x.split) y.split (.met root x.effect y.effect m held ⟨hx, hy⟩ (.inr fun w hw t reach fuel le => by
                obtain ⟨_, _, first⟩ := reach
                obtain ⟨σ, agree, host⟩ := k'.agree ok.1 hw first
                exact e.runs w σ t agree host fuel (Nat.lt_of_lt_of_le le ok.2) more) tail)
          else throw .steps
    | some e, some f =>
      if ok : e = f ∧ same then
        return .closed (k.uses m.needs)
          (.cast x.split y.split (.stopped root x.effect y.effect m held ⟨hx, ok.1 ▸ hy⟩ ok.2))
      else throw .throws
    | _, _ => throw .throws
  else throw (.lost ((m.needs.find? fun p => !k.covers [p]).getD (.bindingCount 0)))

/-- Follow both orders, the shorter side first, until they synchronize. They
may do so once they have run the same statements; they must when neither can go
on. `pending` holds the statements that only one side has run. -/
private def segment (root : ready.region = 0) (floor : Nat) : Nat → (k : Known ps ready pre) → Side k us → Side k vs →
    (stuck : Bool × Bool) → (count : Nat × Nat) → (pending : Std.HashSet Nat) → Except Refusal (Found ps ready pre floor us vs)
  | 0, _, x, y, _, _, _ => throw (refuse x y .work)
  | gas+1, k, x, y, stuck, count, pending =>
    if still : k.state.region = 0 then
      let toggle (id : Nat) := if pending.contains id then pending.erase id else pending.insert id
      let rename (k' : Known ps ready pre) := match x.move? k', y.move? k' with
        | some x, some y => segment root floor gas k' x y (false, false) count pending
        | _, _ => throw (refuse x y .work)
      let grown (x : Side k us) (y : Side k vs) (count : Nat × Nat) (pending : Std.HashSet Nat) :=
        let go := segment root floor gas k x y stuck count pending
        if pending.isEmpty then match synchronize root k still floor x y with
          | .ok found => .ok found
          | .error _ => go
        else go
      if stuck.1 && stuck.2 then
        if count = (0, 0) then throw (refuse x y .order)
        else (synchronize root k still floor x y).mapError fun why =>
          let refusal := refuse x y why
          if refusal.left.isNone && refusal.right.isNone then { refusal with swapped := x.swapped? y.done } else refusal
      else if !stuck.1 && (stuck.2 || count.1 ≤ count.2) then match x.next still with
        | .wait => segment root floor gas k x y (true, stuck.2) count pending
        | .named k' => rename k'
        | .grew id x => grown x y (count.1+1, count.2) (toggle id)
      else match y.next still with
        | .wait => segment root floor gas k x y (stuck.1, true) count pending
        | .named k' => rename k'
        | .grew id y => grown x y (count.1, count.2+1) (toggle id)
    else throw { why := .scope "a prefix ends inside a statement" }

private def commonLength : List LinkedUnit → List LinkedUnit → Nat
  | u :: us, v :: vs => if u.id = v.id then commonLength us vs + 1 else 0
  | _, _ => 0

private def product (root : ready.region = 0) : Nat → {pre : List LinkedUnit} → (k : Known ps ready pre) → (floor : Nat) → 2 ≤ floor →
    (us vs : List LinkedUnit) → Except Refusal ((used : Bool) × PLift (Equal ps used ready pre floor us vs))
  | 0, _, _, _, _, us, vs => throw { why := .work }
  | gas+1, _, k, floor, two, us, vs => do
    let n := commonLength us vs
    if n = 0 then
      if done : us = [] ∧ vs = [] then return ⟨false, ⟨by rw [done.1, done.2]; exact fun _ _ _ _ _ _ => rfl⟩⟩
      else
        match ← segment root floor (4 * (us.length + vs.length) + 1000) k (.start k us) (.start k vs) (false, false) (0, 0) {} with
        | .closed used proof => return ⟨used, ⟨proof⟩⟩
        | .more k floor' le left right used lift =>
          let ⟨other, ⟨rest⟩⟩ ← product root gas k floor' (Nat.le_trans two le) left right
          return ⟨used || other, ⟨lift other rest⟩⟩
    else
      let ⟨same⟩ ← (MachineExchange.checkOrdered (us.take n) (vs.take n)).mapError
        ({ why := .scope · })
      -- Nothing has to be known about statements that no comparison follows.
      if done : (us.drop n).isEmpty ∧ (vs.drop n).isEmpty then
        return ⟨false, ⟨fun w _ t _ fuel le => by
          obtain ⟨m, rfl⟩ : ∃ m, fuel = m+2 := ⟨fuel-2, by omega⟩
          have whole {xs : List LinkedUnit} (h : (xs.drop n).isEmpty) : xs.take n = xs := by
            have := List.take_append_drop n xs
            rwa [List.isEmpty_iff.mp h, List.append_nil] at this
          have := same.runs w m
          rw [whole done.1, whole done.2] at this
          rw [this]⟩⟩
      else
        let p := past (fun _ => _) k floor (us.take n)
        let ⟨other, ⟨rest⟩⟩ ← product root gas p.known (max floor p.least) (Nat.le_trans two (Nat.le_max_left ..)) (us.drop n) (vs.drop n)
        return ⟨p.used || other, ⟨by
          have := Equal.common two same p.spent rest
          rwa [List.take_append_drop, List.take_append_drop] at this⟩⟩

/-- Compare two orders from the state in which startup begins. The flag says
whether the result relies on a host promise. -/
def compare (ps : List HostPromise) (ready : State World.probe) (us vs : List LinkedUnit) :
    Except Refusal ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d ready) = Machine.runUnits (n+2) vs (linkState w d ready))) := do
  if root : ready.region = 0 then
    let ⟨used, ⟨same⟩⟩ ← product root (us.length + vs.length + 1) (.start ps ready) 2 (Nat.le_refl _) us vs
    return ⟨used, ⟨fun w hw d _ => same w hw _ ⟨d, 0, rfl⟩ _ (Nat.le_add_left ..)⟩⟩
  else throw { why := .scope "linking does not end between statements" }

end Debundle.Checker.Relational
end
