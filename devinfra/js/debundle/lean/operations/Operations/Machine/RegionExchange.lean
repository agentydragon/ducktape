module

public import Operations.Machine.Exchange
public import Operations.Machine.Object
public import Operations.Machine.Region
public import Operations.Ordered.Execution
public import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

namespace EsmSplit.Approaches.Operations.MachineRegionExchange

open CoreJS CoreJS.Machine

abbrev rowAction (n : Nat) (u : LinkedUnit) : M w Flow :=
  CoreJS.inRegion u.id (Machine.execStmt n u.env u.stmt)

/-- GetBindingValue needs an initialized source only for a row that actually reads it. -/
@[expose] def Initialized (src : Option Addr) (s : State w) : Prop :=
  ∀ c, src = some c → ∃ v mutable_, s.cellAt c = some ⟨some v, mutable_⟩

private theorem noRead (s : State w) : Initialized none s := by simp [Initialized]

/-- In a state with an allocated heap region this row either exhausts its
budget or succeeds locally. Its peer cannot change the read bindings. -/
structure Row (w : World) (u : LinkedUnit) (peer : Nat) (src : Option Addr := none) : Prop where
  away : ∀ c, src = some c → c.region ≠ peer+1
  frame : ∀ n, Local (u.id+1) (fun c => c.region ≠ peer+1)
    (Machine.execStmt n u.env u.stmt : M w Flow)
  completes : ∀ (n : Nat) (s : State w), Initialized src s → u.id+1 < s.heap.size →
    ∃ (m : Nat) (f : Flow) (t : State w), n ≤ m ∧ rowAction m u s = .ok f t

private theorem Row.outcome (a : Row w u peer src) (n : Nat) (s : State w) (live : Initialized src s)
    (fits : u.id+1 < s.heap.size) :
    rowAction n u s = .fuel ∨ ∃ f t, rowAction n u s = .ok f t ∧ t.heap.size = s.heap.size := by
  obtain ⟨m, f, t, le, ok⟩ := a.completes n s live fits
  rcases Machine.Suspending.unitStep_le le u.id u.env u.stmt s with low | same
  · exact .inl low
  · have done := same.trans ok
    obtain ⟨H, C, rfl⟩ := (a.frame n).inRegion_put done
    exact .inr ⟨_, _, done, by simp [State.put]⟩

private theorem pairResult (a : Row w u v.id sa) (b : Row w v u.id sb) (n : Nat) (s : State w)
    (left : u.id+1 < s.heap.size) (right : v.id+1 < s.heap.size) (la : Initialized sa s) (lb : Initialized sb s) :
    Machine.runUnits n [u,v] s = .fuel ∨
    ∃ f g t z, rowAction n u s = .ok f t ∧ rowAction n v t = .ok g z := by
  change ((rowAction n u >>= fun _ => rowAction n v >>= fun _ => pure ()) s = _) ∨ _
  rw [M.bind_apply]
  rcases a.outcome n s la left with h | ⟨f,t,h,size⟩
  · simp [h]
  · have keep : Initialized sb t := by
      obtain ⟨H,C,rfl⟩ := (a.frame n).inRegion_put h
      intro c hit
      obtain ⟨v,m,hc⟩ := lb c hit
      exact ⟨v,m,(State.cellAt_put s _ H C c).trans (by rw [ite_eq_right (b.away c hit)]; exact hc)⟩
    rcases b.outcome n t keep (size ▸ right) with k | ⟨g,z,k,_⟩
    · simp [h, M.bind_apply, k]
    · exact .inr ⟨_,_,_,_,h,k⟩

/-- Locality transfers each successful pair, in either direction. Totality
up to fuel is essential: two unrelated model stops need not commute. -/
theorem commute (a : Row w u v.id sa) (b : Row w v u.id sb) (apart : u.id ≠ v.id)
    (s : State w) (left : u.id+1 < s.heap.size) (right : v.id+1 < s.heap.size) (n : Nat)
    (la : Initialized sa s := by exact noRead _) (lb : Initialized sb s := by exact noRead _) :
    Machine.runUnits n [u,v] s = Machine.runUnits n [v,u] s := by
  have swap {i j : LinkedUnit} {si sj} (x : Row w i j.id si) (y : Row w j i.id sj) (diff : i.id ≠ j.id)
      {f g t z} (first : rowAction n i s = .ok f t) (second : rowAction n j t = .ok g z) :
      Machine.runUnits n [i,j] s = Machine.runUnits n [j,i] s := by
    obtain ⟨_, one, two⟩ := local_inRegion_commute diff (x.frame n) (y.frame n)
      (fun _ h => h) (fun _ h => h) s t z f g first second
    change ((rowAction n i >>= fun _ => rowAction n j >>= fun _ => pure ()) s) =
      ((rowAction n j >>= fun _ => rowAction n i >>= fun _ => pure ()) s)
    simp only [M.bind_apply, first, second, show rowAction n j s = _ from one,
      show rowAction n i _ = _ from two]
  rcases pairResult a b n s left right la lb with l | ⟨_,_,_,_,first,second⟩
  · rcases pairResult b a n s right left lb la with r | ⟨_,_,_,_,first,second⟩
    · exact l.trans r.symm
    · exact (swap b a apart.symm first second).symm
  · exact swap a b apart first second

private theorem allocated {s : State w} {env : Env} {x : Name} {dest : Addr}
    (bound : env.vars.lookup x = some dest) (o : Obj) (n : Nat) (inside : s.region < s.heap.size) :
    ∃ t, ((OrderedMachine.arrayRun env .const x o (n+3) >>= Ret.flow?) s) = .ok .normal t := by
  rw [OrderedMachine.arrayRun, bind_assoc]
  simp only [M.bind_apply, alloc, Array.getElem?_eq_getElem inside]
  change ∃ t, ((Next.over [] <$> guarded (do
    initVar env x (.obj ⟨s.region,s.heap[s.region].size⟩)
    give (.flow .normal))) >>= Machine.run (n+1) >>= Ret.flow?) _ = .ok .normal t
  simp only [initVar, bound]
  exact ⟨_, rfl⟩

/-- The existing literal array law supplies eventual completion for dense
and sparse arrays alike. The region and destination are from the linked row. -/
theorem literalArray {env : Env} {x : Name} {e : Expr} {o : Obj} {cost id peer : Nat} {dest : Addr}
    (array : OrderedMachine.array? e = some (cost,o)) (bound : env.vars.lookup x = some dest)
    (own : dest.region = id+1) (operand : MachineRegion.Operand w (id+1)
      (fun c => c.region ≠ peer+1) env e) : Row w (id,.decl .const x e,env) peer := by
  refine ⟨by simp, fun n => MachineRegion.declaration operand (fun c h => by
    rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s _ fits
  have inside : id+1 < s.heap.size := fits
  have run : ∃ t, Machine.execStmt (n+3+cost+2) env (.decl .const x e)
      {s with region := id+1} = .ok .normal t := by
    rw [OrderedMachine.arrayDecl array, Nat.add_sub_cancel]
    exact allocated bound o n inside
  obtain ⟨t, ok⟩ := run
  exact ⟨_, _, _, by omega, inRegion_of ok⟩

/-- A lexical read inside an array uses the value of its linked source cell.
The peer may allocate, but may not own the region containing that cell. -/
theorem readArray {env : Env} {x y : Name} {dst src : Addr} {id peer : Nat}
    (bound : env.vars.lookup x = some dst) (own : dst.region = id+1)
    (source : env.vars.lookup y = some src) (away : src.region ≠ peer+1) :
    Row w (id,.decl .const x (.arr [.var y]),env) peer (some src) := by
  have operand : MachineRegion.Operand w (id+1) (fun c => c.region ≠ peer+1) env (.arr [.var y]) :=
    MachineRegion.Operand.array (MachineRegion.Elements.cons rfl
      (MachineRegion.Operand.read (fun c h => by rw [source] at h; cases h; exact away))
      MachineRegion.Elements.nil) none
  refine ⟨by intro c h; cases h; exact away, fun n => MachineRegion.declaration operand
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s live fits
  obtain ⟨v, m, cell⟩ := live src rfl
  let start := {s with region := id+1}
  have read : readVar env y start = .ok v start := by
    have h : start.cellAt src = some ⟨some v,m⟩ := cell
    simp only [readVar, source, M.bind_apply, getState, h]; rfl
  obtain ⟨t,ok⟩ := allocated (s := start) bound (arrayObject [v]) n fits
  have ran : Machine.execStmt (n+2+8) env (.decl .const x (.arr [.var y])) start = .ok .normal t := by
    rw [OrderedMachine.readArray, bind_assoc, M.bind_apply, read]
    exact ok
  exact ⟨_, _, _, by omega, inRegion_of ran⟩

private theorem primitive {env : Env} {x : Name} {e : Expr} {v : Val} {dst : Addr} {id peer : Nat}
    (lit : e.literalValue? = some v) (bound : env.vars.lookup x = some dst) (own : dst.region = id+1) :
    Row w (id,.decl .const x e,env) peer := by
  refine ⟨by simp, fun n => MachineRegion.declaration (MachineRegion.Operand.literal lit)
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s _ _
  refine ⟨n+2+2, .normal, {s.assign dst v with region := 0}, by omega, ?_⟩
  exact (SharedPrefix.literalWrite (s := s) (id := id) (by decide : DeclKind.const ≠ .var)
    bound lit (n+2)).trans (ite_eq_right (by omega))

private theorem elements {es : List Expr} {vs : List Val} (h : OrderedMachine.elements? es = some vs) :
    MachineRegion.Elements w r R env es := by
  induction es generalizing vs with
  | nil => exact MachineRegion.Elements.nil
  | cons e es ih =>
    simp only [OrderedMachine.elements?, bind, Option.bind_eq_some_iff, pure, Option.some.injEq] at h
    obtain ⟨v, lit, rest, tail, _⟩ := h
    exact MachineRegion.Elements.cons (by cases e <;> first | rfl | contradiction)
      (MachineRegion.Operand.literal lit) (ih tail)

private theorem arrayOperand {e : Expr} {cost : Nat} {o : Obj} (hit : OrderedMachine.array? e = some (cost,o)) :
    MachineRegion.Operand w r R env e := by
  unfold OrderedMachine.array? at hit
  split at hit
  all_goals try contradiction
  all_goals
    simp only [bind, Option.bind_eq_some_iff, pure, Option.some.injEq] at hit
    obtain ⟨vs, vals, _⟩ := hit
    first | exact MachineRegion.Operand.array (elements vals) none
          | exact MachineRegion.Operand.array (elements vals) (some _)

/-- A fresh ordinary object accepts the first data property independently
of the host and the store left by the preceding rows. -/
private theorem putFirst {s : State w} {a : Addr} {key : String} {v : Val}
    (fresh : s.objAt a = some {proto := some objectProto, props := []}) (own : a.region ≠ 0) :
    ∃ t, createData a (.str key) v s = .ok () t := by
  have get : getNonProxyObj a s = .ok {proto := some objectProto, props := []} s := by
    simp [getNonProxyObj, fresh]
  simp only [createData, defineOwn, defineOwnWith, M.bind_apply, get, writeObj_of_region own]
  exact ⟨_, rfl⟩

private theorem oneField {env : Env} {x : Name} {rhs : Expr} {v : Val} {key : String} {text : JSString}
    {id peer : Nat} {dst : Addr} (decoded : text.toString? = some key)
    (value : rhs.literalValue? = some v) (bound : env.vars.lookup x = some dst) (own : dst.region = id+1) :
    Row w (id,.decl .const x (.obj [.init (.str text) rhs]),env) peer := by
  refine ⟨by simp, fun n => MachineRegion.declaration
    (MachineRegion.Operand.record (MachineRegion.Fields.init
      (MachineRegion.Operand.literal (v := .str text) rfl)
      (MachineRegion.Operand.literal value) MachineRegion.Fields.nil))
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s _ fits
  let start := {s with region := id+1}
  have available : start.region < start.heap.size := fits
  obtain ⟨a, t, made⟩ : ∃ a t, alloc {proto := some objectProto, props := []} start = .ok a t := by
    simp only [alloc, Array.getElem?_eq_getElem available]
    exact ⟨_, _, rfl⟩
  have nz : a.region ≠ 0 := by rw [alloc_region made]; exact Nat.succ_ne_zero _
  obtain ⟨u, wrote⟩ := putFirst (key := key) (v := v) (alloc_objAt made) nz
  have run : ∃ t, Machine.execStmt (n+10+2) env (.decl .const x (.obj [.init (.str text) rhs]))
      start = .ok .normal t := by
    rw [MachineObject.objectRun made]
    simp only [M.bind_apply, MachineObject.initStep decoded (MachineProjection.Reads.literal value) wrote,
      ite_eq_right (show ¬n+10 < 1+5 by omega), show n+10-(1+5) = n+4 by omega]
    change ∃ t, ((Next.over [] <$> guarded (do
      initVar env x (.obj a)
      give (.flow .normal))) >>= Machine.run (n+1) >>= Ret.flow?) u = .ok .normal t
    simp only [initVar, bound]
    exact ⟨_, rfl⟩
  obtain ⟨u, ok⟩ := run
  exact ⟨_, _, _, by omega, inRegion_of ok⟩

/-- Classify a linked declaration once. A closed row has no source premise;
a variable element names exactly the cell required by the same pair proof. -/
def row? (peer : Nat) : (u : LinkedUnit) → Option ((src : Option Addr) × PLift (∀ w, Row w u peer src))
  | (id,.decl .const x e,env) => do
    let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
    if own : dst.region = id+1 then
      match shape : e with
      | .obj [.init (.str text) rhs] =>
        let ⟨key, decoded⟩ ← text.toString?.attach
        let ⟨_, value⟩ ← rhs.literalValue?.attach
        return ⟨none, ⟨fun _ => shape ▸ oneField decoded value bound own⟩⟩
      | .arr [.var y] =>
        let ⟨src,found⟩ ← (env.vars.lookup y).attach
        if away : src.region ≠ peer+1 then return ⟨some src, ⟨fun _ => shape ▸ readArray bound own found away⟩⟩
        else none
      | e =>
        if let some ⟨_,lit⟩ := e.literalValue?.attach then
          return ⟨none, ⟨fun _ => shape ▸ primitive lit bound own⟩⟩
        let ⟨(_,_),array⟩ ← (OrderedMachine.array? e).attach
        return ⟨none, ⟨fun _ => shape ▸ literalArray array bound own (arrayOperand array)⟩⟩
    else none
  | _ => none

/-- Machine statements may allocate or call the host, but cannot resize the
outer table of allocation regions. Instantiate the existing machine frame
in a fresh region outside the source roots. -/
theorem prefixStore {s t : State w} {pre : List LinkedUnit} {n : Nat}
    (ran : Machine.runUnits n pre s = .ok () t) : t.heap.size = s.heap.size ∧
      ∀ c, (s.cellAt c).isSome → (t.cellAt c).isSome := by
  induction pre generalizing s with
  | nil => cases ran; exact ⟨rfl, fun _ h => h⟩
  | cons u us ih =>
    obtain ⟨_, _, first, rest⟩ := bind_ok ran
    obtain ⟨mid, done, rfl⟩ := inRegion_ok_state first
    let start := {s with region := u.id+1}
    obtain ⟨r, nz, outside, safe, access⟩ := existsUnusedRegion start u.env.nodes
    have away : Away r (fun _ => False) (fun node => node.addr.region ≠ r) :=
      ⟨fun _ h => h, fun _ _ h => h⟩
    have frames := machineFrames (W := w) (G := fun _ => True) n away
      (fun _ h => h.1) (fun _ h => h.1) (fun _ => Ne.symm nz)
    have statement := (frames.execute [] (by simp) (.stmt u.env u.stmt, []) ⟨safe, savedRoots_nil⟩).bind
      fun _ ok => ok.flow_frame
    let keep := fun (t : State w) => t.heap.size = start.heap.size ∧
      ∀ c, (start.cellAt c).isSome → (t.cellAt c).isSome
    have kept := (statement.preserves start access ⟨outside, trivial⟩).mapState
      (P := keep) fun _ h => ⟨h.regions.1, h.live⟩
    change Machine.execStmt n u.env u.stmt start = .ok _ mid at done
    change (Machine.execStmt n u.env u.stmt start).StateOutcome keep at kept
    rw [done] at kept
    obtain ⟨size,live⟩ := ih rest
    exact ⟨size.trans kept.1, fun c h => live c (kept.2 c h)⟩

/-- The per-crossing callback only needs the allocation bounds at the
initial linked state, regardless of what the preceding async call does. -/
theorem afterPrefix {s t : State w} {pre : List LinkedUnit} {n : Nat}
    (a : Row w u v.id) (b : Row w v u.id) (apart : u.id ≠ v.id)
    (left : u.id+1 < s.heap.size) (right : v.id+1 < s.heap.size)
    (ran : Machine.runUnits n pre s = .ok () t) :
    Machine.runUnits n [u,v] t = Machine.runUnits n [v,u] t := by
  have size := (prefixStore ran).1
  exact commute a b apart t (size ▸ left) (size ▸ right) n

/-- After the last successful lexical literal write the resolved slot is
initialized. Its existence, but not its previous value, survives any earlier
successful prefix. -/
theorem afterWrite {s t : State w} {pre : List LinkedUnit} {n : Nat}
    (written : MachineExchange.Write seed) (present : (s.cellAt written.cell).isSome)
    (done : Machine.runUnits n (pre ++ [seed]) s = .ok () t) : Initialized (some written.cell) t := by
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right n 2) (pre ++ [seed]) s
  rw [done] at more
  have ran := (more.resolve_left (by simp)).symm
  rw [MachineExchange.append] at ran
  obtain ⟨_, mid, first, last⟩ := bind_ok ran
  have live := (prefixStore first).2 _ present
  change ((rowAction (n+2) seed >>= fun _ => pure ()) mid) = .ok () t at last
  rw [M.bind_apply, show rowAction (n+2) seed mid = _ from written.budget w n mid] at last
  by_cases low : n < 2
  · rw [ite_eq_left low] at last; contradiction
  · rw [ite_eq_right low] at last
    cases last
    intro c hc
    cases hc
    cases atCell : mid.cellAt written.cell with
    | none => simp [atCell] at live
    | some b =>
      exact ⟨written.value, b.mutable, (State.cellAt_assign_self mid written.cell written.value).trans (by simp [atCell])⟩

/-- Recover a crossing reading the immediately preceding successful write.
Any earlier prefix can contain calls; only the linked slot's presence,
not its value, must survive that prefix. -/
theorem afterSeed {s t : State w} {pre : List LinkedUnit} {n : Nat}
    (a : Row w u v.id) (b : Row w v u.id (some writtenCell)) (apart : u.id ≠ v.id)
    (written : MachineExchange.Write seed) (same : written.cell = writtenCell)
    (present : (s.cellAt written.cell).isSome)
    (left : u.id+1 < s.heap.size) (right : v.id+1 < s.heap.size)
    (ran : Machine.runUnits n (pre ++ [seed]) s = .ok () t) :
    Machine.runUnits n [u,v] t = Machine.runUnits n [v,u] t := by
  subst writtenCell
  have size := (prefixStore ran).1
  exact commute a b apart t (size ▸ left) (size ▸ right) n (noRead t) (afterWrite written present ran)

open CoreJS.LinkedBehavior MachineExchange

/-- Orient a singleton read on the right. Its source is the binding written
by the last prefix row, not merely a cell with the expected value. -/
private def seeded? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit)
    (ra : ∀ w, Row w a b.id) (rb : ∀ w, Row w b a.id (some cell)) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  match shape : pre.reverse with
  | [] => none
  | seed :: rest => do
    let write ← write? seed
    if h : a.id ≠ b.id ∧ write.cell = cell ∧ (ready.cellAt write.cell).isSome ∧
        a.id+1 < ready.heap.size ∧ b.id+1 < ready.heap.size then
      return ⟨by
        intro w n s hit mid ran
        obtain ⟨d,rfl⟩ := hit
        have eq : pre = rest.reverse ++ [seed] := by
          simpa using congrArg List.reverse shape
        rw [eq] at ran
        exact afterSeed (pre := rest.reverse) (ra w) (rb w) h.1 write h.2.1
          h.2.2.1 h.2.2.2.1 h.2.2.2.2 ran⟩
    else none

def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let left ← row? b.id a
  let right ← row? a.id b
  match left, right with
  | ⟨none, ⟨ra⟩⟩, ⟨none, ⟨rb⟩⟩ =>
    if ok : a.id ≠ b.id ∧ a.id+1 < ready.heap.size ∧ b.id+1 < ready.heap.size then
      return ⟨by
        intro w n s hit mid ran
        obtain ⟨d,rfl⟩ := hit
        exact afterPrefix (ra w) (rb w) ok.1 ok.2.1 ok.2.2 ran⟩
    else none
  | ⟨none, ⟨ra⟩⟩, ⟨some _, ⟨rb⟩⟩ => seeded? ready pre a b ra rb
  | ⟨some _, ⟨ra⟩⟩, ⟨none, ⟨rb⟩⟩ =>
    let ⟨law⟩ ← seeded? ready pre b a rb ra
    return ⟨fun w n s hs mid ran => (law w n s hs mid ran).symm⟩
  | _, _ => none

end EsmSplit.Approaches.Operations.MachineRegionExchange
end
