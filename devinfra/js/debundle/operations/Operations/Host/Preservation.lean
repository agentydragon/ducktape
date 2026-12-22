module

public import Operations.Host.Rotation
public import Operations.Projected.Stop
public import Operations.Machine.ArgumentFrame
public import Operations.Machine.Exchange
public import Operations.Machine.Schedule
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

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

def unrelated (r : Nat) (src : Addr) (u : LinkedUnit) : Bool :=
  u.id+1 != r && u.id+1 != src.region && MachineScope.supported u.stmt &&
    (u.env.capture u.stmt.free).nodes.all (readArgumentAllowed r src)

/-- The actual prologue may run arbitrary functions. On its normal path
protect the source and the alias row, including roots held by queued jobs. -/
theorem beforeAlias {r : Nat} {src : Addr} {pre : List LinkedUnit} {s t : State w} {n : Nat}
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

theorem SameAt.append {n : Nat} {a b : List LinkedUnit} {start : State w}
    (h : SameAt (Machine.runUnits n a start) (Machine.runUnits n b start)) (tail : List LinkedUnit) :
    SameAt (Machine.runUnits n (a ++ tail) start) (Machine.runUnits n (b ++ tail) start) := by
  rw [MachineExchange.append, MachineExchange.append]
  exact h.bind _

end EsmSplit.Approaches.Operations.HostRotation
end
