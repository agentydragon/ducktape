module

import Std.Data.HashSet.Lemmas
import EsmSplit.CoreJS.Footprint.Reachability
import Checker.Host.Preservation
import EsmSplit.CoreJS.Host.HostWriteFilter
import Checker.Machine.ArrayArgument
import Checker.Machine.Derived
import Checker.Machine.Factory
import Checker.Machine.FreshEnum
import Checker.Machine.NestedArray
import Checker.Machine.NullReceiver
public import Checker.Machine.PathArray
public import Checker.Host.Rotation
public import Checker.Projected.Stop

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

structure Advances (ps : List HostPromise) (s : State World.probe) (calls : List LinkedUnit) (row : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  run : ∀ w d n, ticks ≤ n+2 → step (n+2) row (linkState w d s) = .ok .normal (linkState w d next)
  rows : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) (calls ++ [row]) (linkState w d s))
      (Machine.runUnits (n+2) (row :: calls) (linkState w d s))

abbrev Advance (ps : List HostPromise) (s : State World.probe) (call row : LinkedUnit) :=
  Advances ps s [call] row

@[expose] def visibleToCall (keep : Nat → Prop) [DecidablePred keep] (x : HeapNode) : Bool :=
  decide (¬ keep x.addr.region)

theorem visibleRealm {keep : Nat → Prop} [DecidablePred keep] (nonroot : ¬ keep 0) (node : HeapNode)
    (zero : node.addr.region = 0) : visibleToCall keep node = true := by
  simpa [visibleToCall, zero] using nonroot

open CoreJS.Machine in
theorem frameOutside {keep : Nat → Prop} [DecidablePred keep] {r : Nat} {u : LinkedUnit}
    (nonroot : ¬ keep 0) (inside : ¬ keep (u.id+1))
    (roots : (u.env.capture u.stmt.free).nodes.all (visibleToCall keep))
    (supported : MachineScope.supported u.stmt) (hidden : keep r) (n : Nat) (w : World) :
    let A := fun x => visibleToCall keep x = true
    let G := fun g => ¬ keep g
    Away r (fun _ => False) A ∧ Runs G r (u.id+1) ∧
      ReachFrame G r (fun _ => False) [] A (FlowSafe A) (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  let A := fun x => visibleToCall keep x = true
  let G := fun g => ¬ keep g
  have away : Away r (fun _ => False) A := by
    refine ⟨?_,fun _ _ h => h⟩
    intro x allowed eq
    exact (of_decide_eq_true allowed) (eq.symm ▸ hidden)
  refine ⟨away,⟨fun eq => inside (eq.symm ▸ hidden),inside⟩,?_⟩
  have frames := machineFrames (W := w) (G := G) (n+2) away
    (by intro a h; exact decide_eq_true h.2)
    (by intro a h; exact decide_eq_true h.2)
    (by intro i; simp [A,visibleToCall,HeapNode.addr,nonroot])
  let e := u.env.capture u.stmt.free
  have env : Env.Safe A e := List.all_eq_true.mp roots
  have frame := (frames.execute [] (by simp) (.stmt e u.stmt, []) ⟨env,savedRoots_nil⟩).bind
    fun _ safe => safe.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) supported n] at frame
  exact frame

/-- The delayed actions' regions and direct captures depend only on
the linked rows. Keep them when a new action invalidates a heap frame. -/
structure PeerRoots (peers : List LinkedUnit) where
  regions : Std.HashSet Nat
  covers : ∀ u ∈ peers, MachineScope.supported u.stmt ∧ u.id+1 ∈ regions ∧
    ∀ node ∈ (u.env.capture u.stmt.free).nodes, node.addr.region ∈ regions

def PeerRoots.empty : PeerRoots [] := ⟨{},by simp⟩

/-- Return the new direct roots as a worklist for a traversal that has
already expanded the previous peers. The index still covers both words. -/
def PeerRoots.extend? {peers} (roots : PeerRoots peers) (more : List LinkedUnit) :
    Option (PeerRoots (peers ++ more) × List Nat) := do
  if supported : more.all (fun u => MachineScope.supported u.stmt) then
    let direct := fun u : LinkedUnit =>
      (u.id+1) :: (u.env.capture u.stmt.free).nodes.map (fun n => n.addr.region)
    let added := more.flatMap direct
    return (⟨roots.regions.insertMany added,by
      intro u mem
      have keep {r : Nat} (h : r ∈ roots.regions) : r ∈ roots.regions.insertMany added :=
        Std.HashSet.mem_insertMany_list.mpr (.inl h)
      rcases List.mem_append.mp mem with old | new
      · obtain ⟨ok,own,nodes⟩ := roots.covers u old
        exact ⟨ok,keep own,fun n h => keep (nodes n h)⟩
      have add {r : Nat} (h : r ∈ direct u) : r ∈ roots.regions.insertMany added :=
        Std.HashSet.mem_insertMany_list.mpr (.inr (List.contains_iff_mem.mpr
          (List.mem_flatMap.mpr ⟨u,new,h⟩)))
      exact ⟨List.all_eq_true.mp supported u new,add (.head _),
        fun n h => add (.tail _ (List.mem_map.mpr ⟨n,h,rfl⟩))⟩⟩, added)
  none

def PeerRoots.ofList? (peers : List LinkedUnit) : Option (PeerRoots peers) :=
  (PeerRoots.empty.extend? peers).map Prod.fst

/-- A checked envelope of delayed calls. Its complement must include the
destination and all the inputs required by the allocation plan. -/
abbrev ClosedWindow (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe)
    (calls : List LinkedUnit) : Prop :=
  s.region = 0 ∧ accessOk s [] (visibleToCall keep) ∧
    ∀ call ∈ calls, ¬ keep (call.id+1) ∧ (call.env.capture call.stmt.free).nodes.all (visibleToCall keep) ∧
      MachineScope.supported call.stmt

structure AllocationFrame (s : State World.probe) (calls : List LinkedUnit) where
  visible : Std.HashSet Nat
  closed : ClosedWindow (fun r => r ∉ visible) s calls

open MachinePrivateReset in
private def planWindow (ps : List HostPromise) (s : State World.probe) (calls : List LinkedUnit) (row : LinkedUnit)
    {keep : Nat → Prop} [DecidablePred keep] {native : Bool} (plan : MachinePathArray.PlanOn keep s row native)
    (startNative : native → NativeArrayIteration s)
    (promised : native → HostPromise.nativeArrayIteration ∈ ps)
    (ok : ClosedWindow keep s calls) (safe : ¬ keep 0 ∧ keep (row.id+1)) :
    {h : Advances ps s calls row // ClosedWindow keep h.next calls} := by
  have linked (w : World) (d : Display) (h : native = true) :
      NativeArrayIteration (linkState w d s) := by
    obtain ⟨⟨a,atA,pa,ia⟩,⟨b,atB,pb,ib⟩⟩ := startNative h
    exact ⟨⟨a,atA,pa,ia⟩,⟨b,atB,pb,ib⟩⟩
  have away : Away (row.id+1) (fun _ => False) (fun x => visibleToCall keep x = true) := by
    refine ⟨?_,fun _ _ h => h⟩
    intro x allowed eq
    exact (of_decide_eq_true allowed) (eq.symm ▸ safe.2)
  have next : ClosedWindow keep plan.next calls := by
    obtain ⟨_,loc,ran,_⟩ := plan.proof World.probe
    obtain ⟨heap,cells,eq⟩ := loc.inRegion_put (ran [])
    refine ⟨?_,?_,ok.2.2⟩
    · change (linkState World.probe [] plan.next).region = 0
      rw [eq]
    change accessOk (linkState World.probe [] plan.next) [] (visibleToCall keep) = true
    rw [eq]
    exact accessOk_iff.mpr (((accessOk_sound (s := linkState World.probe [] s) ok.2.1).put
      away heap cells).withRegion 0)
  exact ⟨⟨plan.ticks,plan.next,by
    intro w d n enough
    obtain ⟨_,_,ran,replay⟩ := plan.proof w
    exact (replay _ ⟨fun _ _ => ⟨rfl,rfl⟩⟩ (linked w d) _ enough).symm.trans (ran d),by
    intro w hw d n enough
    have start : MachinePathArray.PreservedOn keep s (linkState w d s) :=
      ⟨fun _ _ => ⟨rfl,rfl⟩⟩
    obtain ⟨act,loc,initialRun,replay⟩ := plan.proof w
    have run := (replay _ start (linked w d) _ enough).symm.trans (initialRun d)
    change step (n+2) row _ = _ at run
    rw [cons _ row, M.bind_apply, run]
    have frames := fun u (mem : u ∈ calls) {r} (h : keep r) =>
      frameOutside safe.1 (ok.2.2 u mem).1 (ok.2.2 u mem).2.1 (ok.2.2 u mem).2.2 h n w
    refine replayWindow (G := fun g => ¬ keep g)
      (H := fun t => MachinePathArray.PreservedOn keep s t ∧ (native → NativeArrayIteration t))
      calls loc run ⟨start,linked w d⟩ (fun z h => replay z h.1 h.2 _ enough) ?_
      away (visibleRealm safe.1) (accessOk_sound ok.2.1)
      (by constructor <;> simp [linkState]) ok.1 ?_
    · intro u mem z f t closed before ran
      refine ⟨⟨?_⟩,?_⟩
      · intro r region
        obtain ⟨_,runs,frame⟩ := frames u mem region
        have kept := frame.preserves _ (closed.withRegion (u.id+1)) runs
        obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
        rw [done] at kept
        change Preserves r _ _ mid at kept
        have prev := before.1.kept r region
        exact ⟨kept.cells.trans prev.1,kept.heap.trans prev.2⟩
      intro enabled
      obtain ⟨_,runs,frame⟩ := frames u mem safe.2
      have kept := frame.preserves _ (closed.withRegion (u.id+1)) runs
      obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
      rw [done] at kept
      change Preserves (row.id+1) _ _ mid at kept
      have seals := hw .nativeArrayIteration (promised enabled)
      exact (before.2 enabled).ofProps
        (kept.sealedProps arrayProto (Nat.zero_ne_add_one _) (by rw [seals.1]; simp))
        (kept.sealedProps arrayIteratorProto (Nat.zero_ne_add_one _) (by rw [seals.2]; simp))
    · intro u mem
      exact (frames u mem safe.2).2⟩,next⟩

def planWindow? (ps : List HostPromise) (s : State World.probe) (calls : List LinkedUnit) (row : LinkedUnit)
    {keep : Nat → Prop} [DecidablePred keep] {native : Bool} (finish : Unit → MachinePathArray.PlanOn keep s row native)
    (startNative : native → NativeArrayIteration s)
    (promised : native → HostPromise.nativeArrayIteration ∈ ps)
    (checked : Thunk (Option (PLift (ClosedWindow keep s calls))) := Thunk.mk fun _ =>
      if h : ClosedWindow keep s calls then some ⟨h⟩ else none) :
    Option (Unit → {h : Advances ps s calls row // ClosedWindow keep h.next calls}) := do
  let ⟨ok⟩ ← checked.get
  let .isTrue safe := (inferInstance : Decidable (¬ keep 0 ∧ keep (row.id+1))) | none
  return fun _ => planWindow ps s calls row (finish ()) startNative promised ok safe

/-- Expand each reached region once. Heap and cell rows can have different
bounds, so follow both independently. -/
private partial def followRegions (s : State World.probe) (seen : Std.HashSet Nat) :
    List Nat → Std.HashSet Nat
  | [] => seen
  | r :: rest =>
    if seen.contains r then followRegions s seen rest
    else
      let targets := rowTargets (s.heap[r]?.getD #[])
      let next := (s.cells[r]?.getD #[]).foldl (init := targets) fun acc b =>
        b.nodes.foldl (init := acc) fun out n => out.insert n.addr.region
      followRegions s (seen.insert r) (next.toList ++ rest)

/-- An edge out of the envelope must start in one of the indexed
regions. Check those rows in both stores, including all handed roots. -/
def visibleAccess? (s : State World.probe) (visible : Std.HashSet Nat) :
    Option (PLift (accessOk s [] (visibleToCall (fun r => r ∉ visible)) = true)) := do
  let allowed := visibleToCall (fun r => r ∉ visible)
  let .isTrue ok := (inferInstance : Decidable (
    s.world.handed.all (fun a => allowed (.obj a)) ∧ visible.toList.all (fun r =>
      (s.heap[r]?.getD #[]).all (fun o => o.allNodes allowed) &&
      (s.cells[r]?.getD #[]).all (fun b => b.nodes.all allowed)))) | none
  return ⟨accessOk_iff.mpr (by
    refine ⟨Array.all_eq_true_iff_forall_mem.mp ok.1,by simp,?_⟩
    intro src dst hsrc edge
    have mem : src.addr.region ∈ visible := by simpa [visibleToCall] using hsrc
    have checked := List.all_eq_true.mp ok.2 _ (Std.HashSet.mem_toList.mpr mem)
    rw [Bool.and_eq_true] at checked
    cases edge with
    | @obj a o _ found node =>
      obtain ⟨row,hr,hi⟩ := Option.bind_eq_some_iff.mp found
      have objects := checked.1
      simp only [HeapNode.addr,hr,Option.getD_some] at objects
      have safe := Array.all_eq_true_iff_forall_mem.mp objects o (Array.mem_of_getElem? hi)
      rw [Obj.allNodes_eq] at safe
      exact List.all_eq_true.mp safe _ node
    | @cell a b _ found node =>
      obtain ⟨row,hr,hi⟩ := Option.bind_eq_some_iff.mp found
      have bindings := checked.2
      simp only [HeapNode.addr,hr,Option.getD_some] at bindings
      exact List.all_eq_true.mp
        (Array.all_eq_true_iff_forall_mem.mp bindings b (Array.mem_of_getElem? hi)) _ node)⟩

/-- Recheck the proposed mask against the reached store. The index
supplies only direct roots, never a claim about the store's edges. -/
def PeerRoots.check? {peers} (roots : PeerRoots peers) (s : State World.probe)
    (visible : Std.HashSet Nat) : Option (PLift (ClosedWindow (fun r => r ∉ visible) s peers)) := do
  let keep := fun r => r ∉ visible
  let .isTrue ok := (inferInstance : Decidable (s.region = 0 ∧
    roots.regions.toList.all (fun r => decide (r ∈ visible)))) | none
  let ⟨closed⟩ ← visibleAccess? s visible
  return ⟨ok.1,closed,by
    intro u mem
    obtain ⟨supported,own,nodes⟩ := roots.covers u mem
    have seen {r : Nat} (h : r ∈ roots.regions) : ¬ keep r := by
      exact fun absent => absent (of_decide_eq_true
        (List.all_eq_true.mp ok.2 r (Std.HashSet.mem_toList.mpr h)))
    exact ⟨seen own,List.all_eq_true.mpr fun n h => decide_eq_true (seen (nodes n h)),supported⟩⟩

/-- A failed plan may still leave a usable envelope for an ordinary
declaration. Share both the traversal and its independent closure check. -/
structure Proposal (s : State World.probe) (peers : List LinkedUnit) where
  visible : Std.HashSet Nat
  check : Thunk (Option (PLift (ClosedWindow (fun r => r ∉ visible) s peers)))

/-- Resume a traversal at the same checkpoint. Both inputs are hints.
Only checking the result against the entire index and store can certify it. -/
def PeerRoots.resume {peers} (roots : PeerRoots peers) (s : State World.probe)
    (seen : Std.HashSet Nat) (todo : List Nat) : Proposal s peers :=
  let v := followRegions s seen todo
  ⟨v,Thunk.mk fun _ => roots.check? s v⟩

def PeerRoots.propose {peers} (roots : PeerRoots peers) (s : State World.probe) : Proposal s peers :=
  roots.resume s {} (0 :: roots.regions.toList)

def AllocationFrame.proposal {s peers} (f : AllocationFrame s peers) : Proposal s peers :=
  ⟨f.visible,Thunk.mk fun _ => some ⟨f.closed⟩⟩

/-- Reject impossible initializers before scanning the store and peers.
Include the scalar and projection cases of MachineNestedArray.element?,
even at the root. MachinePathArray also starts with an array. -/
def allocationCandidate : Expr → Bool
  | .arr .. | .obj .. | .func .. | .derived _ _ (.var _) [] _ => true
  | .var .. | .get .. | .unary .. | .binary .. | .cond .. => true
  | e => e.literalValue?.isSome

/-- All ordinary allocations, including nested arrays and objects, use
the same reached-state proof regardless of the number of peers. -/
def prepareAllocation? (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit)
    (row : LinkedUnit) (proposal : Thunk (Option (Proposal s peers)) :=
      Thunk.mk fun _ => (PeerRoots.ofList? peers).map (·.propose s))
    (scope : Option {i : ScopeIndex // i.vars = row.env.vars} := none) :
    Option (Unit → (h : Advances ps s peers row) × AllocationFrame h.next peers) := do
  let .decl _ _ init := row.stmt | none
  guard (allocationCandidate init)
  let ⟨visible,proof⟩ ← proposal.get
  let keep := fun g => g ∉ visible
  if let some finish := MachineNestedArray.prepareOn? keep s row scope <|>
      (MachineDerived.planOn? keep s row).map (fun plan (_ : Unit) => plan) then
    let applyPlan ← planWindow? ps s peers row finish (by simp) (by simp) proof
    return fun _ =>
      let ⟨h,next⟩ := applyPlan ()
      ⟨h,visible,next⟩
  let .isTrue mem := (inferInstance : Decidable (HostPromise.nativeArrayIteration ∈ ps)) | none
  -- GetIterator reads both @@iterator and next. A receiver reached
  -- through a property lookup can alias the prototype even if its
  -- binding is independent of the source array.
  guard (!peers.any (mayStoreKey "next"))
  let ⟨native⟩ ← nativeArrayIteration? s
  let plan ← MachinePathArray.planOn? true keep s row
  let applyPlan ← planWindow? ps s peers row (fun _ => plan) (fun _ => native) (fun _ => mem) proof
  return fun _ =>
    let ⟨h,next⟩ := applyPlan ()
    ⟨h,visible,next⟩

def allocation? (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit)
    (row : LinkedUnit) (proposal : Thunk (Option (Proposal s peers)) :=
      Thunk.mk fun _ => (PeerRoots.ofList? peers).map (·.propose s)) :
    Option ((h : Advances ps s peers row) × AllocationFrame h.next peers) := do
  return (← prepareAllocation? ps s peers row proposal) ()

open MachinePrivateReset MachinePathArray in
private def constructor? (ps : List HostPromise) (s : State World.probe) (row : LinkedUnit) :
    (call : LinkedUnit) → Option (Advance ps s call row)
  | (id,.decl .const x (.new (.prim (.globalRef name) []) [.arr es]),env) => do
    let u : LinkedUnit := (id,.decl .const x (.new (.prim (.globalRef name) []) [.arr es]),env)
    let plan ← MachineNestedArray.plan? id s row
    let args ← MachinePathArray.check? (fun r => privateRegion id r ∧ r ≠ row.id+1) s env false es
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue ok := (inferInstance : Decidable (id+1 ≠ row.id+1 ∧ s.region = 0 ∧
      accessOk s [] (reachable u) ∧ reachable u (.cell dest) ∧
      args.values.all fun v => v.nodes.all (reachable u))) | none
    return ⟨max plan.ticks (args.need+8+args.frames+1+2+6),plan.next,by
      intro w d n enough
      obtain ⟨_,_,ran,replay⟩ := plan.proof w
      exact (replay _ ⟨fun _ _ => ⟨rfl,rfl⟩⟩ (by simp) _ (by omega)).symm.trans (ran d),by
      intro w hw d n enough
      let k := n+2-(8+args.frames+1+2+6)
      have cost : n+2 = k+8+args.frames+1+2+6 := by unfold k; omega
      let effect := MachineArrayArgument.call env x name args.values k (w := w)
      have frames (r : Nat) (region : privateRegion id r) :
          ReachFrame (Region u) r (fun _ => False) [] (Within u) (FlowSafe (Within u)) effect := by
        refine MachineArrayArgument.frame (withinAway (u := u) region.1 (Ne.symm region.2)) ?_ ?_ ?_ ?_ ?_ _
        · intro a h; simpa [Region,Within,reachable,HeapNode.addr] using h.2
        · intro a h; simpa [Region,Within,reachable,HeapNode.addr] using h.2
        · intro i; simp [Within,reachable,HeapNode.addr]
        · intro a hit
          rw [bound] at hit
          cases hit
          exact ok.2.2.2.1
        · exact fun v mem => List.all_eq_true.mp (List.all_eq_true.mp ok.2.2.2.2 v mem)
      have eq (z : State w) (held : PreservedOn (fun r => privateRegion id r ∧ r ≠ row.id+1) s z) :
          step (n+2) u z = CoreJS.inRegion id effect z := by
        rw [cost]
        simp only [step, u, CoreJS.inRegion_result, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
          MachineArrayArgument.reduce args (t := {z with region := id+1}) ⟨held.kept⟩ x name k (by omega),effect]
      have start : Preserved id s (linkState w d s) := ⟨fun _ _ => ⟨rfl,rfl⟩⟩
      obtain ⟨act,loc,initialRun,replay⟩ := plan.proof w
      have run := (replay _ start (by simp) (n+2) (by omega)).symm.trans (initialRun d)
      change step (n+2) row _ = _ at run
      rw [cons _ row, M.bind_apply, run]
      refine replayEffects (G := Region u) (H := Preserved id s) [u] loc run start
        (fun z h => replay z h (by simp) _ (by omega)) ?_ (withinAway (Nat.succ_ne_zero _) ok.1)
        (withinRealm u) (accessOk_sound ok.2.2.1) (by constructor <;> simp [linkState]) ok.2.1 ?_
      · intro v mem z f t closed before ran
        have hu := List.mem_singleton.mp mem
        subst v
        rw [eq z ⟨fun a h => before.kept a h.1⟩] at ran
        constructor
        intro r region
        have kept := (frames r region).preserves _ (closed.withRegion (id+1)) ⟨Ne.symm region.2,Or.inr rfl⟩
        obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
        rw [done] at kept
        change Preserves r _ _ mid at kept
        have old := before.kept r region
        exact ⟨kept.cells.trans old.1,kept.heap.trans old.2⟩
      · intro v mem
        have hu := List.mem_singleton.mp mem
        subst v
        refine ⟨⟨ok.1,Or.inr rfl⟩,effect,frames _ ⟨Nat.succ_ne_zero _, Ne.symm ok.1⟩,?_⟩
        intro z before heap cells
        refine ⟨eq z ⟨fun a h => before.kept a h.1⟩,eq _ ⟨?_⟩⟩
        intro r h
        simp only [State.put, set!_getElem?, Ne.symm h.2, ↓reduceIte]
        exact before.kept r h.1⟩
  | _ => none

def advance? (ps : List HostPromise) (s : State World.probe) (call row : LinkedUnit) (tryAllocation := true) :
    Option (Advance ps s call row) := do
  if let some h := constructor? ps s row call then return h
  if let some h := crossing? s call row then
    return ⟨h.supplier.ticks,h.supplier.mid,fun w d n => h.supplier.run w d (n+2),fun w _ => h.rows w⟩
  if let some plan := MachineNullReceiver.plan? call.id s row <|> MachineFreshEnum.plan? call.id s row then
    return ((← planWindow? ps s [call] row (fun _ => plan) (by simp) (by simp)) ()).val
  guard tryAllocation
  return (← allocation? ps s [call] row).1

end Debundle.Checker.HostRotation
end
