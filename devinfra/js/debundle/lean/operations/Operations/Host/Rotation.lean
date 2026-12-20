module

public import Operations.RecordRotation

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior MachineProjection

abbrev step {w : World} (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt)

/-- Compute the supplier in the linked state. A field read needs the fresh
object's identity; a numeric operand needs only its initialized binding. -/
structure Supplier (s : State World.probe) (first : LinkedUnit) where
  mid : State World.probe
  fresh : Option Addr
  ticks : Nat
  own : ∀ w n, Local (first.id+1) (fun _ => False) (Machine.execStmt n first.env first.stmt : M w Flow)
  run : ∀ w d fuel, ticks ≤ fuel → step fuel first (linkState w d s) = .ok .normal (linkState w d mid)

def supplier? (s : State World.probe) : (u : LinkedUnit) → Option (Supplier s u)
  | (id, .decl .var name (.num v), env) => do
    let ⟨dest,bound,live⟩ ← destination? s env name .var
    let ⟨own⟩ ← MachinePrivateReset.ownDeclaration? (id, .decl .var name (.num v), env)
    return ⟨{s.assign dest (.num v) with region := 0},none,4,own,by
      intro w d fuel enough
      have read : Reads {linkState w d s with region := id+1} env (.num v) 1 (.num v) := Reads.literal rfl
      exact (read.declarationBudget bound live.live fuel).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩
  | (id, .decl kind name (.func f), env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env name = true)) | none
    let budget ← MachineDeclaration.function? s (id,.decl kind name (.func f),env)
    return ⟨budget.next, none, budget.threshold,
      fun w => MachineRegion.declaration (MachineRegion.Operand.func f) (fun _ hit => inRegion_owns own hit) kind,
      fun w d fuel enough => (budget.run fuel w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩
  | (id, .decl kind name (.cls label self ctor ms), env) => do
    let .isTrue ok := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env name ∧
      literalClassMembers ms ∧ ms.all MachineRegion.simpleStatic)) | none
    let b ← MachineDeclaration.baseClass? s (id,.decl kind name (.cls label self ctor ms),env)
    return ⟨b.next,none,b.threshold,
      fun w => MachineRegion.declaration (MachineRegion.Operand.baseClass label self ctor ok.2.1 ok.2.2)
        (fun _ hit => inRegion_owns ok.1 hit) kind,
      fun w d fuel enough => (b.run fuel w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩
  | (id, .decl kind name (.obj fields), env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env name = true)) | none
    let ⟨budget,operand⟩ ← MachineObject.budget? s id kind name fields env
    let cell ← env.vars.lookup name
    let some ⟨some (.obj a),_⟩ := budget.next.cellAt cell | none
    return ⟨budget.next, some a, budget.threshold,
      fun w => MachineRegion.declaration (operand w) (fun _ hit => inRegion_owns own hit) kind,
      fun w d fuel enough => (budget.run fuel w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩
  | row => do
    let ⟨own⟩ ← MachinePrivateReset.ownDeclaration? row
    let b ← MachineDeclaration.scalar? s row
    return ⟨b.next,none,b.threshold,own,fun w d fuel enough =>
      (b.run fuel w trivial d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩

structure Crossing (s : State World.probe) (call first : LinkedUnit) where
  supplier : Supplier s first
  framed : ∀ w d n, ∃ A G, Away (first.id+1) (fun _ => False) A ∧
    Access [] A (linkState w d s) ∧ Runs G (first.id+1) (call.id+1) ∧
    ReachFrame G (first.id+1) (fun _ => False) [] A (FlowSafe A)
      (Machine.execStmt (n+2) call.env call.stmt : M w Flow)

open MachinePrivateReset in
def crossing? (s : State World.probe) (call first : LinkedUnit) :
    Option (Crossing s call first) := do
  let supply ← supplier? s first
  if ok : accessOk s [] (outsideRegion (first.id+1)) ∧ MachinePrivateReset.safe (first.id+1) call then
    return ⟨supply,by
      intro w d n
      refine ⟨Outside (first.id+1),fun _ => True,?_,accessOk_outsideRegion ok.1,?_,
        MachinePrivateReset.statementFrame (Nat.succ_ne_zero _) ok.2 n⟩
      · exact ⟨by intro node h; cases node <;> first | exact h | exact h.1, fun _ _ h => h⟩
      · simp only [MachinePrivateReset.safe, Bool.and_eq_true, bne_iff_ne] at ok
        exact ⟨ok.2.1.1,trivial⟩⟩
  else
    if ok : call.id+1 ≠ first.id+1 ∧ accessOk s [] (reachable call) ∧
        (call.env.capture call.stmt.free).nodes.all (reachable call) ∧ MachineScope.supported call.stmt then
      return ⟨supply,fun w d n => ⟨Within call,Region call,withinAway (Nat.succ_ne_zero _) ok.1,
        accessOk_sound ok.2.1,⟨ok.1,Or.inr rfl⟩,privateFrame (Nat.succ_ne_zero _) ok.1 ok.2.2.1 ok.2.2.2 n⟩⟩
    else none

structure Checked (ps : List HostPromise) (s : State World.probe) (call first read : LinkedUnit) extends Crossing s call first where
  dependent : RecordRotation.DependentWrite ps supplier.mid call read

def check? (ps : List HostPromise) (s : State World.probe) (call first read : LinkedUnit) :
    Option (Checked ps s call first read) := do
  let h ← crossing? s call first
  let dep ← RecordRotation.dependentWrite? ps h.supplier.mid h.supplier.fresh call read
  -- Other fields may allocate. Keep the moved read itself primitive.
  guard dep.value.primitive?.isSome
  return ⟨h,dep⟩

variable {s : State World.probe} {call first read : LinkedUnit} {w : World} {d : Display}
  {n : Nat}

/-- Move the supplier first. Replacing its region in the call's actual
reply gives the reached state for both orders, even if it allocated. -/
theorem Crossing.supply (h : Crossing s call first) (enough : h.supplier.ticks ≤ n+2)
    {flow : Flow} {out : State w}
    (ran : step (n+2) call (linkState w d s) = .ok flow out) :
    ∃ mid, step (n+2) first out = .ok .normal mid ∧
      step (n+2) call (linkState w d h.supplier.mid) = .ok flow mid := by
  let start := linkState w d s
  have init := h.supplier.run w d _ enough
  obtain ⟨A,G,_,closed,active,frame⟩ := h.framed w d n
  have atRow := frame.framesAt _ (closed.withRegion (call.id+1)) active
  have loc := h.supplier.own w (n+2)
  obtain ⟨heap,cells,eq⟩ := loc.inRegion_put init
  have moved : step (n+2) call (linkState w d h.supplier.mid) =
      .ok flow (out.put (first.id+1) heap cells) := by
    rw [eq]
    have same := atRow.inRegion_replace heap cells
    unfold step at ran ⊢
    rw [ran] at same
    rw [CoreJS.inRegion_result] at same ⊢
    exact same
  obtain ⟨out',before,after⟩ := local_frame_inRegion_commuteOn
    (i := first.id) (j := call.id) (P := Access [] A) loc
    (fun _ access => frame.framesAt _ (access.withRegion _) active)
    start closed _ _ _ _ init moved
  rw [show out' = out from (Res.ok.inj (before.symm.trans ran)).2] at after
  exact ⟨_,after,moved⟩

theorem cons (fuel : Nat) (u : LinkedUnit) (tail : List LinkedUnit) (start : State w) :
    Machine.runUnits fuel (u :: tail) start =
      (step fuel u >>= fun _ => Machine.runUnits fuel tail) start := by
  cases u; rfl

/-- Both orders feed the exact same state to the remaining rows and to
any subsequent job checkpoint. Only the original call must have returned. -/
theorem Checked.returned (h : Checked ps s call first read)
    (hw : HostPromise.Worlds ps w) (enough : max h.supplier.ticks h.dependent.ticks ≤ n+2)
    {flow : Flow} {out : State w}
    (ran : step (n+2) call (linkState w d s) = .ok flow out) (tail : List LinkedUnit) :
    Machine.runUnits (n+2) (call :: first :: read :: tail) (linkState w d s) =
      Machine.runUnits (n+2) (first :: read :: call :: tail) (linkState w d s) := by
  have init : h.supplier.ticks ≤ n+2 := by omega
  have readable : h.dependent.ticks ≤ n+2 := by omega
  obtain ⟨mid,firstRun,moved⟩ := h.supply init ran
  obtain ⟨next,early,replay,late⟩ := h.dependent.transfer w hw d n flow mid readable moved
  have build := h.supplier.run w d _ init
  change step _ read _ = _ at early late
  change step _ call _ = _ at replay
  simp only [cons, M.bind_apply, ran, firstRun, build, early, late, replay]

open CoreJS.LinkedBehavior.JobObservation

/-- An unsuccessful peer skips all subsequent statements. Compare the
reply after a single region update, keeping any pending jobs in scope. -/
theorem acrossPut {start : State w} {r : Nat}
    (nz : r ≠ 0) (closed : CoreJS.Access [] (Outside r) start)
    (ok : MachinePrivateReset.safe r call) (heap : Array Obj) (cells : Array Binding)
    (roots : CheckpointRoots (Outside r) start)
    (abrupt : (step (n+2) call start).Abrupt) :
    (step (n+2) call (start.put r heap cells)).Abrupt ∧
      ∀ exit obs, Observes (Res.abruptAs (step (n+2) call start)) exit obs ↔
        Observes (Res.abruptAs (step (n+2) call (start.put r heap cells))) exit obs := by
  refine ⟨?_, MachinePrivateReset.observePut nz closed ok n heap cells roots⟩
  have frame := MachinePrivateReset.statementFrame (w := w) nz ok n
  simp only [MachinePrivateReset.safe, Bool.and_eq_true, bne_iff_ne] at ok
  have atRow := frame.framesAt _ (closed.withRegion (call.id+1)) ⟨ok.1.1,trivial⟩
  unfold step at abrupt ⊢
  rw [atRow.inRegion_replace]
  cases h : CoreJS.inRegion call.id (Machine.execStmt (n+2) call.env call.stmt) start <;>
    rw [h] at abrupt <;> exact abrupt

theorem assigned (start : State w) (dest : Addr) (v : Val) :
    ∃ heap cells, start.assign dest v = start.put dest.region heap cells := by
  refine ⟨start.heap[dest.region]?.getD #[],
    (start.cells[dest.region]?.getD #[]).modify dest.index fun b => { b with value := some v }, ?_⟩
  simp only [State.put, State.assign, set!_same rfl]
  rw [modify_eq_set! _ _ _ #[]]

theorem initial (w : World) (d : Display) (s : State World.probe) (r : Nat) :
    CheckpointRoots (Outside r) (linkState w d s) := by
  constructor <;> simp [linkState]

theorem Crossing.stopped (h : Crossing s call first)
    (enough : h.supplier.ticks ≤ n+2)
    (stops : (step (n+2) call (linkState w d s)).Abrupt) :
    (step (n+2) call (linkState w d h.supplier.mid)).Abrupt ∧
      ∀ exit obs, Observes (Res.abruptAs (step (n+2) call (linkState w d s))) exit obs ↔
        Observes (Res.abruptAs (step (n+2) call (linkState w d h.supplier.mid))) exit obs := by
  have init := h.supplier.run w d (n+2) enough
  obtain ⟨heap,cells,eq⟩ := (h.supplier.own w (n+2)).inRegion_put init
  obtain ⟨A,G,away,closed,active,frame⟩ := h.framed w d n
  have one := MachinePrivateReset.observeAway away closed active n frame heap cells
    (by constructor <;> simp [linkState])
  have moved : (step (n+2) call ((linkState w d s).put (first.id+1) heap cells)).Abrupt := by
    unfold step at stops ⊢
    rw [(frame.framesAt _ (closed.withRegion _) active).inRegion_replace]
    cases ran : CoreJS.inRegion call.id (Machine.execStmt (n+2) call.env call.stmt) (linkState w d s) <;>
      rw [ran] at stops <;> exact stops
  dsimp only at one
  have midEq : step (n+2) call (linkState w d h.supplier.mid) =
      step (n+2) call ((linkState w d s).put (first.id+1) heap cells) := by rw [eq]; rfl
  unfold step at midEq moved
  rw [← midEq] at moved one
  exact ⟨moved,one⟩

/-- The linked state starts with an empty checkpoint. The statement
frame protects both private regions even if a callback enqueues jobs. -/
theorem Checked.abrupt (h : Checked ps s call first read)
    (hw : HostPromise.Worlds ps w) (enough : max h.supplier.ticks h.dependent.ticks ≤ n+2)
    (stops : (step (n+2) call (linkState w d s)).Abrupt)
    (tail : List LinkedUnit) :
    let left := Machine.runUnits (n+2) (call :: first :: read :: tail) (linkState w d s)
    let right := Machine.runUnits (n+2) (first :: read :: call :: tail) (linkState w d s)
    left.Abrupt ∧ right.Abrupt ∧ ∀ exit obs, Observes left exit obs ↔ Observes right exit obs := by
  have init := h.supplier.run w d (n+2) (by omega)
  have write := h.dependent.step w hw d n (by omega)
  change step (n+2) read _ = _ at write
  obtain ⟨moved,one⟩ := h.stopped (by omega) stops
  obtain ⟨heap',cells',eq'⟩ := assigned (linkState w d h.supplier.mid) h.dependent.dest h.dependent.value
  obtain ⟨last,two⟩ := acrossPut h.dependent.nz
    (accessOk_outsideRegion (s := linkState w d h.supplier.mid) h.dependent.closed)
    h.dependent.safe heap' cells' (initial _ _ _ _) moved
  rw [← eq'] at last two
  dsimp only
  rw [cons, M.bind_abrupt stops, cons, M.bind_apply, init]
  change _ ∧ (Machine.runUnits (n+2) (read :: call :: tail) (linkState w d h.supplier.mid)).Abrupt ∧ _
  simp only [cons, M.bind_apply, write]
  have gone : ∀ {r : Res w Flow}, r.Abrupt → (Res.abruptAs (β := Unit) r).Abrupt := by
    intro r stop
    cases r <;> trivial
  have late : (step (n+2) call
      {(linkState w d h.supplier.mid).assign h.dependent.dest h.dependent.value with region := 0}).Abrupt := last
  have skip := M.bind_abrupt (f := fun _ => Machine.runUnits (n+2) tail) late
  rw [M.bind_apply] at skip
  exact ⟨gone stops, by rw [skip]; exact gone last, fun exit obs => by
    rw [skip]
    exact (one exit obs).trans (two exit obs)⟩

end EsmSplit.Approaches.Operations.HostRotation

end
