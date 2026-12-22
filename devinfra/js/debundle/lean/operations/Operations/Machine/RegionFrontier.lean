module

public import Operations.Machine.Frontier
public import Operations.Machine.LiveBindings

public section

namespace EsmSplit.Approaches.Operations.MachineRegionExchange

open CoreJS ScheduleFrontier MachineExchange MachineLiveBindings

/-- Cells and fresh objects written by a local row belong to its region.
A read conflicts with a write anywhere in its source region. -/
def footprint (u : LinkedUnit) (src : Option Addr) : Access :=
  ⟨src.toList.map Addr.region, [u.id+1]⟩

def Enabled (a : Action) (s : State w) : Prop :=
  ∃ src, a.effect = some (footprint a.unit src) ∧ Isolated a.unit src ∧
    a.unit.id+1 < s.heap.size ∧ Initialized src s

private theorem preserved {s t : State w} {src other : Option Addr} {u peer n}
    (row : Row w u peer src) (away : ∀ c, other = some c → c.region ≠ u.id+1)
    (ran : Machine.runUnits n [u] s = .ok () t) :
    t.heap.size = s.heap.size ∧ (Initialized other t ↔ Initialized other s) := by
  obtain ⟨_,_,_⟩ := u
  rw [Machine.runUnits] at ran
  obtain ⟨_,mid,hit,last⟩ := bind_ok ran
  change Res.ok () mid = _ at last
  cases last
  obtain ⟨H,C,rfl⟩ := (row.frame n).inRegion_put hit
  refine ⟨by simp [State.put], ?_⟩
  unfold Initialized
  apply forall_congr'
  intro c
  apply forall_congr'
  intro h
  have eq := (State.cellAt_put s _ H C c).trans (ite_eq_right (away c h))
  exact exists_congr fun v => exists_congr fun m => ⟨fun e => eq.symm.trans e, fun e => eq.trans e⟩

private theorem extend {s t : State w} {u : LinkedUnit} {n m} (le : n ≤ m)
    (ran : Machine.runUnits n [u] s = .ok () t) : Machine.runUnits m [u] s = .ok () t := by
  have h := Machine.Suspending.runUnits_le le [u] s
  rw [ran] at h
  exact (h.resolve_left (by simp)).symm

private theorem success {u : LinkedUnit} {s : State w} {src}
    (law : Isolated u src) (fits : u.id+1 < s.heap.size) (live : Initialized src s) :
    ∃ n t, Machine.runUnits n [u] s = .ok () t := by
  let peer := (src.map Addr.region).getD 0
  have away : ∀ c, src = some c → c.region ≠ peer+1 := by
    rintro c rfl
    simp [peer]
  obtain ⟨n,_,t,_,ok⟩ := (law w peer away).completes 0 s live fits
  refine ⟨n,t,?_⟩
  obtain ⟨_,_,_⟩ := u
  simp only [rowAction,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt] at ok
  simp [Machine.runUnits,M.bind_apply,ok]
  rfl

theorem exchange : ExchangeLaw (Enabled (w := w)) := by
  intro a b tail s apart start
  rw [ReadyFor] at start
  obtain ⟨sa,ea,la,fa,ha⟩ := start.1
  obtain ⟨n,t,done⟩ := success la fa ha
  have more := start.2 n t done
  rw [ReadyFor] at more
  obtain ⟨sb,eb,lb,fb,hb⟩ := more.1
  obtain ⟨x,y,hx,hy,reads,writes⟩ := apart
  rw [ea] at hx
  rw [eb] at hy
  cases hx
  cases hy
  have different : a.unit.id ≠ b.unit.id := by
    have h := (writes (b.unit.id+1) List.mem_cons_self).2
    simp [footprint] at h
    exact Ne.symm h
  have left : ∀ c, sa = some c → c.region ≠ b.unit.id+1 := by
    rintro c rfl eq
    exact (writes _ List.mem_cons_self).1 (by simp [footprint,eq])
  have right : ∀ c, sb = some c → c.region ≠ a.unit.id+1 := by
    rintro c rfl eq
    exact reads _ (by simp [footprint,eq]) List.mem_cons_self
  let ax := la w _ left
  let by' := lb w _ right
  obtain ⟨size,kept⟩ := preserved ax right done
  rw [size] at fb
  have equal := fun k => commute ax by' different s fa fb k ha (kept.mp hb)
  refine ⟨?_,equal⟩
  rw [ReadyFor]
  refine ⟨⟨_,eb,lb,fb,kept.mp hb⟩,?_⟩
  intro i mid first
  obtain ⟨same,live⟩ := preserved by' left first
  rw [ReadyFor]
  refine ⟨⟨_,ea,la,by rw [same]; exact fa,live.mpr ha⟩,?_⟩
  intro j endState second
  have run := equal (max i j)
  change Machine.runUnits _ ([a.unit] ++ [b.unit]) s = Machine.runUnits _ ([b.unit] ++ [a.unit]) s at run
  rw [MachineExchange.append,MachineExchange.append,M.bind_apply,M.bind_apply,
    extend (Nat.le_max_left i j) first] at run
  change _ = Machine.runUnits _ [a.unit] mid at run
  rw [extend (Nat.le_max_right i j) second] at run
  cases hit : Machine.runUnits (max i j) [a.unit] s <;> rw [hit] at run <;> try contradiction
  exact (start.2 _ _ hit).2 _ _ run

/-- Track which regions already received a local write. Initialization
evidence from the incoming cut can still be used outside those regions. -/
structure Block (f current : Facts) (size : Nat) (seen : Std.HashSet Nat) (us : List LinkedUnit) where
  actions : List Action
  units : execute actions = us
  ready : ∀ {w} (entry s : State w), f.Holds entry → current.Holds s → s.heap.size = size →
    (∀ c : Addr, c.region ∉ seen → Initialized (some c) entry → Initialized (some c) s) →
    ReadyFor Enabled actions s

def collect (f : Facts) (size : Nat) (seen : Std.HashSet Nat) :
    {current : Facts} → (us : List LinkedUnit) → Rows current us → Option (Block f current size seen us)
  | _, [], .nil => some ⟨[],rfl,fun _ _ _ _ _ _ => trivial⟩
  | current, u :: us, .cons info advance more => do
    let ⟨src,⟨law⟩⟩ ← info.get
    let live : PLift (∀ {w} (entry s : State w), f.Holds entry → current.Holds s →
        (∀ c : Addr, c.region ∉ seen → Initialized (some c) entry → Initialized (some c) s) →
        Initialized src s) ←
      if let some ⟨hit⟩ := current.initialized? src then
        some ⟨fun _ s _ h _ => hit s h⟩
      else do
        let ⟨hit⟩ ← f.initialized? src
        let .isTrue ok := decEq (src.any fun c => seen.contains c.region) false | none
        pure ⟨by
          intro w entry s h _ valid c eq
          have unseen : c.region ∉ seen := by simpa [eq] using ok
          exact valid c unseen (by rw [← eq]; exact hit entry h) c rfl⟩
    if ok : u.id+1 < size then
      let rest ← collect f size (seen.insert (u.id+1)) us more
      return ⟨⟨u,some (footprint u src)⟩ :: rest.actions, congrArg (u :: ·) rest.units, by
        intro w entry s h now eq valid
        rw [ReadyFor]
        refine ⟨⟨src,rfl,law,eq.symm ▸ ok, live.down entry s h now valid⟩,?_⟩
        · intro n t ran
          refine rest.ready entry t h (advance now ran) ((prefixStore ran).1.trans eq) ?_
          intro c unseen active
          simp only [Std.HashSet.mem_insert, not_or] at unseen
          let peer := (src.map Addr.region).getD 0
          have away : ∀ a, src = some a → a.region ≠ peer+1 := by
            rintro a rfl
            simp [peer]
          exact (preserved (law w peer away) (other := some c)
            (by intro a h; cases h; exact fun eq => unseen.1 (beq_iff_eq.mpr eq.symm)) ran).2.mpr (valid c unseen.2 active)⟩
    else none

end EsmSplit.Approaches.Operations.MachineRegionExchange
end
