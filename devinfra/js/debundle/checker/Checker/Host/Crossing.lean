module

import Std.Data.HashSet.Lemmas
public import Checker.Host.Footprint
import Checker.Host.Completion
import Checker.Machine.BaseClass
import Checker.Machine.ClosedExpression
public import Checker.Machine.Collection
public import Checker.Machine.Schedule
import Checker.Machine.Freeze
import Checker.Machine.LexicalRead
import Checker.Machine.Symbol
import EsmSplit.CoreJS.Host.HostWriteFilter

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

abbrev Rotation (ps : List HostPromise) (s : State World.probe) (xs ys : List LinkedUnit) :=
  (ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) xs (linkState w d s)) (Machine.runUnits (n+2) ys (linkState w d s)))

structure Across (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit)
    (row : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    step (n+2) row (linkState w d s) = .ok .normal (linkState w d next)
  move : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) (peers ++ [row]) (linkState w d s))
      (Machine.runUnits (n+2) peers (linkState w d next))

/-- Use the same statement driver for a fixed block as for a complete
order. A partial proof only describes the rows the driver finished. -/
private def crossingLaws (ps : List HostPromise) (peers : List LinkedUnit)
    (cross : ∀ s row, Option (Across ps s peers row)) :
    Compose.Laws (fun s row => Across ps s peers row)
      (fun s rows => Rotation ps s (peers ++ rows) (rows ++ peers)) where
  check := cross
  next := fun h => h.next
  empty := fun _ => ⟨0,⟨by simp only [List.append_nil,List.nil_append]; exact fun _ _ _ _ _ => .refl _⟩⟩
  prepend := fun {s row tail} h ⟨cost,⟨rest⟩⟩ =>
    ⟨max h.ticks cost,⟨by
      intro w hw d n enough
      have run := h.run w hw d n (by omega)
      have one := h.move w hw d n (by omega)
      have more := one.bind (fun _ => Machine.runUnits (n+2) tail)
      change SameAt
        ((Machine.runUnits (n+2) (peers ++ [row]) >>= fun _ => Machine.runUnits (n+2) tail) (linkState w d s))
        ((Machine.runUnits (n+2) peers >>= fun _ => Machine.runUnits (n+2) tail) (linkState w d h.next)) at more
      rw [← MachineExchange.append, ← MachineExchange.append, List.append_assoc, List.singleton_append] at more
      apply more.trans
      rw [List.cons_append, cons _ row, M.bind_apply, run]
      exact rest w hw d n (by omega)⟩⟩

private def acrossCall? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe)
    (row : LinkedUnit) (intrinsics : Thunk (Intrinsics ps) := Thunk.mk fun _ => .none)
    (tryAllocation := true) : Option (Across ps s [call] row) := do
  if let some h := advance? ps s call row tryAllocation then
    return ⟨h.ticks,h.next,fun w _ => h.run w,by
      intro w hw d n enough
      have one := h.rows w hw d n enough
      rw [cons _ row, M.bind_apply, h.run w d n enough] at one
      exact one⟩
  let h ← dependentWrite? ps s call intrinsics row
  return ⟨h.ticks,{s.assign h.dest h.value with region := 0},
    fun w hw d n enough => h.step w hw d n enough,
    fun w hw d n enough => writeRows h w hw d n enough []⟩

def series? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe) (rows : List LinkedUnit) :
    Option (Rotation ps s (call :: rows) (rows ++ [call])) := do
    let front := (crossingLaws ps [call] (fun s row => acrossCall? ps call s row)).scan s rows
    let .isTrue done := (inferInstance : Decidable (front.rest = [])) | none
    have same : front.done = rows := by simpa only [done,List.append_nil] using front.split.symm
    return same ▸ front.budget

def class? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineCollection.Declaration ps s u)
  | (id,.decl k x (.cls label self ctor ms),env) => do
    let stable : Option (PLift (MachineClassMembers.SymbolRead (HostPromise.Worlds ps))) :=
      if mem : .intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
        some ⟨fun w hw => (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem).1⟩
      else none
    if ok : LinkedBehavior.inRegion (id+1) env x ∧ ms.all MachineRegion.simpleStatic then
      let ⟨operands⟩ ← MachineClassMembers.operands? stable ms
      let b ← MachineDeclaration.baseClassFor? _ stable s (id,.decl k x (.cls label self ctor ms),env)
      return ⟨⟨b.threshold,b.next,fun w hw d n enough =>
          (b.run n w hw d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩,
        fun w hw => MachineRegion.declaration
          (MachineRegion.Operand.baseClassWith label self ctor (operands w hw _ _) ok.2)
          (fun _ hit => inRegion_owns ok.1 hit) k⟩
    else none
  | _ => none

private def writesBefore (work : Prepared p q) (ps : List HostPromise) (row : LinkedUnit) :=
  writtenBefore ps work.rows.before.full row.id ++ writtenBefore ps work.rows.after.full row.id

def declaration? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (first : LinkedUnit) : Option (MachineCollection.Declaration ps ready first) := do
  if let some ⟨loc⟩ := MachinePrivateReset.ownDeclaration? first then
    if let some budget := MachinePrefix.ordinary? false ready first then
      return ⟨⟨budget.threshold,budget.next,fun w _ d n enough =>
        (budget.run n w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩,fun w _ => loc w⟩
  -- Only laws that rely on the host need the write-filtered premises.
  let ⟨kept,admit⟩ := HostPromise.withoutReads (writesBefore work ps first) ps
  let h ← class? kept ready first <|> MachineCollection.check? kept ready first <|>
    MachineCollection.publish? kept ready (MachineFreeze.check? kept) first <|>
    MachineCollection.publish? kept ready (MachineSymbol.check? kept) first <|>
    MachineCollection.publish? kept ready (MachineClosedExpression.check? kept) first
  return ⟨⟨h.ticks,h.next,fun w hw => h.step w (admit w hw)⟩,fun w hw => h.localStep w (admit w hw)⟩

def peerRegion (peers : List LinkedUnit) (r : Nat) : Bool :=
  r == 0 || peers.any (fun u => u.id+1 == r)

/-- The shared region and the regions of this particular pending window. -/
def peerIndex (peers : List LinkedUnit) : Std.HashSet Nat :=
  Std.HashSet.ofList (0 :: peers.map (fun u => u.id+1))

theorem peerIndex_eq (peers : List LinkedUnit) (r : Nat) :
    decide (r ∈ peerIndex peers) = peerRegion peers r := by
  apply Bool.eq_iff_iff.mpr
  rw [decide_eq_true_eq, peerIndex, Std.HashSet.mem_ofList]
  simp [peerRegion, List.any_eq_true]

def peerNode (peers : List LinkedUnit) (node : HeapNode) : Bool :=
  peerRegion peers node.addr.region

def peerSafe (allowed : HeapNode → Bool) (u : LinkedUnit) : Bool :=
  (u.env.capture u.stmt.free).nodes.all allowed && MachineScope.supported u.stmt

open CoreJS.Machine in
private theorem peerFrame {peers : List LinkedUnit} {u : LinkedUnit} {r : Nat} {R : Addr → Prop}
    (away : Away r R (fun x => peerNode peers x = true))
    (ok : peerSafe (peerNode peers) u) (n : Nat) (w : World) :
    let A := fun x => peerNode peers x = true
    ReachFrame (fun g => peerRegion peers g = true) r R [] A (FlowSafe A)
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  simp only [peerSafe, Bool.and_eq_true] at ok
  let A := fun x => peerNode peers x = true
  have frames := machineFrames (W := w) (G := fun g => peerRegion peers g = true) (n+2) away
    (by intro addr h; exact h.2) (by intro addr h; exact h.2)
    (by intro i; simp [peerNode,peerRegion,HeapNode.addr])
  let e := u.env.capture u.stmt.free
  have env : Env.Safe A e := List.all_eq_true.mp ok.1
  have frame := (frames.execute [] (by simp) (.stmt e u.stmt, []) ⟨env,savedRoots_nil⟩).bind
    fun _ safe => safe.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) ok.2 n] at frame
  exact frame

private def reading? (peers : List LinkedUnit) : (row : LinkedUnit) →
    Option (PLift (∀ w n, Local (row.id+1) (fun c => peerNode peers (.cell c) ≠ true)
      (Machine.execStmt n row.env row.stmt : M w Flow)))
  | (id,.decl kind x e,env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x = true)) | none
    let ⟨arg⟩ ← MachineRegion.checkWith (id+1) (fun c => peerNode peers (.cell c) ≠ true) env e
    return ⟨fun w => MachineRegion.declaration (arg w)
      (fun _ found => LinkedBehavior.inRegion_owns own found) kind⟩
  | _ => none

/-- The peer envelope depends on the delayed rows and their reachable
store. A declaration local to another region preserves that envelope. -/
structure PeerFrame (s : State World.probe) (peers : List LinkedUnit) : Prop where
  scopes : peers.all (peerSafe (peerNode peers))
  closed : accessOk s [] (peerNode peers)

def peerFrame? (s : State World.probe) (peers : List LinkedUnit) (roots : PeerRoots peers) :
    Option (PLift (PeerFrame s peers)) := do
  let ⟨_,closed,scopes⟩ ← roots.check? s (peerIndex peers)
  return ⟨by
    have same : visibleToCall (fun r => r ∉ peerIndex peers) = peerNode peers := by
      funext node
      simpa [visibleToCall,peerNode] using peerIndex_eq peers node.addr.region
    rw [same] at closed
    refine ⟨List.all_eq_true.mpr ?_,closed⟩
    intro u mem
    rw [peerSafe,← same,Bool.and_eq_true]
    exact (scopes u mem).2⟩

def acrossReading? (ps : List HostPromise) (peers : List LinkedUnit)
    (s : State World.probe) (row : LinkedUnit) (frame : Thunk (Option (PLift (PeerFrame s peers)))) :
    Option {h : Across ps s peers row // PeerFrame h.next peers} := do
  let ⟨localStep⟩ ← reading? peers row
  let b ← MachinePrefix.ordinary? false s row
  let .isTrue ok := (inferInstance : Decidable (peerRegion peers (row.id+1) ≠ true ∧ s.region = 0)) | none
  let ⟨checked⟩ ← frame.get
  have run (w : World) (d : Display) (n : Nat) (enough : b.threshold ≤ n+2) :
      step (n+2) row (linkState w d s) = .ok .normal (linkState w d b.next) :=
    (b.run _ w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))
  have away : Away (row.id+1) (fun c => peerNode peers (.cell c) ≠ true)
      (fun x => peerNode peers x = true) := by
    refine ⟨?_,fun _ allowed read => read allowed⟩
    intro x allowed eq
    unfold peerNode at allowed
    exact ok.1 (eq ▸ allowed)
  have next : PeerFrame b.next peers := by
    refine ⟨checked.scopes, ?_⟩
    obtain ⟨heap,cells,eq⟩ := (localStep World.probe (b.threshold+2)).inRegion_put
      (run World.probe [] b.threshold (by omega))
    change accessOk (linkState World.probe [] b.next) [] (peerNode peers) = true
    rw [eq]
    exact accessOk_iff.mpr (((accessOk_sound (s := linkState World.probe [] s) checked.closed).put
      away heap cells).withRegion 0)
  return ⟨⟨b.threshold,b.next,fun w _ => run w,by
    intro w _ d n enough
    refine framedWindow (G := fun g => peerRegion peers g = true) peers (localStep w _)
      (run w d n enough) away (fun _ zero => by simp [peerNode, peerRegion, zero])
      (accessOk_sound checked.closed) (by constructor <;> simp [linkState]) ok.2 ?_
    intro u mem
    have inside : peerRegion peers (u.id+1) = true :=
      by simp only [peerRegion, Bool.or_eq_true]; exact Or.inr (List.any_eq_true.mpr ⟨u,mem,by simp⟩)
    exact ⟨⟨fun eq => ok.1 (eq ▸ inside),inside⟩,
      peerFrame away (List.all_eq_true.mp checked.scopes u mem) n w⟩⟩,next⟩

/-- A declaration can cross peers that read the same bindings. Its value
depends only on `sources`, which are initialized in the reached state. The
peers may read those cells directly, in any operand, but neither their
closures, assignments nor reachable heap may mention them. Everything the
peers run before or after such a read therefore leaves it unchanged. -/
def acrossSharedReads? (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit) :
    (row : LinkedUnit) → Option (Across ps s peers row)
  | (id,.decl kind x e,env) => do
    let sources := (e.free.filterMap (env.vars.lookup ·)).filter (·.region != id+1)
    let allowed := fun node : HeapNode => decide (node.addr.region ≠ id+1 ∧ node ∉ sources.map HeapNode.cell)
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x = true)) | none
    let .isTrue ok := (inferInstance : Decidable (s.region = 0 ∧ (∀ c ∈ sources, c.region ≠ id+1 ∧ c.region ≠ 0) ∧
      (∀ u ∈ peers, u.id+1 ≠ id+1 ∧ u.id+1 ∉ sources.map (·.region)) ∧
      ∀ u ∈ peers, (MachineLexicalRead.checkStmt sources s.cellAt allowed u.env u.stmt).isSome)) | none
    let ⟨arg⟩ ← MachineRegion.checkWith (id+1) (· ∈ sources) env e
    let b ← MachinePrefix.ordinary? false s (id,.decl kind x e,env)
    let .isTrue closed := (inferInstance : Decidable (accessOk s [] allowed = true)) | none
    let run (w : World) (d : Display) (n : Nat) (enough : b.threshold ≤ n+2) :
        step (n+2) (id,.decl kind x e,env) (linkState w d s) = .ok .normal (linkState w d b.next) :=
      (b.run _ w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))
    return ⟨b.threshold,b.next,fun w _ => run w,by
      intro w _ d n enough
      let R := (· ∈ sources)
      let A := fun node => allowed node = true
      let G := fun g => g ∉ sources.map (·.region)
      have away : Away (id+1) R A :=
        ⟨fun _ h => (of_decide_eq_true h).1,fun a h mem => (of_decide_eq_true h).2 (List.mem_map_of_mem mem)⟩
      have fresh (a : Addr) (h : Runs G (id+1) a.region) : A (.obj a) ∧ A (.cell a) :=
        ⟨decide_eq_true ⟨h.1,by simp⟩,decide_eq_true ⟨h.1,fun mem => by
          obtain ⟨c,hc,eq⟩ := List.mem_map.mp mem
          cases eq
          exact h.2 (List.mem_map_of_mem hc)⟩⟩
      have frame {u : LinkedUnit} (mem : u ∈ peers) : MachineLexicalRead.FrameOn G (id+1) R s.cellAt A (FlowSafe A)
          (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
        obtain ⟨⟨reads⟩,_⟩ := Option.isSome_iff_exists.mp (ok.2.2.2 u mem)
        exact MachineLexicalRead.statement away (fun c hc => (ok.2.1 c hc).1) (fun a h => (fresh a h).1)
          (fun a h => (fresh a h).2) (fun _ => decide_eq_true ⟨Ne.symm (Nat.succ_ne_zero _),by simp⟩) reads n
      have active {u : LinkedUnit} (mem : u ∈ peers) : Runs G (id+1) (u.id+1) := ok.2.2.1 u mem
      refine replayEffects (H := MachineLexicalRead.Fixed R s.cellAt) (G := G) (R := R) (A := A) peers
        (MachineRegion.declaration (arg w) (fun _ found => LinkedBehavior.inRegion_owns own found) kind (n+2))
        (run w d n enough) (fun _ _ => rfl) (fun _ _ => rfl) ?_ away
        (fun node zero => decide_eq_true ⟨by omega, fun mem => by
          obtain ⟨c,hc,eq⟩ := List.mem_map.mp mem
          cases eq
          exact (ok.2.1 c hc).2 zero⟩) (accessOk_sound closed)
        (by constructor <;> simp [linkState]) ok.1 fun u mem => ⟨active mem,_,frame mem,fun z fixed heap cells =>
          ⟨?_,?_⟩⟩
      · intro u mem z f t access fixed ran c hc
        obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
        have kept := (frame mem).preserves _ (access.withRegion (u.id+1)) (active mem)
        rw [MachineLexicalRead.during_of (s := {z with region := u.id+1}) fixed,done] at kept
        exact (kept.reads c hc).trans (fixed c hc)
      · unfold step
        rw [CoreJS.inRegion_result,CoreJS.inRegion_result,
          MachineLexicalRead.during_of (s := {z with region := u.id+1}) fixed]
      · unfold step
        have moved := (MachineLexicalRead.Fixed.put (fun c hc => (ok.2.1 c hc).1) z heap cells).mpr fixed
        rw [CoreJS.inRegion_result,CoreJS.inRegion_result,
          MachineLexicalRead.during_of (s := {z.put (id+1) heap cells with region := u.id+1}) moved]⟩
  | _ => none

open MachinePrivateReset in
private def reader? (call : LinkedUnit) : (u : LinkedUnit) →
    Option (PLift (∀ w n, Local (u.id+1) (fun c => ¬ Within call (.cell c))
      (Machine.execStmt n u.env u.stmt : M w Flow)))
  | (id,.decl kind x e,env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x = true)) | none
    let ⟨arg⟩ ← MachineRegion.checkWith (id+1) (fun c => reachable call (.cell c) ≠ true) env e
    return ⟨fun w => MachineRegion.declaration (arg w)
      (fun _ found => LinkedBehavior.inRegion_owns own found) kind⟩
  | _ => none

open MachinePrivateReset in
/-- The shared prefix supplies computed keys. The call can only reach
its own region and roots, and the table reads neither. -/
def computed? (ready : State World.probe) (ps : List HostPromise) (pre : List LinkedUnit)
    (call row : LinkedUnit) :
    Option (Rotation ps ready (pre ++ [call,row]) (pre ++ [row,call])) := do
  guard (row.stmt matches .decl _ _ (.obj _))
  let setup ← MachinePrefix.prefixBudget? ready pre
  let h ← MachineObject.check? setup.next row
  let ⟨loc⟩ ← reader? call row
  let .isTrue ok := (inferInstance : Decidable (call.id+1 ≠ row.id+1 ∧ setup.next.region = 0 ∧
    accessOk setup.next [] (reachable call) ∧ (call.env.capture call.stmt.free).nodes.all (reachable call) ∧
    MachineScope.supported call.stmt)) | none
  return ⟨max setup.threshold h.threshold,⟨by
    intro w _ d n enough
    rw [MachineExchange.append, MachineExchange.append]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    have run := (h.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    change step (n+2) row _ = _ at run
    simp only [M.bind_apply, start, cons _ row, run]
    have away : Away (row.id+1) (fun c => ¬ Within call (.cell c)) (Within call) :=
      ⟨(withinAway (Nat.succ_ne_zero _) ok.1).region,fun _ allowed read => read allowed⟩
    refine framedWindow (G := Region call) [call] (loc w _) run away (withinRealm call)
      (accessOk_sound ok.2.2.1)
      (by constructor <;> simp [linkState]) ok.2.1 ?_
    intro u mem
    obtain rfl := List.mem_singleton.mp mem
    exact ⟨⟨ok.1,Or.inr rfl⟩,privateFrameWith away ok.2.2.2.1 ok.2.2.2.2 n⟩⟩⟩

/-- A declaration with a local execution proof needs no preserved reads.
The same closed envelope that protects allocation plans also frames that
execution, even for declarations outside the allocation grammar. -/
def localWindow? {ps s peers row} (init : MachineCollection.Declaration ps s row)
    (proposal : Proposal s peers) :
    Option ((h : Across ps s peers row) × AllocationFrame h.next peers) := do
  let keep := fun r => r ∉ proposal.visible
  let .isTrue safe := (inferInstance : Decidable (¬ keep 0 ∧ keep (row.id+1))) | none
  let ⟨closed⟩ ← proposal.check.get
  have away : Away (row.id+1) (fun _ => False) (fun x => visibleToCall keep x = true) := by
    refine ⟨?_,fun _ _ h => h⟩
    intro x allowed eq
    exact (of_decide_eq_true allowed) (eq.symm ▸ safe.2)
  let step : Across ps s peers row := ⟨init.ticks,init.next,fun w hw d n => init.step w hw d (n+2),by
    intro w hw d n enough
    refine framedWindow (G := fun g => ¬ keep g) peers (init.localStep w hw _)
      (init.step w hw d _ enough) away (visibleRealm safe.1) (accessOk_sound closed.2.1)
      (by constructor <;> simp [linkState]) closed.1 ?_
    intro u mem
    obtain ⟨inside,roots,supported⟩ := closed.2.2 u mem
    exact (frameOutside safe.1 inside roots supported safe.2 n w).2⟩
  -- A host-dependent declaration may have no proof world at the probe.
  -- Check the successor directly before saving its frame.
  if next : step.next.region = 0 then
    let ⟨access⟩ ← visibleAccess? step.next proposal.visible
    return ⟨step,proposal.visible,next,access,closed.2.2⟩
  none

/-- Keep the pivot and any closures that can reach it out of the
peer envelope. The candidate list is checked against the actual store. -/
def outsideMask (hidden : List Nat) (b : LinkedUnit) (node : HeapNode) : Bool :=
  decide (node.addr.region ∉ hidden) && node.addr.region != b.id+1

def respects (hidden : List Nat) (b u : LinkedUnit) : Bool :=
  decide (u.id+1 ∉ hidden) && u.id != b.id && (u.env.capture u.stmt.free).nodes.all (outsideMask hidden b) &&
    MachineScope.supported u.stmt

open CoreJS.Machine in
private theorem maskedFrame {hidden : List Nat} {b u : LinkedUnit} (nonroot : 0 ∉ hidden)
    (ok : respects hidden b u) (n : Nat) (w : World) :
    let A := fun node => outsideMask hidden b node = true
    let G := fun g => g ∉ hidden
    Runs G (b.id+1) (u.id+1) ∧ ReachFrame G (b.id+1) (fun _ => False) [] A (FlowSafe A)
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  simp only [respects, Bool.and_eq_true, bne_iff_ne] at ok
  let A := fun node => outsideMask hidden b node = true
  let G := fun g => g ∉ hidden
  have away : Away (b.id+1) (fun _ => False) A := by
    refine ⟨?_,fun _ _ h => h⟩
    intro node allowed
    simp only [A,outsideMask,Bool.and_eq_true,bne_iff_ne] at allowed
    exact allowed.2
  have frames := machineFrames (W := w) (G := G) (n+2) away
    (by intro addr h; simp [A,outsideMask,HeapNode.addr,h.1, show addr.region ∉ hidden from h.2])
    (by intro addr h; simp [A,outsideMask,HeapNode.addr,h.1, show addr.region ∉ hidden from h.2])
    (by intro i; simp [A,outsideMask,HeapNode.addr,nonroot])
  let e := u.env.capture u.stmt.free
  have env : Env.Safe A e := List.all_eq_true.mp ok.1.2
  have frame := (frames.execute [] (by simp) (.stmt e u.stmt, []) ⟨env,savedRoots_nil⟩).bind
    fun _ safe => safe.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) ok.2 n] at frame
  exact ⟨⟨by simpa using ok.1.1.2,by simpa [G] using ok.1.1.1⟩,frame⟩

theorem maskedWindow {hidden : List Nat} {first : LinkedUnit} {s t : State w} {n : Nat}
    (nonroot : 0 ∉ hidden) (peers : List LinkedUnit)
    (loc : Local (first.id+1) (fun _ => False) (Machine.execStmt (n+2) first.env first.stmt : M w Flow))
    (init : step (n+2) first s = .ok .normal t)
    (closed : accessOk s [] (outsideMask hidden first)) (ok : peers.all (respects hidden first))
    (roots : CheckpointRoots (fun node => outsideMask hidden first node = true) s) (root : s.region = 0) :
    SameAt (Machine.runUnits (n+2) (peers ++ [first]) s) (Machine.runUnits (n+2) peers t) := by
  refine framedWindow (G := fun g => g ∉ hidden) peers loc init ?_
    (fun _ zero => by simp [outsideMask, zero, nonroot]) (accessOk_sound closed)
    roots root (fun u mem => maskedFrame nonroot (List.all_eq_true.mp ok u mem) n w)
  refine ⟨?_,fun _ _ impossible => impossible⟩
  intro node allowed
  simp only [outsideMask,Bool.and_eq_true,bne_iff_ne] at allowed
  exact allowed.2

/-- Hide every region whose contents can reach the destination, checking
the transitive closure against the current store and every delayed action.
This also covers closures held through an arbitrary chain of aliases. -/
private def privateStep? (ps : List HostPromise)
    (s : State World.probe) (pending : List LinkedUnit) (row : LinkedUnit)
    (init : MachineCollection.Declaration ps s row) (roots : PeerRoots pending)
    (away : row.id+1 ∉ roots.regions) : Option (Across ps s pending row) := do
  let hidden ← observerClosure? s (row.id+1)
  let .isTrue ok := (inferInstance : Decidable (0 ∉ hidden ∧ hidden.all (fun r => decide (r ∉ roots.regions)) ∧
    accessOk s [] (outsideMask hidden row) ∧ s.region = 0)) | none
  have safe : pending.all (respects hidden row) := by
    have clear {r : Nat} (mem : r ∈ roots.regions) : r ∉ hidden ∧ r ≠ row.id+1 := by
      exact ⟨fun h => (of_decide_eq_true (List.all_eq_true.mp ok.2.1 r h)) mem,
        fun eq => away (eq ▸ mem)⟩
    refine List.all_eq_true.mpr ?_
    intro u mem
    obtain ⟨supported,own,nodes⟩ := roots.covers u mem
    simp only [respects,outsideMask,Bool.and_eq_true,decide_eq_true_eq,bne_iff_ne,List.all_eq_true]
    exact ⟨⟨⟨(clear own).1,by simpa using (clear own).2⟩,fun n h => clear (nodes n h)⟩,supported⟩
  return ⟨init.ticks, init.next, fun w hw d n => init.step w hw d (n+2), by
    intro w hw d n enough
    exact maskedWindow (hidden := hidden) ok.1 pending (init.localStep w hw _)
      (init.step w hw d _ enough) ok.2.2.1 safe (by constructor <;> simp [linkState]) ok.2.2.2⟩

@[expose] def Advances.across {ps s peers row} (h : Advances ps s peers row) : Across ps s peers row :=
  ⟨h.ticks, h.next, fun w _ => h.run w, by
    intro w hw d n enough
    have move := h.rows w hw d n enough
    rw [cons _ row, M.bind_apply, h.run w d n enough] at move
    exact move⟩

/-- A delayed action stays in the residual word. A later action can
advance only if it commutes with the entire word at the reached state. A
caller that has already compared footprints with its own envelope passes
`tryAllocation := false`. -/
def commute? (work : Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (pending : List LinkedUnit) (row : LinkedUnit)
    (scopes : Thunk (Option (PeerRoots pending)) := Thunk.mk fun _ => PeerRoots.ofList? pending)
    (tryAllocation := true)
    (declaration : Thunk (Option (MachineCollection.Declaration ps s row)) :=
      Thunk.mk fun _ => declaration? work ps s row) :
    Option (Across ps s pending row) := do
  if tryAllocation then
    if let some h := summarized? ps s pending row scopes then return h.across
  let single : (xs : List LinkedUnit) → Option (Across ps s xs row)
    | [call] => acrossCall? ps call s row (Thunk.mk fun _ =>
        let ⟨kept,admit⟩ := HostPromise.withoutReads (writesBefore work ps row) ps
        ⟨HostPromise.intrinsics kept,fun w hw => HostPromise.intrinsics_worlds (admit w hw)⟩) tryAllocation
    | _ => none
  if let some a := single pending then return a
  -- Both declaration frames start at the same checkpoint, even when the
  -- intervening reading rule fails. A direct capture defeats either frame:
  -- masking additional regions can only exclude more nodes.
  let roots ← scopes.get
  let init := declaration.get.bind fun h =>
    if ok : s.region = 0 ∧ row.id+1 ∉ roots.regions then
      some (h, PLift.up ok)
    else none
  if let some (h, proof) := init then
    if closed : accessOk s [] (outsideRegion (row.id+1)) then
      return ⟨h.ticks,h.next,fun w hw d n => h.step w hw d (n+2),fun w hw d n enough =>
        window pending (h.localStep w hw _) (h.step w hw d _ enough) (accessOk_outsideRegion closed)
          (initial _ _ _ _) proof.down.1 (by
            refine List.all_eq_true.mpr ?_
            intro u mem
            obtain ⟨supported,own,nodes⟩ := roots.covers u mem
            have clear {r : Nat} (h : r ∈ roots.regions) : r ≠ row.id+1 :=
              fun eq => proof.down.2 (eq ▸ h)
            simp only [MachinePrivateReset.safe,outsideRegion,Bool.and_eq_true,bne_iff_ne,List.all_eq_true]
            exact ⟨⟨clear own,fun n h => clear (nodes n h)⟩,supported⟩)⟩
  if let some ⟨a,_⟩ := acrossReading? ps pending s row (Thunk.mk fun _ => peerFrame? s pending roots) then return a
  if let some (h, proof) := init then
    if let some a := privateStep? ps s pending row h roots proof.down.2 then return a
  if let some a := acrossSharedReads? ps s pending row then return a
  -- A single peer already used the same frame in acrossCall?.
  guard (tryAllocation && pending.length != 1)
  return (← allocation? ps s pending row (Thunk.mk fun _ => some (roots.propose s))).1.across

end Debundle.Checker.HostRotation
end
