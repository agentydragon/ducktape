module

public import Operations.Host.Rotation
public import Operations.Machine.ArgumentFrame
public import Operations.Machine.ArrayArgument
public import Operations.Machine.BaseClass
public import Operations.Machine.Collection
public import Operations.Machine.Derived
public import Operations.Machine.Division
public import Operations.Machine.EnumDeclaration
public import Operations.Machine.Factory
public import Operations.Machine.Freeze
public import Operations.Machine.FreshEnum
public import Operations.Machine.NestedArray
public import Operations.Machine.NullReceiver
public import Operations.Machine.PathArray
public import Operations.Machine.PathRecord
public import Operations.Machine.Schedule
public import Operations.Machine.Symbol
public import EsmSplit.CoreJS.Host.HostWriteFilter
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

/-- Compare every visible exit, retaining the complete state when a
continuation can run. This makes no demand on exhausted budgets. -/
structure SameAt (a b : Res w Unit) : Prop where
  normal : ∀ t, a = .ok () t ↔ b = .ok () t
  visible : ∀ exit obs, Observes a exit obs ↔ Observes b exit obs

theorem SameAt.refl (a : Res w Unit) : SameAt a a :=
  ⟨fun _ => Iff.rfl,fun _ _ => Iff.rfl⟩

theorem SameAt.bind (h : SameAt a b) (k : Unit → M w Unit) : SameAt (a.bindM k) (b.bindM k) := by
  cases a with
  | ok _ t =>
    rw [(h.normal t).mp rfl]
    exact .refl _
  | _ =>
    cases b with
    | ok _ t => cases (h.normal t).mpr rfl
    | _ => exact h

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

/-- Returning from a peer maintains the hypotheses for the rest of the
window. This includes reactions scheduled by this peer and earlier ones. -/
theorem peerReturned {R : Addr → Prop} {s t : State w} {id r : Nat} {effect : M w Flow} {flow : Flow}
    {A : HeapNode → Prop} {G : Nat → Prop} (active : Runs G r (id+1))
    (frame : ReachFrame G r R [] A (FlowSafe A) effect)
    (access : Access [] A s) (roots : CheckpointRoots A s)
    (ran : CoreJS.inRegion id effect s = .ok flow t) :
    Access [] A t ∧ CheckpointRoots A t ∧ t.region = 0 := by
  have graph := frame.accessible _ (access.withRegion _) active
  have kept := frame.checkpoint _ (access.withRegion _) active ⟨roots.queued, roots.errors⟩
  obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
  rw [done] at graph kept
  change CheckpointRoots A mid at kept
  exact ⟨graph.2.withRegion 0,⟨kept.queued,kept.errors⟩,rfl⟩

/-- Move a returning local declaration from the end to the start of
a window. Only a returning peer reaches the rest of the window. -/
theorem replayEffects {H : State w → Prop} {act : M w Flow} {R : Addr → Prop} {A : HeapNode → Prop} {G : Nat → Prop} {s t : State w} {first : LinkedUnit} {n : Nat} (pre : List LinkedUnit)
    (loc : Local (first.id+1) R act)
    (init : step (n+2) first s = .ok .normal t)
    (start : H s)
    (same : ∀ z, H z → CoreJS.inRegion first.id act z = step (n+2) first z)
    (keep : ∀ u ∈ pre, ∀ z f z', Access [] A z → H z → step (n+2) u z = .ok f z' → H z')
    (away : Away (first.id+1) R A) (access : Access [] A s)
    (roots : CheckpointRoots A s)
    (root : s.region = 0) (ok : ∀ u ∈ pre, Runs G (first.id+1) (u.id+1) ∧
      ∃ effect : M w Flow, ReachFrame G (first.id+1) R [] A (FlowSafe A) effect ∧
        ∀ z, H z → ∀ heap cells, step (n+2) u z = CoreJS.inRegion u.id effect z ∧
          step (n+2) u (z.put (first.id+1) heap cells) =
            CoreJS.inRegion u.id effect (z.put (first.id+1) heap cells)) :
    SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t) := by
  induction pre generalizing s t with
  | nil =>
    simp only [List.nil_append, cons, M.bind_apply, init]
    exact .refl _
  | cons u pre ih =>
    obtain ⟨active,effect,frame,acts⟩ := ok u (by simp)
    have ranAct := (same s start).trans init
    obtain ⟨heap,cells,eq⟩ := loc.inRegion_put ranAct
    have sameRegion : t = s.put (first.id+1) heap cells := by
      rw [eq]
      cases s
      simp only [State.put] at root ⊢
      subst_vars
      rfl
    clear eq
    subst t
    rw [List.cons_append,cons,cons _ u]
    obtain ⟨early,late⟩ := acts s start heap cells
    rw [M.bind_apply,M.bind_apply,early,late,← M.bind_apply,← M.bind_apply]
    by_cases stop : (CoreJS.inRegion u.id effect s).Abrupt
    · have same := MachinePrivateReset.observeEffect away access active frame heap cells roots
      have moved : (CoreJS.inRegion u.id effect (s.put (first.id+1) heap cells)).Abrupt := by
        rw [(frame.framesAt _ (access.withRegion _) active).inRegion_replace]
        cases ran : CoreJS.inRegion u.id effect s <;>
          rw [ran] at stop <;> exact stop
      rw [M.bind_abrupt stop,M.bind_abrupt moved]
      have gone : ∀ {r : Res w Flow}, r.Abrupt → ∀ t, Res.abruptAs r ≠ .ok () t := by
        intro r failed t
        cases r <;> first | contradiction | exact fun eq => by cases eq
      exact ⟨fun t => iff_of_false (gone stop t) (gone moved t), same⟩
    · cases ran : CoreJS.inRegion u.id effect s with
      | ok f out =>
        have moved : CoreJS.inRegion u.id effect (s.put (first.id+1) heap cells) =
            .ok f (out.put (first.id+1) heap cells) := by
          have same := (frame.framesAt _ (access.withRegion _) active).inRegion_replace heap cells
          rw [ran] at same
          rw [CoreJS.inRegion_result] at same ⊢
          exact same
        obtain ⟨out',before,after⟩ := local_frame_inRegion_commuteOn
          (i := first.id) (j := u.id) (P := Access [] A) loc
          (fun _ a => frame.framesAt _ (a.withRegion _) active)
          s access _ _ _ _ ranAct moved
        have nextH := keep u (by simp) _ _ _ access start (early.trans ran)
        rw [show out' = out from (Res.ok.inj (before.symm.trans ran)).2, same _ nextH] at after
        obtain ⟨graph,kept,next⟩ := peerReturned active frame access roots ran
        simp only [M.bind_apply,ran,moved]
        exact ih after nextH (fun v mem => keep v (by simp [mem])) graph kept next
          fun v mem => ok v (by simp [mem])
      | _ => rw [ran] at stop; exact (stop trivial).elim

theorem replayWindow {H : State w → Prop} {act : M w Flow} {R : Addr → Prop} {A : HeapNode → Prop} {G : Nat → Prop} {s t : State w} {first : LinkedUnit} {n : Nat} (pre : List LinkedUnit)
    (loc : Local (first.id+1) R act)
    (init : step (n+2) first s = .ok .normal t)
    (start : H s)
    (same : ∀ z, H z → CoreJS.inRegion first.id act z = step (n+2) first z)
    (keep : ∀ u ∈ pre, ∀ z f z', Access [] A z → H z → step (n+2) u z = .ok f z' → H z')
    (away : Away (first.id+1) R A) (access : Access [] A s)
    (roots : CheckpointRoots A s)
    (root : s.region = 0) (ok : ∀ u ∈ pre, Runs G (first.id+1) (u.id+1) ∧
      ReachFrame G (first.id+1) R [] A (FlowSafe A)
        (Machine.execStmt (n+2) u.env u.stmt : M w Flow)) :
    SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t) := by
  refine replayEffects (G := G) pre loc init start same keep away access roots root ?_
  intro u mem
  exact ⟨(ok u mem).1,_,(ok u mem).2,fun _ _ _ _ => ⟨rfl,rfl⟩⟩

theorem framedWindow {R : Addr → Prop} {A : HeapNode → Prop} {G : Nat → Prop} {s t : State w} {first : LinkedUnit} {n : Nat} (pre : List LinkedUnit)
    (loc : Local (first.id+1) R (Machine.execStmt (n+2) first.env first.stmt : M w Flow))
    (init : step (n+2) first s = .ok .normal t)
    (away : Away (first.id+1) R A) (access : Access [] A s)
    (roots : CheckpointRoots A s)
    (root : s.region = 0) (ok : ∀ u ∈ pre, Runs G (first.id+1) (u.id+1) ∧
      ReachFrame G (first.id+1) R [] A (FlowSafe A)
        (Machine.execStmt (n+2) u.env u.stmt : M w Flow)) :
    SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t) := by
  exact replayWindow (H := fun _ => True) pre loc init trivial (fun _ _ => rfl)
    (fun _ _ _ _ _ _ _ _ => trivial) away access roots root ok

private def unrelated (r : Nat) (src : Addr) (u : LinkedUnit) : Bool :=
  u.id+1 != r && u.id+1 != src.region && MachineScope.supported u.stmt &&
    (u.env.capture u.stmt.free).nodes.all (readArgumentAllowed r src)

/-- The actual prologue may run arbitrary functions. On its normal path
protect the source and the alias row, including roots held by queued jobs. -/
private theorem beforeAlias {r : Nat} {src : Addr} {pre : List LinkedUnit} {s t : State w} {n : Nat}
    (nz : r ≠ 0) (ok : pre.all (unrelated r src))
    (access : Access [] (ArgumentEnvelope r src) s) (roots : CheckpointRoots (ArgumentEnvelope r src) s)
    (root : s.region = 0) (ran : Machine.runUnits (n+2) pre s = .ok () t) :
    Access [] (ArgumentEnvelope r src) t ∧ CheckpointRoots (ArgumentEnvelope r src) t ∧
      t.region = 0 ∧ t.cellAt src = s.cellAt src := by
  induction pre generalizing s with
  | nil =>
    cases ran
    exact ⟨access,roots,root,rfl⟩
  | cons u rest ih =>
    rw [List.all_cons,Bool.and_eq_true] at ok
    have ⟨safe,tail⟩ := ok
    simp only [unrelated, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at safe
    let e := u.env.capture u.stmt.free
    have env : Env.Safe (ArgumentEnvelope r src) e := safe.2
    have fresh := ArgumentEnvelope.fresh r src
    have frames := Machine.machineFrames (W := w) (n+2) ArgumentEnvelope.away
      (fun a h => (fresh a h).1) (fun a h => (fresh a h).2) (ArgumentEnvelope.intrinsic src nz)
    have frame := ((frames.execute [] (by simp) (.stmt e u.stmt, []) ⟨env,Machine.savedRoots_nil⟩).bind
      fun _ h => h.flow_frame)
    change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
    unfold e at frame
    rw [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) safe.1.2 n] at frame
    have active : Runs (· ≠ src.region) r (u.id+1) := safe.1.1
    obtain ⟨f,out,first,done⟩ := bind_ok ran
    obtain ⟨graph,kept,zero⟩ := peerReturned active frame access roots first
    obtain ⟨ok,queue,last,next⟩ := ih tail graph kept zero done
    obtain ⟨mid,hit,rfl⟩ := inRegion_ok_state first
    have fixed := frame.preserves _ (access.withRegion _) active
    rw [hit] at fixed
    exact ⟨ok,queue,last,next.trans (fixed.reads src rfl)⟩

/-- Moving a var alias of the first argument across the call. The source
cell is fixed but its value can point into the callee's mutable heap. -/
theorem firstArgument {i j : Nat} {env other : Env} {fn x name y : Name} {tail : List Expr}
    {s : State w} {v : Val} {a : Addr} {binding : Binding}
    (row : ArgumentAlias (i+1) other name y)
    (outside : row.source.region ≠ i+1) (dest : Writable s row.dest)
    (cell : s.cellAt row.source = some binding) (value : binding.value = some v)
    (safe : SafeVal (ArgumentEnvelope (i+1) row.source) v)
    (access : Access [] (ArgumentEnvelope (i+1) row.source) s)
    (roots : CheckpointRoots (ArgumentEnvelope (i+1) row.source) s) (root : s.region = 0)
    (active : Runs (· ≠ row.source.region) (i+1) (j+1))
    (found : env.vars.lookup fn = some a) (allowed : ArgumentEnvelope (i+1) row.source (.cell a))
    (arg : env.vars.lookup x = some row.source) (args : MachineScope.Args tail)
    (scope : Env.Safe (ArgumentEnvelope (i+1) row.source) (env.capture (freeExprs tail))) (n : Nat) :
    let call : LinkedUnit := (j,.expr (.call (.var fn) (.var x :: tail)),env)
    let save : LinkedUnit := (i,.decl .var name (.var y),other)
    SameAt (Machine.runUnits (n+8) [call,save] s) (Machine.runUnits (n+8) [save,call] s) := by
  intro call save
  have init : ∃ t, step (n+8) save s = .ok .normal t := by
    obtain ⟨old,live⟩ := dest
    have read := ArgumentRead.of_cell (s := {s with region := i+1}) row.read outside cell value
    have run : Machine.execStmt (n+8) other (.decl .var name (.var y)) {s with region := i+1} =
        .ok .normal ({s with region := i+1}.assign row.dest v) := by
      rw [SharedPrefix.aliasInitializer read.live]
      have h : ({s with region := i+1}).cellAt row.dest = some ⟨some old,true⟩ := live
      simp only [beq_self_eq_true, ↓reduceIte,writeVar,row.write,M.bind_apply,getState,h]
      rfl
    exact ⟨_,inRegion_of (s := s) (id := i) run⟩
  obtain ⟨t,done⟩ := init
  let act := MachineReadArgument.effect (w := w) env fn v tail n
  have frame := MachineReadArgument.effect_frame (w := w) (Nat.succ_ne_zero _) found allowed safe scope n
  have same (z : State w) (hz : z.cellAt row.source = some binding) :
      step (n+8) call z = CoreJS.inRegion j act z := by
    have read := ArgumentRead.of_cell (s := {z with region := j+1}) arg outside hz value
    unfold step call
    rw [CoreJS.inRegion_result,CoreJS.inRegion_result]
    simp only [LinkedUnit.id,LinkedUnit.stmt,LinkedUnit.env,
      MachineReadArgument.statement_effect found read.live args, act]
  rw [cons _ save,M.bind_apply,done]
  refine replayEffects (H := fun z => z.cellAt row.source = some binding)
    (G := (· ≠ row.source.region)) (first := save) (n := n+6) [call]
    (MachineReadArgument.alias_local (kind := .var) row n) done cell (fun _ _ => rfl) ?_
    ArgumentEnvelope.away access roots root ?_
  · intro u mem z f z' acc hz ran
    obtain rfl := List.mem_singleton.mp mem
    rw [same z hz] at ran
    obtain ⟨mid,ok,rfl⟩ := inRegion_ok_state ran
    have kept := frame.preserves _ (acc.withRegion _) active
    rw [show MachineReadArgument.effect env fn v tail n _ = _ from ok] at kept
    exact (kept.reads _ rfl).trans hz
  · intro u mem
    obtain rfl := List.mem_singleton.mp mem
    refine ⟨active,act,frame,fun z hz heap cells => ⟨same z hz,same _ ?_⟩⟩
    rw [State.cellAt_put,ite_eq_right outside]
    exact hz

theorem window {s t : State w} {first : LinkedUnit} {n : Nat} (pre : List LinkedUnit)
    (loc : Local (first.id+1) (fun _ => False) (Machine.execStmt (n+2) first.env first.stmt : M w Flow))
    (init : step (n+2) first s = .ok .normal t)
    (access : Access [] (Outside (first.id+1)) s)
    (roots : CheckpointRoots (Outside (first.id+1)) s)
    (root : s.region = 0) (ok : pre.all (MachinePrivateReset.safe (first.id+1))) :
    SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t) := by
  refine framedWindow (G := fun _ => True) pre loc init ?_ access roots root ?_
  · exact ⟨by intro node h; cases node <;> first | exact h | exact h.1,fun _ _ h => h⟩
  intro u mem
  have safe := List.all_eq_true.mp ok u mem
  refine ⟨?_,MachinePrivateReset.statementFrame (Nat.succ_ne_zero _) safe n⟩
  simp only [MachinePrivateReset.safe,Bool.and_eq_true,bne_iff_ne] at safe
  exact ⟨safe.1.1,trivial⟩

/-- One private declaration can cross a lookup that might stop. Only
the returning branch continues with a common post-state. -/
theorem Crossing.rows {s call first} (h : Crossing s call first) (w : World) (d : Display)
    (n : Nat) (enough : h.supplier.ticks ≤ n+2) :
    SameAt (Machine.runUnits (n+2) [call,first] (linkState w d s))
      (Machine.runUnits (n+2) [first,call] (linkState w d s)) := by
  have init := h.supplier.run w d _ enough
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨moved,same⟩ := h.stopped enough stop
    rw [cons, M.bind_abrupt stop, cons, M.bind_apply, init]
    change SameAt _ (Machine.runUnits (n+2) [call] (linkState w d h.supplier.mid))
    rw [cons, M.bind_abrupt moved]
    have gone : ∀ {r : Res w Flow}, r.Abrupt → ∀ t, Res.abruptAs r ≠ .ok () t := by
      intro r failed t
      cases r <;> first | contradiction | exact fun eq => by cases eq
    exact ⟨fun t => iff_of_false (gone stop t) (gone moved t), same⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow out =>
      obtain ⟨mid,firstRun,moved⟩ := h.supply enough ran
      simp only [cons, M.bind_apply, ran, firstRun, init, moved]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

theorem Checked.rows {s call first read} (h : Checked ps s call first read) (w : World) (hw : HostPromise.Worlds ps w) (d : Display)
    (n : Nat) (enough : max h.supplier.ticks h.dependent.ticks ≤ n+2) :
    SameAt (Machine.runUnits (n+2) [call,first,read] (linkState w d s))
      (Machine.runUnits (n+2) [first,read,call] (linkState w d s)) := by
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨left,right,visible⟩ := h.abrupt hw enough stop []
    exact ⟨fun t => iff_of_false (fun eq => by rw [eq] at left; exact left)
      (fun eq => by rw [eq] at right; exact right),visible⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow t =>
      rw [h.returned hw enough ran []]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

theorem SameAt.symm (h : SameAt a b) : SameAt b a :=
  ⟨fun _ => (h.normal _).symm,fun _ _ => (h.visible _ _).symm⟩

theorem SameAt.trans {c : Res w Unit} (ab : SameAt a b) (bc : SameAt b c) : SameAt a c :=
  ⟨fun t => (ab.normal t).trans (bc.normal t),
   fun exit obs => (ab.visible exit obs).trans (bc.visible exit obs)⟩

open RecordRotation

/-- Move the current declaration ahead of the peer, leaving the reached
state for the remaining crossings. -/
theorem writeRows {s call row} (h : DependentWrite ps s call row)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat)
    (enough : h.ticks ≤ n+2) (tail : List LinkedUnit) :
    SameAt (Machine.runUnits (n+2) (call :: row :: tail) (linkState w d s))
      (Machine.runUnits (n+2) (call :: tail)
        (linkState w d {s.assign h.dest h.value with region := 0})) := by
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨heap,cells,eq⟩ := assigned (linkState w d s) h.dest h.value
    obtain ⟨moved,one⟩ := acrossPut h.nz
      (accessOk_outsideRegion (s := linkState w d s) h.closed)
      h.safe heap cells (initial _ _ _ _) stop
    rw [← eq] at moved one
    let mid := linkState w d {s.assign h.dest h.value with region := 0}
    have late : (step (n+2) call mid).Abrupt := moved
    rw [cons, M.bind_abrupt stop, cons, M.bind_abrupt late]
    have gone : ∀ {r : Res w Flow}, r.Abrupt → ∀ t, Res.abruptAs r ≠ .ok () t := by
      intro r failed t
      cases r <;> first | contradiction | exact fun eq => by cases eq
    exact ⟨fun t => iff_of_false (gone stop t) (gone late t), one⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow out =>
      obtain ⟨mid,early,replay,late⟩ := h.transfer w hw d n flow out enough ran
      have write := h.step w hw d n enough
      have eq := (Res.ok.inj (early.symm.trans write)).2
      subst mid
      change step (n+2) call (linkState w d {s.assign h.dest h.value with region := 0}) = _ at replay
      change step (n+2) row out = _ at late
      simp only [cons, M.bind_apply, ran, replay, late]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

structure Advances (ps : List HostPromise) (s : State World.probe) (calls : List LinkedUnit) (row : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  run : ∀ w d n, ticks ≤ n+2 → step (n+2) row (linkState w d s) = .ok .normal (linkState w d next)
  rows : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) (calls ++ [row]) (linkState w d s))
      (Machine.runUnits (n+2) (row :: calls) (linkState w d s))

private abbrev Advance (ps : List HostPromise) (s : State World.probe) (call row : LinkedUnit) :=
  Advances ps s [call] row

private def visibleToCall (keep : Nat → Prop) [DecidablePred keep] (x : HeapNode) : Bool :=
  decide (¬ keep x.addr.region)

open CoreJS.Machine in
private theorem frameOutside {keep : Nat → Prop} [DecidablePred keep] {r : Nat} {u : LinkedUnit}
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

open MachinePrivateReset in
def planWindow? (ps : List HostPromise) (s : State World.probe) (calls : List LinkedUnit) (row : LinkedUnit)
    {keep : Nat → Prop} [DecidablePred keep] {native : Bool} (plan : MachinePathArray.PlanOn keep s row native)
    (startNative : native → NativeArrayIteration s)
    (promised : native → HostPromise.nativeArrayIteration ∈ ps) :
    Option (Advances ps s calls row) := do
  have linked (w : World) (d : Display) (h : native = true) :
      NativeArrayIteration (linkState w d s) := by
    obtain ⟨⟨a,atA,pa,ia⟩,⟨b,atB,pb,ib⟩⟩ := startNative h
    exact ⟨⟨a,atA,pa,ia⟩,⟨b,atB,pb,ib⟩⟩
  let .isTrue ok := (inferInstance : Decidable (s.region = 0 ∧ accessOk s [] (visibleToCall keep) ∧
    ∀ call ∈ calls, ¬ keep (call.id+1) ∧ (call.env.capture call.stmt.free).nodes.all (visibleToCall keep) ∧
    MachineScope.supported call.stmt)) | none
  let .isTrue safe := (inferInstance : Decidable (¬ keep 0 ∧ keep (row.id+1))) | none
  return ⟨plan.ticks,plan.next,by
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
    have away : Away (row.id+1) (fun _ => False) (fun x => visibleToCall keep x = true) := by
      refine ⟨?_,fun _ _ h => h⟩
      intro x allowed eq
      exact (of_decide_eq_true allowed) (eq.symm ▸ safe.2)
    refine replayWindow (G := fun g => ¬ keep g)
      (H := fun t => MachinePathArray.PreservedOn keep s t ∧ (native → NativeArrayIteration t))
      calls loc run ⟨start,linked w d⟩ (fun z h => replay z h.1 h.2 _ enough) ?_
      away (accessOk_sound ok.2.1)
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
      exact (frames u mem safe.2).2⟩

private def planAdvance? (ps : List HostPromise) (s : State World.probe) (call row : LinkedUnit)
    {keep : Nat → Prop} [DecidablePred keep] {native : Bool} (plan : MachinePathArray.PlanOn keep s row native)
    (startNative : native → NativeArrayIteration s)
    (promised : native → HostPromise.nativeArrayIteration ∈ ps) :
    Option (Advance ps s call row) :=
  planWindow? ps s [call] row plan startNative promised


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
        (accessOk_sound ok.2.2.1) (by constructor <;> simp [linkState]) ok.2.1 ?_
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

private def advance? (ps : List HostPromise) (s : State World.probe) (call row : LinkedUnit) :
    Option (Advance ps s call row) := do
  if let some h := constructor? ps s row call then return h
  if let some h := crossing? s call row then
    return ⟨h.supplier.ticks,h.supplier.mid,fun w d n => h.supplier.run w d (n+2),fun w _ => h.rows w⟩
  if let some plan := MachinePathArray.plan? call.id s row <|> MachinePathRecord.plan? call.id s row <|>
      MachineNestedArray.plan? call.id s row <|> MachineNullReceiver.plan? call.id s row <|>
      MachineFreshEnum.plan? call.id s row <|> MachineDerived.plan? call.id s row then
    if let some moved := planAdvance? ps s call row plan (by simp) (by simp) then return moved
  let protectedRegions := (row.id+1) :: (row.env.capture row.stmt.free).nodes.map (·.addr.region)
  if let some plan := MachinePathArray.planOn? false (· ∈ protectedRegions) s row then
    if let some moved := planAdvance? ps s call row plan (by simp) (by simp) then return moved
  if mem : HostPromise.nativeArrayIteration ∈ ps then
    let ⟨native⟩ ← nativeArrayIteration? s
    if let some plan := MachinePathArray.planFor? true call.id s row then
      if let some moved := planAdvance? ps s call row plan (fun _ => native) (fun _ => mem) then return moved
    let plan ← MachinePathArray.planOn? true (· ∈ protectedRegions) s row
    planAdvance? ps s call row plan (fun _ => native) (fun _ => mem)
  else none

/-- Build a chain at the original linked state. Every step checks its
inputs in the state actually reached by the preceding declarations. -/
def series? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe) :
    (rows : List LinkedUnit) → Option ((ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w →
      ∀ d n, ticks ≤ n+2 → SameAt (Machine.runUnits (n+2) (call :: rows) (linkState w d s))
        (Machine.runUnits (n+2) (rows ++ [call]) (linkState w d s))))
  | [] => some ⟨0,⟨fun _ _ _ _ _ => .refl _⟩⟩
  | row :: tail => do
    if let some h := advance? ps s call row then
      let ⟨cost,⟨rest⟩⟩ ← series? ps call h.next tail
      return ⟨max h.ticks cost,⟨by
        intro w hw d n enough
        have one : SameAt (Machine.runUnits (n+2) ([call,row] ++ tail) (linkState w d s))
            (Machine.runUnits (n+2) ([row,call] ++ tail) (linkState w d s)) := by
          rw [MachineExchange.append, MachineExchange.append]
          exact (h.rows w hw d n (by omega)).bind _
        simp only [List.cons_append, List.nil_append] at one
        apply one.trans
        have run := h.run w d n (by omega)
        simp only [List.cons_append, cons _ row, M.bind_apply, run]
        exact rest w hw d n (by omega)⟩⟩
    let h ← dependentWrite? ps s none call row
    let ⟨cost,⟨rest⟩⟩ ← series? ps call {s.assign h.dest h.value with region := 0} tail
    return ⟨max h.ticks cost,⟨by
      intro w hw d n enough
      apply (writeRows h w hw d n (by omega) tail).trans
      have run := h.step w hw d n (by omega)
      change step (n+2) row _ = _ at run
      rw [List.cons_append, cons _ row, M.bind_apply, run]
      exact rest w hw d n (by omega)⟩⟩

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

/-- The setup stays before the pivot on the candidate side. Move the
pivot to the front on both sides of the proof, checking even the shared
prefix for references and propagating any stop there. -/
theorem insertion {s t : State w} {first : LinkedUnit} {n : Nat} (pre peers : List LinkedUnit)
    (late : SameAt (Machine.runUnits (n+2) (pre ++ peers ++ [first]) s)
      (Machine.runUnits (n+2) (pre ++ peers) t))
    (early : SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t)) :
    SameAt (Machine.runUnits (n+2) (pre ++ peers ++ [first]) s)
      (Machine.runUnits (n+2) (pre ++ first :: peers) s) := by
  apply late.trans
  have run := early.bind (fun _ => Machine.runUnits (n+2) peers)
  change SameAt ((Machine.runUnits (n+2) (pre ++ [first]) >>= fun _ => Machine.runUnits (n+2) peers) s)
    ((Machine.runUnits (n+2) pre >>= fun _ => Machine.runUnits (n+2) peers) t) at run
  rw [← MachineExchange.append, ← MachineExchange.append] at run
  rw [List.append_assoc, List.singleton_append] at run
  exact ⟨fun _ => (run.normal _).symm, fun _ _ => (run.visible _ _).symm⟩

private def class? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineCollection.Declaration ps s u)
  | (id,.decl k x (.cls label self ctor ms),env) => do
    let stable : Option (PLift (MachineClassMembers.SymbolRead (HostPromise.Worlds ps))) :=
      if mem : .intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
        some ⟨fun w hw => (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem).1⟩
      else none
    if ok : LinkedBehavior.inRegion (id+1) env x ∧ ms.all MachineRegion.simpleStatic then
      let ⟨operands⟩ ← MachineClassMembers.operands? stable ms
      let b ← MachineDeclaration.baseClassFor? _ stable s (id,.decl k x (.cls label self ctor ms),env)
      return ⟨b.threshold,b.next,fun w hw => MachineRegion.declaration
        (MachineRegion.Operand.baseClassWith label self ctor (operands w hw _ _) ok.2)
        (fun _ hit => inRegion_owns ok.1 hit) k,fun w hw d n enough =>
          (b.run n w hw d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩
    else none
  | _ => none

def declaration? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (first : LinkedUnit) : Option (MachineCollection.Declaration ps ready first) := do
  if first.stmt matches .decl _ _ (.cls _ _ _ _) | .decl _ _ (.new _ []) | .decl _ _ (.obj (.init _ (.new _ []) :: _))
      | .decl _ _ (.callMethod _ _ [.obj _]) | .decl _ _ (.callMethod _ _ [.str _])
      | .decl _ _ (.binary .div (.get (.prim (.globalRef _) []) (.str _)) (.num _))
      | .decl _ _ (.call (.prim (.globalRef "Symbol") []) [.str _]) then
    let ⟨kept,admit⟩ := HostPromise.withoutReads (writtenReads ps work.rows.before.full) ps
    let h ← class? kept ready first <|> MachineCollection.check? kept ready first <|>
      MachineCollection.publish? kept ready (MachineFreeze.check? kept) first <|>
      MachineCollection.publish? kept ready (MachineDivision.check? kept) first <|>
      MachineCollection.publish? kept ready (MachineSymbol.check? kept) first
    return ⟨h.ticks,h.next,fun w hw => h.localStep w (admit w hw),fun w hw => h.step w (admit w hw)⟩
  let ⟨loc⟩ ← MachinePrivateReset.ownDeclaration? first
  let budget ← MachineDeclaration.scalar? ready first <|> MachineDeclaration.varLiteral? ready first <|>
    MachineDeclaration.function? ready first <|> MachineObject.check? ready first <|>
    MachineLiteralBudget.check? ready first
  return ⟨budget.threshold,budget.next,fun w _ => loc w,fun w _ d n enough =>
    (budget.run n w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩

private def peerRegion (peers : List LinkedUnit) (r : Nat) : Bool :=
  r == 0 || peers.any (fun u => u.id+1 == r)

private def peerNode (peers : List LinkedUnit) (node : HeapNode) : Bool :=
  peerRegion peers node.addr.region

private def peerSafe (peers : List LinkedUnit) (u : LinkedUnit) : Bool :=
  (u.env.capture u.stmt.free).nodes.all (peerNode peers) && MachineScope.supported u.stmt

open CoreJS.Machine in
private theorem peerFrame {peers : List LinkedUnit} {u : LinkedUnit} {r : Nat} {R : Addr → Prop}
    (away : Away r R (fun x => peerNode peers x = true))
    (ok : peerSafe peers u) (n : Nat) (w : World) :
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

private structure Across (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit)
    (row : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    step (n+2) row (linkState w d s) = .ok .normal (linkState w d next)
  move : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) (peers ++ [row]) (linkState w d s))
      (Machine.runUnits (n+2) peers (linkState w d next))

private def reading? (peers : List LinkedUnit) : (row : LinkedUnit) →
    Option (PLift (∀ w n, Local (row.id+1) (fun c => peerNode peers (.cell c) ≠ true)
      (Machine.execStmt n row.env row.stmt : M w Flow)))
  | (id,.decl kind x e,env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x = true)) | none
    let ⟨arg⟩ ← MachineRegion.checkWith (id+1) (fun c => peerNode peers (.cell c) ≠ true) env e
    return ⟨fun w => MachineRegion.declaration (arg w)
      (fun _ found => LinkedBehavior.inRegion_owns own found) kind⟩
  | _ => none

private def across? (work : Prepared p q) (ps : List HostPromise) (peers : List LinkedUnit)
    (s : State World.probe) (row : LinkedUnit) : Option (Across ps s peers row) := do
  if ok : accessOk s [] (outsideRegion (row.id+1)) ∧
      s.region = 0 ∧ peers.all (MachinePrivateReset.safe (row.id+1)) then
    if let some h := declaration? work ps s row then
      return ⟨h.ticks,h.next,fun w hw d n => h.step w hw d (n+2),fun w hw d n enough =>
        window peers (h.localStep w hw _) (h.step w hw d _ enough) (accessOk_outsideRegion ok.1)
          (initial _ _ _ _) ok.2.1 ok.2.2⟩
  let .isTrue ok := (inferInstance : Decidable (peerRegion peers (row.id+1) ≠ true ∧
    accessOk s [] (peerNode peers) ∧ s.region = 0 ∧ peers.all (peerSafe peers))) | none
  let ⟨localStep⟩ ← reading? peers row
  let b ← MachinePrefix.ordinary? false s row
  have run (w : World) (d : Display) (n : Nat) (enough : b.threshold ≤ n+2) :
      step (n+2) row (linkState w d s) = .ok .normal (linkState w d b.next) :=
    (b.run _ w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))
  return ⟨b.threshold,b.next,fun w _ => run w,by
    intro w _ d n enough
    have away : Away (row.id+1) (fun c => peerNode peers (.cell c) ≠ true)
        (fun x => peerNode peers x = true) := by
      refine ⟨?_,fun _ allowed read => read allowed⟩
      intro x allowed eq
      unfold peerNode at allowed
      exact ok.1 (eq ▸ allowed)
    refine framedWindow (G := fun g => peerRegion peers g = true) peers (localStep w _)
      (run w d n enough) away (accessOk_sound ok.2.1) (by constructor <;> simp [linkState]) ok.2.2.1 ?_
    intro u mem
    have inside : peerRegion peers (u.id+1) = true :=
      by simp only [peerRegion, Bool.or_eq_true]; exact Or.inr (List.any_eq_true.mpr ⟨u,mem,by simp⟩)
    exact ⟨⟨fun eq => ok.1 (eq ▸ inside),inside⟩,
      peerFrame away (List.all_eq_true.mp ok.2.2.2 u mem) n w⟩⟩

/-- Each private initializer runs on the state left by its predecessors.
Recheck access from every peer after each allocation and publication. -/
private def block? (work : Prepared p q) (ps : List HostPromise) (peers : List LinkedUnit)
    (s : State World.probe) : (rows : List LinkedUnit) →
    Option ((ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
      SameAt (Machine.runUnits (n+2) (peers ++ rows) (linkState w d s))
        (Machine.runUnits (n+2) (rows ++ peers) (linkState w d s))))
  | [] => some ⟨0,⟨by simp only [List.append_nil,List.nil_append]; exact fun _ _ _ _ _ => .refl _⟩⟩
  | row :: tail => do
    let h ← across? work ps peers s row
    let ⟨cost,⟨rest⟩⟩ ← block? work ps peers h.next tail
    return ⟨max h.ticks cost,⟨by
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

abbrev Rotation (ps : List HostPromise) (s : State World.probe) (xs ys : List LinkedUnit) :=
  (ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) xs (linkState w d s)) (Machine.runUnits (n+2) ys (linkState w d s)))

/-- The local declaration may be advanced or delayed. Keep the original
link pair, write filter and suffix in either direction. -/
private def eitherWay? (work : Prepared p q) (ps : List HostPromise)
    (check : ∀ xs ys, Option (Rotation ps work.pair.before.ready xs ys)) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let proof : Option (Rotation ps work.pair.before.ready work.left work.right) := do
    if let some h := check work.left work.right then return h
    let ⟨ticks,⟨back⟩⟩ ← check work.right work.left
    return ⟨ticks,⟨fun w hw d n enough => (back w hw d n enough).symm⟩⟩
  let ⟨ticks,⟨runs⟩⟩ ← proof
  let ⟨sched⟩ ← work.suffix.get.toOption
  return ⟨by
    apply equivalentAt (k := ticks)
    intro w hw d n enough
    apply scheduleSame sched
    rw [← work.left_active, ← work.right_active]
    exact runs w hw d n (by omega)⟩

/-- An early reader closes over one of the moved bindings. Run that
reader first in both orders and isolate the remaining peers from it. -/
private def retained? (work : Prepared p q) (ps : List HostPromise) (rows : List LinkedUnit) :
    (peers : List LinkedUnit) → Option (Rotation ps work.pair.before.ready (peers ++ rows) (rows ++ peers))
  | [] => none
  | a :: tail => do
    guard (!tail.isEmpty)
    let ⟨one,⟨front⟩⟩ ← block? work ps rows work.pair.before.ready [a]
    let setup ← MachinePrefix.prefixBudget? work.pair.before.ready [a]
    let ⟨two,⟨move⟩⟩ ← block? work ps tail setup.next rows
    return ⟨max one (max setup.threshold two),⟨by
      intro w hw d n enough
      have back := (front w hw d n (by omega)).bind (fun _ => Machine.runUnits (n+2) tail)
      change SameAt
        ((Machine.runUnits (n+2) (rows ++ [a]) >>= fun _ => Machine.runUnits (n+2) tail) _)
        ((Machine.runUnits (n+2) ([a] ++ rows) >>= fun _ => Machine.runUnits (n+2) tail) _) at back
      rw [← MachineExchange.append,← MachineExchange.append,List.append_assoc,List.append_assoc [a]] at back
      apply SameAt.trans _ back.symm
      change SameAt (Machine.runUnits (n+2) ([a] ++ (tail ++ rows)) _) _
      rw [MachineExchange.append _ [a],MachineExchange.append _ [a]]
      have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
      simp only [M.bind_apply, start]
      exact move w hw d n (by omega)⟩⟩

def group? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  let first :: _ := ys | none
  let peers := xs.takeWhile (·.id != first.id)
  let rows := xs.drop peers.length
  guard (!peers.isEmpty && rows.length ≥ 2)
  let ⟨left⟩ ← (MachineExchange.checkOrdered (peers ++ rows) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (rows ++ peers) ys).toOption
  let ⟨ticks,⟨runs⟩⟩ ← block? work ps peers work.pair.before.ready rows <|> retained? work ps rows peers
  return ⟨ticks,⟨by
    intro w hw d n enough
    rw [← right.runs w n, ← left.runs w n]
    exact runs w hw d n enough⟩⟩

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
def computed? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let some row := work.left.getLast? | none
  guard (row.stmt matches .decl _ _ (.obj _))
  let pre := work.left.dropLast.dropLast
  let some call := work.left.dropLast.getLast? | none
  let ⟨left⟩ ← (MachineExchange.checkOrdered (pre ++ [call,row]) work.left).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (pre ++ [row,call]) work.right).toOption
  let setup ← MachinePrefix.prefixBudget? work.pair.before.ready pre
  let h ← MachineObject.check? setup.next row
  let ⟨loc⟩ ← reader? call row
  let .isTrue ok := (inferInstance : Decidable (call.id+1 ≠ row.id+1 ∧ setup.next.region = 0 ∧
    accessOk setup.next [] (reachable call) ∧ (call.env.capture call.stmt.free).nodes.all (reachable call) ∧
    MachineScope.supported call.stmt)) | none
  let ⟨sched⟩ ← work.suffix.get.toOption
  return ⟨by
    apply equivalentAt (k := max setup.threshold h.threshold)
    intro w _ d n enough
    apply scheduleSame sched
    rw [← work.left_active, ← work.right_active, ← left.runs w n, ← right.runs w n,
      MachineExchange.append, MachineExchange.append]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    have run := (h.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    change step (n+2) row _ = _ at run
    simp only [M.bind_apply, start, cons _ row, run]
    have away : Away (row.id+1) (fun c => ¬ Within call (.cell c)) (Within call) :=
      ⟨(withinAway (Nat.succ_ne_zero _) ok.1).region,fun _ allowed read => read allowed⟩
    refine framedWindow (G := Region call) [call] (loc w _) run away (accessOk_sound ok.2.2.1)
      (by constructor <;> simp [linkState]) ok.2.1 ?_
    intro u mem
    obtain rfl := List.mem_singleton.mp mem
    exact ⟨⟨ok.1,Or.inr rfl⟩,privateFrameWith away ok.2.2.2.1 ok.2.2.2.2 n⟩⟩

/-- First move the whole series across the call. Then commute the
intervening private declarations back past the reader and the call. -/
private def spaced? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  let call :: _ := xs | none
  let moved := ys.takeWhile (·.id != call.id)
  let some reader := moved.getLast? | none
  guard (reader.stmt matches .decl _ _ (.arr _) | .decl _ _ (.obj _))
  let suppliers := moved.dropLast
  let gap := ys.drop (moved.length+1)
  guard (!gap.isEmpty)
  let ⟨left⟩ ← (MachineExchange.checkOrdered (call :: (suppliers ++ gap ++ [reader])) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (suppliers ++ ([reader,call] ++ gap)) ys).toOption
  let ⟨ticks,⟨runs⟩⟩ ← series? ps call work.pair.before.ready (suppliers ++ gap ++ [reader])
  let setup ← MachinePrefix.prefixBudget? work.pair.before.ready suppliers
  let ⟨more,⟨back⟩⟩ ← block? work ps [reader,call] setup.next gap
  return ⟨max ticks (max setup.threshold more),⟨by
    intro w hw d n enough
    rw [← left.runs w n, ← right.runs w n]
    apply (runs w hw d n (by omega)).trans
    simp only [List.append_assoc, List.singleton_append]
    conv => lhs; rw [MachineExchange.append]
    conv => rhs; rw [MachineExchange.append]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    simp only [M.bind_apply, start]
    exact (back w hw d n (by omega)).symm⟩⟩

/-- Evaluate a short declaration sequence above its threshold. A
nested literal needs a replay budget but has no crossed peer here. -/
structure Completed (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ w d n, threshold ≤ n+2 →
    Machine.runUnits (n+2) us (linkState w d s) = .ok () (linkState w d next)

def complete? (s : State World.probe) : (us : List LinkedUnit) → Option (Completed s us)
  | [] => some ⟨0,s,fun _ _ _ _ => rfl⟩
  | u :: us => do
    if let some b := MachinePrefix.ordinary? false s u then
      let tail ← complete? b.next us
      return ⟨max b.threshold tail.threshold,tail.next,by
        intro w d n enough
        have run := (b.run (n+2) w trivial d).trans (ite_eq_right (by omega))
        change step (n+2) u _ = _ at run
        rw [cons, M.bind_apply, run]
        exact tail.run w d n (by omega)⟩
    let b ← MachineNestedArray.plan? (u.id+1) s u <|> MachineFactory.plan? (u.id+1) s u <|>
      MachineDerived.plan? (u.id+1) s u
    let tail ← complete? b.next us
    return ⟨max b.ticks tail.threshold,tail.next,by
      intro w d n enough
      obtain ⟨_,_,start,replay⟩ := b.proof w
      have run := (replay _ ⟨fun _ _ => ⟨rfl,rfl⟩⟩ (by simp) (n+2) (by omega)).symm.trans (start d)
      change step (n+2) u _ = _ at run
      rw [cons,M.bind_apply,run]
      exact tail.run w d n (by omega)⟩

private def reordered? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (Rotation ps s us vs) := do
  let left ← complete? s us
  let right ← complete? s vs
  let ⟨same⟩ ← StateMatch.probe left.next right.next
  return ⟨max left.threshold right.threshold,⟨by
    intro w _ d n enough
    rw [left.run w d n (by omega),right.run w d n (by omega),same]
    exact .refl _⟩⟩

private def pull? (ps : List HostPromise) (s : State World.probe) (pre : List LinkedUnit)
    (call : LinkedUnit) (middle tail : List LinkedUnit) :
    Option (Rotation ps s (pre ++ ((call :: middle) ++ tail)) ((pre ++ middle) ++ (call :: tail))) := do
  let setup ← complete? s pre
  let ⟨cost,⟨cross⟩⟩ ← series? ps call setup.next middle
  return ⟨max setup.threshold cost,⟨by
    intro w hw d n enough
    rw [List.append_assoc pre middle,MachineExchange.append _ pre,MachineExchange.append _ pre]
    have run := setup.run w d n (by omega)
    simp only [M.bind_apply,run]
    have step := (cross w hw d n (by omega)).bind (fun _ => Machine.runUnits (n+2) tail)
    rw [MachineExchange.append _ (call :: middle)]
    rw [show middle ++ call :: tail = (middle ++ [call]) ++ tail by simp,
      MachineExchange.append _ (middle ++ [call])]
    exact step⟩⟩

/-- Normalize both orders around the first report. A derived class can
only be pulled forward if the parent's prototype remains an own data
property. Compare the remaining read across both reports together. -/
private def between? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  let some row := xs.getLast? | none
  guard (row.stmt matches .decl _ _ (.arr _))
  let front := xs.takeWhile fun u => !(u.stmt matches .expr _)
  let other := ys.take (front.length+1)
  let call :: rest := xs.drop front.length | none
  let middle := rest.takeWhile fun u => u.stmt matches .decl _ _ (.derived ..)
  guard (!middle.isEmpty)
  let last :: [_] := rest.drop middle.length | none
  let calls := [call,last]
  let ⟨left⟩ ← (MachineExchange.checkOrdered (front ++ ((call :: middle) ++ [last,row])) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (other ++ ((call :: middle) ++ [last])) ys).toOption
  let s := work.pair.before.ready
  let ⟨a,⟨first⟩⟩ ← pull? ps s front call middle [last,row]
  let ⟨b,⟨second⟩⟩ ← pull? ps s other call middle [last]
  let early ← complete? s (front ++ middle)
  let late ← complete? s (other ++ middle)
  let plan ← MachineNestedArray.planOn? (fun g => peerRegion calls g ≠ true) early.next row
  let moved ← planWindow? ps early.next calls row plan (by simp) (by simp)
  let ⟨same⟩ ← StateMatch.probe moved.next late.next
  return ⟨max (max a b) (max early.threshold (max late.threshold moved.ticks)),⟨by
    intro w hw d n enough
    rw [← left.runs w n,← right.runs w n]
    apply (first w hw d n (by omega)).trans
    refine SameAt.trans ?_ (second w hw d n (by omega)).symm
    rw [MachineExchange.append _ (front ++ middle),MachineExchange.append _ (other ++ middle)]
    have one := early.run w d n (by omega)
    have two := late.run w d n (by omega)
    have step := moved.rows w hw d n (by omega)
    have run := moved.run w d n (by omega)
    rw [cons _ row,M.bind_apply,run,same] at step
    simp only [M.bind_apply,one,two]
    exact step⟩⟩

/-- Run a retained declaration before the call. Once the reader has
crossed the call, delay this declaration past the reader. -/
private def retainedPath? (work : Prepared p q) (ps : List HostPromise) (pre : List LinkedUnit) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let keep :: call :: rows := work.left.drop pre.length | none
  guard (rows.any (fun row => row.stmt matches .decl _ _ (.arr _)))
  let ⟨left⟩ ← (MachineExchange.checkOrdered ((pre ++ [keep]) ++ (call :: rows)) work.left).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (pre ++ ((rows ++ [keep]) ++ [call])) work.right).toOption
  let start ← MachinePrefix.prefixBudget? work.pair.before.ready pre
  let full ← complete? work.pair.before.ready (pre ++ [keep])
  let ⟨first,⟨across⟩⟩ ← series? ps call full.next rows
  let ⟨second,⟨back⟩⟩ ← block? work ps rows start.next [keep] <|>
    reordered? ps start.next (rows ++ [keep]) ([keep] ++ rows)
  let ⟨sched⟩ ← work.suffix.get.toOption
  return ⟨by
    apply equivalentAt (k := max (max start.threshold full.threshold) (max first second))
    intro w hw d n enough
    apply scheduleSame sched
    rw [← work.left_active, ← work.right_active, ← left.runs w n, ← right.runs w n]
    have one : SameAt
        (Machine.runUnits (n+2) ((pre ++ [keep]) ++ (call :: rows)) (linkState w d work.pair.before.ready))
        (Machine.runUnits (n+2) ((pre ++ [keep]) ++ (rows ++ [call])) (linkState w d work.pair.before.ready)) := by
      rw [MachineExchange.append _ (pre ++ [keep]), MachineExchange.append _ (pre ++ [keep])]
      have run := full.run w d n (by omega)
      simp only [M.bind_apply, run]
      exact across w hw d n (by omega)
    apply one.trans
    rw [List.append_assoc pre [keep], MachineExchange.append _ pre, MachineExchange.append _ pre]
    have run := (start.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    simp only [M.bind_apply, run]
    rw [← List.append_assoc [keep],MachineExchange.append _ ([keep] ++ rows),MachineExchange.append _ (rows ++ [keep])]
    exact (back w hw d n (by omega)).symm.bind _⟩

/-- Initialize the common prefix once. A path literal may then cross a
call alone or with its private suppliers. Recheck the call at each store. -/
def pathLiteral? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  if let some h := between? work ps then return h
  if let some h := spaced? work ps then return h
  let pre := ((work.left.zip work.right).takeWhile (fun (a,b) => a.id == b.id)).map Prod.fst
  if let some hit := retainedPath? work ps pre then return hit
  let call :: rows := work.left.drop pre.length | none
  guard (rows.any (fun row => row.stmt matches .decl _ _ (.arr _) | .decl _ _ (.obj _)
    | .decl _ _ (.assign (.member (.obj [.proto .null]) _) _) | .decl .var _ (.call (.func _) [_])))
  let ⟨right⟩ ← (MachineExchange.checkOrdered (pre ++ (rows ++ [call])) work.right).toOption
  let ⟨left⟩ ← (MachineExchange.checkOrdered (pre ++ (call :: rows)) work.left).toOption
  let setup ← MachinePrefix.prefixBudget? work.pair.before.ready pre
  let ⟨cost,⟨runs⟩⟩ ← series? ps call setup.next rows
  let ⟨sched⟩ ← work.suffix.get.toOption
  return ⟨by
    apply equivalentAt (k := max setup.threshold cost)
    intro w hw d n enough
    apply scheduleSame sched
    rw [← work.left_active, ← work.right_active, ← left.runs w n, ← right.runs w n,
      MachineExchange.append, MachineExchange.append]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    simp only [M.bind_apply, start]
    exact runs w hw d n (by omega)⟩

open MachinePrivateReset MachineEnumDeclaration in
/-- An enum can cross several calls. Track the uninitialized var and
the absence of each inherited descriptor separately on every return. -/
def enumWindow? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  let some first := xs.getLast? | none
  let ⟨site,_⟩ ← OrdinaryEnum.site? first
  let peers := xs.dropLast
  let ⟨left⟩ ← (MachineExchange.checkOrdered (peers ++ [site.unit]) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (site.unit :: peers) ys).toOption
  let ready := work.pair.before.ready
  let ⟨rows⟩ ← site.rows? ready
  let ⟨roots⟩ ← site.roots? ready
  let .isTrue ok := (inferInstance : Decidable (accessOk ready [] (outsideRegion (site.id+1)) ∧
    ready.region = 0 ∧ peers.all (safe (site.id+1)) ∧
    site.body.keys.all (fun key => ps.contains (.objectPrototypeOwnAbsent key)))) | none
  return ⟨site.body.cost+24,⟨by
    intro w hw d n enough
    rw [← left.runs w n, ← right.runs w n]
    let init := linkState w d ready
    let H := fun z : State w => site.LinkedRows z ∧ site.roots z
    have start : H init := by
      obtain ⟨obj,found,more⟩ := roots
      exact ⟨⟨rows.heap,rows.cells,rows.undef⟩,obj,found,more⟩
    have same (z : State w) (h : H z) :
        CoreJS.inRegion site.unit.id (action site) z = step (n+2) site.unit z := by
      let r := {z with region := site.id+1}
      have ctx : site.LinkedRows r := ⟨h.1.heap,h.1.cells,h.1.undef⟩
      have eq := MachineEnumDeclaration.reduce site r rfl ctx h.2 (n+2) enough
      unfold step
      rw [CoreJS.inRegion_result, CoreJS.inRegion_result]
      change Machine.execStmt _ _ _ {z with region := site.unit.id+1} = _ at eq
      rw [eq]
      rfl
    obtain ⟨t,done⟩ := completes site {init with region := site.id+1} rfl
      ⟨rows.heap,rows.cells,rows.undef⟩
    have run : step (n+2) site.unit init = .ok .normal {t with region := 0} := by
      rw [← same init start,CoreJS.inRegion_result]
      change action site {init with region := site.unit.id+1} = _ at done
      rw [done]
    rw [cons _ site.unit,M.bind_apply]
    unfold init at run
    rw [run]
    refine replayWindow (G := fun _ => True) (H := H) peers (localAction site) run start same ?_
      ?_ (accessOk_outsideRegion ok.1) (initial _ _ _ _) ok.2.1 ?_
    · intro u mem z f t closed before ran
      have safe := List.all_eq_true.mp ok.2.2.1 u mem
      have frame := statementFrame (w := w) (Nat.succ_ne_zero _) safe n
      have away := safe
      simp only [MachinePrivateReset.safe,Bool.and_eq_true,bne_iff_ne] at away
      have kept := frame.preserves _ (closed.withRegion (u.id+1)) ⟨away.1.1,trivial⟩
      refine ⟨?_,site.preserveKeys before.2 ?_⟩
      · obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
        rw [done] at kept
        change Preserves (site.id+1) _ _ mid at kept
        refine ⟨kept.heap.symm ▸ before.1.heap,kept.cells.symm ▸ before.1.cells,?_⟩
        change mid.cellAt site.cell = _
        rw [← before.1.undef]
        simp only [State.cellAt,site.owned,kept.cells]
      intro key member absent
      have offered := hw (.objectPrototypeOwnAbsent key)
        (by simpa using List.all_eq_true.mp ok.2.2.2 key member)
      exact keptAbsent (Nat.succ_ne_zero _) closed safe n ran offered absent
    · exact ⟨by intro node h; cases node <;> first | exact h | exact h.1,fun _ _ h => h⟩
    intro u mem
    have safe := List.all_eq_true.mp ok.2.2.1 u mem
    refine ⟨?_,statementFrame (Nat.succ_ne_zero _) safe n⟩
    simp only [MachinePrivateReset.safe,Bool.and_eq_true,bne_iff_ne] at safe
    exact ⟨safe.1.1,trivial⟩⟩⟩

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
  refine framedWindow (G := fun g => g ∉ hidden) peers loc init ?_ (accessOk_sound closed)
    roots root (fun u mem => maskedFrame nonroot (List.all_eq_true.mp ok u mem) n w)
  refine ⟨?_,fun _ _ impossible => impossible⟩
  intro node allowed
  simp only [outsideMask,Bool.and_eq_true,bne_iff_ne] at allowed
  exact allowed.2

/-- Read the pivot and peers from the candidate, then check the entire
source slice against the reverse rotation, including captured names. -/
def window? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  let some first := xs.getLast? | none
  let pre := ys.takeWhile (·.id != first.id)
  let peers := ys.drop (pre.length + 1)
  guard (!peers.isEmpty)
  let ready := work.pair.before.ready
  let h ← declaration? work ps ready first
  let hidden ← if accessOk ready [] (outsideRegion (first.id+1)) then some []
    else observerClosure? ready (first.id+1)
  let .isTrue ok := (inferInstance : Decidable (0 ∉ hidden ∧ accessOk ready [] (outsideMask hidden first) ∧
    (pre ++ peers).all (respects hidden first))) | none
  let ⟨left⟩ ← (MachineExchange.checkOrdered (pre ++ peers ++ [first]) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (pre ++ first :: peers) ys).toOption
  let ⟨sched⟩ ← work.suffix.get.toOption
  return ⟨h.ticks,⟨by
    intro w hw d n enough
    rw [← right.runs w n, ← left.runs w n]
    have init := h.step w hw d (n+2) enough
    have loc := h.localStep w hw (n+2)
    have all := ok.2.2
    simp only [List.all_append,Bool.and_eq_true] at all
    exact insertion pre peers
      (maskedWindow ok.1 _ loc init ok.2.1 ok.2.2 (by constructor <;> simp [linkState]) sched.root)
      (maskedWindow ok.1 _ loc init ok.2.1 all.1 (by constructor <;> simp [linkState]) sched.root)⟩⟩

/-- The declaration producing the value runs first on both sides of
the comparison. Its own isolation from the prologue is checked separately. -/
private def aliasCall? (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit)
    (owner : LinkedUnit) (init : MachineCollection.Declaration ps ready owner) : (call save : LinkedUnit) →
    Option (Rotation ps ready (pre ++ [owner,call,save]) (pre ++ [owner,save,call]))
  | (j,.expr (.call (.var fn) (.var x :: tail)),env), (i,.decl .var name (.var y),other) => do
    let row ← argumentAlias? (i+1) other name y
    let some a := env.vars.lookup fn | none
    let ⟨args⟩ ← MachineScope.Args.check tail
    let allowed := readArgumentAllowed (i+1) row.source
    let .isTrue ok := (inferInstance : Decidable (env.vars.lookup fn = some a ∧
      allowed (.cell a) ∧ env.vars.lookup x = some row.source ∧
      (env.capture (freeExprs tail)).nodes.all allowed ∧ row.source.region ≠ i+1 ∧
      j+1 ≠ i+1 ∧ j+1 ≠ row.source.region ∧ pre.all (unrelated (i+1) row.source))) | none
    let .isTrue base := (inferInstance : Decidable (accessOk ready [] (outsideRegion (owner.id+1)) ∧
      ready.region = 0 ∧ pre.all (MachinePrivateReset.safe (owner.id+1)))) | none
    let s := init.next
    match cell : s.cellAt row.source with
    | some ⟨some v, flag⟩ =>
      let .isTrue reached := (inferInstance : Decidable (s.region = 0 ∧ accessOk s [] allowed ∧
        writableAt s row.dest ∧ v.nodes.all allowed)) | none
      return ⟨max init.ticks 8,⟨by
        intro w hw d n enough
        have stepOwner := init.step w hw d (n+2) (by omega)
        have moved := window (first := owner) (n := n) pre (init.localStep w hw _) stepOwner
          (accessOk_outsideRegion base.1) (by constructor <;> simp [linkState]) base.2.1 base.2.2
        let call : LinkedUnit := (j,.expr (.call (.var fn) (.var x :: tail)),env)
        let save : LinkedUnit := (i,.decl .var name (.var y),other)
        have l := moved.bind (fun _ => Machine.runUnits (n+2) [call,save])
        have r := moved.bind (fun _ => Machine.runUnits (n+2) [save,call])
        change SameAt (Machine.runUnits _ (pre ++ [owner,call,save]) _)
          (Machine.runUnits _ (pre ++ [owner,save,call]) _)
        rw [show pre ++ [owner,call,save] = (pre ++ [owner]) ++ [call,save] by simp,
          show pre ++ [owner,save,call] = (pre ++ [owner]) ++ [save,call] by simp,
          MachineExchange.append _ (pre ++ [owner]),MachineExchange.append _ (pre ++ [owner])]
        apply l.trans
        apply SameAt.trans _ r.symm
        cases ran : Machine.runUnits (n+2) pre (linkState w d s) with
        | ok unit t =>
          cases unit
          obtain ⟨found,fa,receiver,scope,outside,ne,otherRegion,okPre⟩ := ok
          obtain ⟨zero,access,writable,safe⟩ := reached
          obtain ⟨graph,roots,root,same⟩ := beforeAlias (s := linkState w d s) (Nat.succ_ne_zero _) okPre
            (accessOk_sound access) (by constructor <;> simp [linkState]) zero ran
          have live := Machine.runUnits_preservesWritable ran (a := row.dest) (writable_of_writableAt writable)
          obtain ⟨k,rfl⟩ : ∃ k, n = k+6 := ⟨n-6,by omega⟩
          exact firstArgument (j := j) row outside live (same.trans cell) rfl
            (List.all_eq_true.mp safe) graph roots root ⟨ne,otherRegion⟩ found fa receiver args
            (List.all_eq_true.mp scope) k
        | _ => exact .refl _⟩⟩
    | _ => none
  | _,_ => none

/-- Check a single class and its alias without assuming any host facts. -/
def classAlias? (ready : State World.probe) (pre : List LinkedUnit) (owner call save : LinkedUnit) :
    Option (Rotation [] ready (pre ++ [owner,call,save]) (pre ++ [owner,save,call])) := do
  let init ← class? [] ready owner
  aliasCall? [] ready pre owner init call save

def argumentWindow? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) :=
  eitherWay? work ps fun xs ys => do
    let save :: call :: owner :: rev := xs.reverse | none
    guard (save.stmt matches .decl .var _ (.var _))
    let pre := rev.reverse
    let ⟨left⟩ ← (MachineExchange.checkOrdered (pre ++ [owner,call,save]) xs).toOption
    let ⟨right⟩ ← (MachineExchange.checkOrdered (pre ++ [owner,save,call]) ys).toOption
    let init ← declaration? work ps work.pair.before.ready owner
    let ⟨cost,⟨move⟩⟩ ← aliasCall? ps work.pair.before.ready pre owner init call save
    return ⟨cost,⟨by
      intro w hw d n enough
      rw [← left.runs w n,← right.runs w n]
      exact move w hw d n enough⟩⟩

/-- Execute a shared declaration that closes over the pivot. A peer
cannot observe the pivot indirectly through this captured binding. -/
private def held? (work : Prepared p q) (ps : List HostPromise) (a b : LinkedUnit)
    (peers : List LinkedUnit) :
    Option (Rotation ps work.pair.before.ready (a :: (peers ++ [b])) (a :: b :: peers)) := do
  let first ← declaration? work ps work.pair.before.ready a
  let second ← declaration? work ps first.next b
  let .isTrue ok := (inferInstance : Decidable (accessOk first.next [] (outsideMask [a.id+1] b) ∧
    peers.all (respects [a.id+1] b) ∧ first.next.region = 0)) | none
  return ⟨max first.ticks second.ticks,⟨by
    intro w hw d n enough
    have start := first.step w hw d (n+2) (by omega)
    have next := second.step w hw d (n+2) (by omega)
    change step (n+2) a _ = _ at start
    change step (n+2) b _ = _ at next
    simp only [cons _ a, cons _ b, M.bind_apply, start, next]
    exact maskedWindow (hidden := [a.id+1]) (by simp) peers (second.localStep w hw _) next
      ok.1 ok.2.1 (by constructor <;> simp [linkState]) ok.2.2⟩⟩

/-- Move a reader together with its aliases to the front on both
sides, then compare the helper in the store reached by these rows. -/
private def aliases? (work : Prepared p q) (ps : List HostPromise) (xs ys : List LinkedUnit) :
    Option (Rotation ps work.pair.before.ready xs ys) := do
  let call :: a :: tail := xs | none
  let some b := tail.getLast? | none
  let copies := tail.takeWhile (fun row => row.stmt matches .decl _ _ (.var _))
  guard (!copies.isEmpty)
  let rows := a :: copies
  let middle := tail.dropLast.drop copies.length
  let peers := call :: middle
  let ⟨left⟩ ← (MachineExchange.checkOrdered (([call] ++ rows) ++ (middle ++ [b])) xs).toOption
  let ⟨right⟩ ← (MachineExchange.checkOrdered (([b,call] ++ rows) ++ middle) ys).toOption
  let ⟨one,⟨up⟩⟩ ← block? work ps [call] work.pair.before.ready rows
  let setup ← MachinePrefix.prefixBudget? work.pair.before.ready rows
  let ⟨two,⟨move⟩⟩ ← block? work ps peers setup.next [b]
  let ⟨three,⟨down⟩⟩ ← block? work ps [b,call] work.pair.before.ready rows
  return ⟨max (max one two) (max three setup.threshold),⟨by
    intro w hw d n enough
    rw [← left.runs w n, ← right.runs w n]
    have l := (up w hw d n (by omega)).bind (fun _ => Machine.runUnits (n+2) (middle ++ [b]))
    have r := (down w hw d n (by omega)).bind (fun _ => Machine.runUnits (n+2) middle)
    rw [MachineExchange.append _ ([call] ++ rows),MachineExchange.append _ ([b,call] ++ rows)]
    apply l.trans
    apply SameAt.trans _ r.symm
    change SameAt
      ((Machine.runUnits (n+2) (rows ++ [call]) >>= fun _ => Machine.runUnits (n+2) (middle ++ [b])) _)
      ((Machine.runUnits (n+2) (rows ++ [b,call]) >>= fun _ => Machine.runUnits (n+2) middle) _)
    rw [← MachineExchange.append,← MachineExchange.append,List.append_assoc,List.append_assoc rows [b,call]]
    rw [MachineExchange.append _ rows,MachineExchange.append _ rows]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    simp only [M.bind_apply, start]
    exact move w hw d n (by omega)⟩⟩

/-- Move the reader before the call if necessary, then gather the
captured declaration. If only the latter is moved, check the reverse
insertion of the reader into its original slot in the target. -/
def captured? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := eitherWay? work ps fun xs ys => do
  if let some h := aliases? work ps xs ys then return h
  let some b := xs.getLast? | none
  let call :: tail := xs | none
  let first :: _ := ys | none
  if call.id == first.id then
    let peers := tail.dropLast
    guard (!peers.isEmpty)
    let ⟨left⟩ ← (MachineExchange.checkOrdered (call :: (peers ++ [b])) xs).toOption
    let ⟨right⟩ ← (MachineExchange.checkOrdered (call :: b :: peers) ys).toOption
    let ⟨ticks,⟨h⟩⟩ ← held? work ps call b peers
    return ⟨ticks,⟨by
      intro w hw d n enough
      rw [← left.runs w n, ← right.runs w n]
      exact h w hw d n enough⟩⟩
  let a :: rest := tail | none
  let middle := rest.dropLast
  let ⟨left⟩ ← (MachineExchange.checkOrdered ([call,a] ++ (middle ++ [b])) xs).toOption
  let ⟨one,⟨up⟩⟩ ← block? work ps [call] work.pair.before.ready [a]
  let ⟨two,⟨move⟩⟩ ← held? work ps a b (call :: middle)
  let back : Option (Rotation ps work.pair.before.ready ys (a :: b :: call :: middle)) := do
    if let some ⟨right⟩ := (MachineExchange.checkOrdered (a :: b :: call :: middle) ys).toOption then
      return ⟨0,⟨by
        intro w _ d n _
        rw [← right.runs w n]
        exact .refl _⟩⟩
    let ⟨right⟩ ← (MachineExchange.checkOrdered ([b,call,a] ++ middle) ys).toOption
    let ⟨cost,⟨down⟩⟩ ← block? work ps [b,call] work.pair.before.ready [a]
    return ⟨cost,⟨by
      intro w hw d n enough
      rw [← right.runs w n]
      change SameAt _ (Machine.runUnits (n+2) ([a,b,call] ++ middle) _)
      rw [MachineExchange.append _ [b,call,a], MachineExchange.append _ [a,b,call]]
      exact (down w hw d n enough).bind _⟩⟩
  let ⟨three,⟨down⟩⟩ ← back
  return ⟨max one (max two three),⟨by
    intro w hw d n enough
    rw [← left.runs w n]
    apply SameAt.trans _ (down w hw d n (by omega)).symm
    apply SameAt.trans _ (move w hw d n (by omega))
    change SameAt _ (Machine.runUnits (n+2) ([a,call] ++ (middle ++ [b])) _)
    rw [MachineExchange.append _ [call,a], MachineExchange.append _ [a,call]]
    exact (up w hw d n (by omega)).bind _⟩⟩

/-- Compare the actual schedules for an ambient method read. Restrict
the host contract to observations consistent with writes in the source. -/
def method? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  match left : work.left with
  | [peer,row] =>
    guard (row.stmt matches .decl .var _ (.get (.prim (.globalRef _) []) (.str _)))
    let ⟨kept,admit⟩ := HostPromise.withoutReads (writtenReads ps work.rows.before.full) ps
    let h ← methodWrite? kept work.pair.before.ready peer row
    let ⟨right⟩ ← (MachineExchange.checkOrdered [row,peer] work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := h.ticks)
      intro w hw d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      have early := h.step w (admit w hw) d n (by omega)
      change step (n+2) row _ = _ at early
      rw [cons _ row,M.bind_apply,early]
      exact writeRows h w (admit w hw) d n (by omega) []⟩
  | _ => none

/-- Compare the target's actual linked scopes with the proposed rotation.
A matching list of row IDs alone is insufficient. -/
def observation? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  match left : work.left with
  | [peer,first] =>
    let h ← crossing? work.pair.before.ready peer first
    let ⟨right⟩ ← (MachineExchange.checkOrdered [first,peer] work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := h.supplier.ticks)
      intro w _ d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact h.rows w d n (by omega)⟩
  | [call,first,read] =>
    guard (call.stmt matches .expr (.call ..))
    let h ← check? ps work.pair.before.ready call first read
    let ⟨right⟩ ← (MachineExchange.checkOrdered [first,read,call] work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := max h.supplier.ticks h.dependent.ticks)
      intro w hw d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact h.rows w hw d n (by omega)⟩
  | call :: rows =>
    guard (call.stmt matches .expr (.call ..))
    let ⟨cost,⟨runs⟩⟩ ← series? ps call work.pair.before.ready rows
    let ⟨right⟩ ← (MachineExchange.checkOrdered (rows ++ [call]) work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := cost)
      intro w hw d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact runs w hw d n (by omega)⟩
  | [] => none

end EsmSplit.Approaches.Operations.HostRotation

end
