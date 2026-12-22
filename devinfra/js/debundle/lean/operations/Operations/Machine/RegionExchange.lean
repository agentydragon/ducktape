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
@[expose] def Initialized (src : List Addr) (s : State w) : Prop :=
  ∀ c ∈ src, ∃ v mutable_, s.cellAt c = some ⟨some v, mutable_⟩

private theorem noRead (s : State w) : Initialized [] s := by simp [Initialized]

/-- In a state with an allocated heap region this row either exhausts its
budget or succeeds locally. Its peer cannot change the read bindings. -/
structure Row (w : World) (u : LinkedUnit) (peer : Nat) (src : List Addr := []) : Prop where
  away : ∀ c ∈ src, c.region ≠ peer+1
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

/-- A scalar declaration and a data field use the same one-step
GetValue. Resolve the address once, then read it at the point of use. -/
private theorem sourceRead {env : Env} {e : Expr} (src : SharedPrefix.Source env e)
    {s : State w} (live : Initialized src.reads s) :
    ∃ v, MachineProjection.Reads s env e 1 v := by
  cases src with
  | literal v hit => exact ⟨v, MachineProjection.Reads.literal hit⟩
  | alias y c bound =>
    obtain ⟨v, m, cell⟩ := live c List.mem_cons_self
    exact ⟨v, MachineProjection.Reads.named (by
      simp only [readVar, bound, M.bind_apply, getState, cell]
      rfl)⟩

private theorem sourceOperand {env : Env} {e : Expr} (src : SharedPrefix.Source env e)
    {R : Addr → Prop} (reads : ∀ c ∈ src.reads, R c) :
    MachineRegion.Operand w r R env e := by
  cases src with
  | literal _ hit => exact MachineRegion.Operand.literal hit
  | alias y c bound =>
    exact MachineRegion.Operand.read (fun a h => by rw [bound] at h; cases h; exact reads c List.mem_cons_self)

private theorem scalar {env : Env} {x : Name} {e : Expr} {id peer : Nat} {dst : Addr}
    (src : SharedPrefix.Source env e) (bound : env.vars.lookup x = some dst) (own : dst.region = id+1)
    (away : ∀ c ∈ src.reads, c.region ≠ peer+1) :
    Row w (id,.decl .const x e,env) peer src.reads := by
  refine ⟨away, fun n => MachineRegion.declaration (sourceOperand src away)
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s live _
  obtain ⟨v, read⟩ := sourceRead (s := {s with region := id+1}) src live
  refine ⟨n+4, .normal, {s.assign dst v with region := 0}, by omega, ?_⟩
  exact (read.declarationBudget (kind := .const) (id := id) (s := s) bound
    (by intro h; cases h) (n+4)).trans (ite_eq_right (by omega))

/-- ArrayAccumulation of ordinary elements. The list records addresses,
not values: GetValue uses the store at the declaration. -/
structure ArrayInputs (env : Env) (es : List Expr) where
  reads : List Addr
  frame : ∀ {w r} {R : Addr → Prop}, (∀ c ∈ reads, R c) → MachineRegion.Elements w r R env es
  run : ∀ {w} (s : State w), Initialized reads s → ∃ vs, ∀ n k,
    Machine.run (n+4*es.length+1) (.args env es,k) s = Machine.run n (.ret (.vals vs),k) s

private def inputs? (env : Env) : (es : List Expr) → Option (ArrayInputs env es)
  | [] => some ⟨[], fun _ => MachineRegion.Elements.nil, fun _ _ => ⟨[],fun _ _ => rfl⟩⟩
  | e :: es => do
    let src ← SharedPrefix.resolveSource? env e
    let tail ← inputs? env es
    have plain : e.argument = (false,e) := by
      cases src with
      | alias => rfl
      | literal _ h => cases e <;> first | rfl | contradiction
    return ⟨src.reads ++ tail.reads, by
      intro w r R seen
      exact MachineRegion.Elements.cons (congrArg Prod.fst plain)
        (sourceOperand src (fun c mem => seen c (List.mem_append_left _ mem)))
        (tail.frame (fun c mem => seen c (List.mem_append_right _ mem))), by
      intro w s live
      obtain ⟨v,head⟩ := sourceRead (s := s) src (fun c mem => live c (List.mem_append_left _ mem))
      obtain ⟨vs,rest⟩ := tail.run s (fun c mem => live c (List.mem_append_right _ mem))
      refine ⟨v :: vs,?_⟩
      intro n k
      rw [List.length_cons, show n+4*(es.length+1)+1 = n+1+4*es.length+1+1+1+1 by omega]
      change Machine.run (n+1+4*es.length+1+1+1)
        (.expr env e.argument.2,.argHead env e.argument.1 es :: k) s = _
      rw [plain]
      change Machine.run (n+1+4*es.length+1+1+1) (.expr env e,.argHead env false es :: k) s = _
      rw [head]
      change Machine.run (n+1+4*es.length+1) (.args env es,.argTail [v] :: k) s = _
      rw [rest]
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl⟩

theorem sourceArray {env : Env} {x : Name} {es : List Expr} {id peer : Nat} {dst : Addr}
    (items : ArrayInputs env es) (bound : env.vars.lookup x = some dst) (own : dst.region = id+1)
    (away : ∀ c ∈ items.reads, c.region ≠ peer+1) (holes : Option (List Nat)) :
    Row w (id,.decl .const x (match holes with
        | none => .arr es
        | some hs => .prim (.sparseArray hs) es),env) peer items.reads := by
  refine ⟨away, fun n => MachineRegion.declaration (MachineRegion.Operand.array (items.frame away) holes)
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s live fits
  let start := {s with region := id+1}
  obtain ⟨vs,run⟩ := items.run start live
  cases holes with
  | none =>
    obtain ⟨t,ok⟩ := allocated (s := start) bound (arrayObject vs) n fits
    refine ⟨n+3+4*es.length+1+2,.normal,_,by omega,inRegion_of (u := t) ?_⟩
    change (Machine.run (n+3+4*es.length+1) (.args env es, [.arrayDone,.declStmt env .const x])
      >>= Ret.flow?) start = _
    rw [M.bind_apply,run,← M.bind_apply,OrderedMachine.arrayValues]
    exact ok
  | some hs =>
    obtain ⟨t,ok⟩ := allocated (s := start) bound (sparseArrayObject hs vs) n fits
    refine ⟨n+3+4*es.length+1+2,.normal,_,by omega,inRegion_of (u := t) ?_⟩
    change (Machine.run (n+3+4*es.length+1) (.args env es, [.primArgs (.sparseArray hs),.declStmt env .const x])
      >>= Ret.flow?) start = _
    rw [M.bind_apply,run,← M.bind_apply,OrderedMachine.sparseValues]
    exact ok

/-- A fresh ordinary object accepts the first data property independently
of the host and the store left by the preceding rows. -/
private theorem putFirst {s : State w} {a : Addr} {key : String} {v : Val}
    (fresh : s.objAt a = some {proto := some objectProto, props := []}) (own : a.region ≠ 0) :
    ∃ t, createData a (.str key) v s = .ok () t := by
  have get : getNonProxyObj a s = .ok {proto := some objectProto, props := []} s := by
    simp [getNonProxyObj, fresh]
  simp only [createData, defineOwn, defineOwnWith, M.bind_apply, get, writeObj_of_region own]
  exact ⟨_, rfl⟩

private theorem oneField {env : Env} {x : Name} {rhs : Expr} {key : String} {text : JSString}
    {id peer : Nat} {dst : Addr} (decoded : text.toString? = some key)
    (src : SharedPrefix.Source env rhs) (bound : env.vars.lookup x = some dst) (own : dst.region = id+1)
    (away : ∀ c ∈ src.reads, c.region ≠ peer+1) :
    Row w (id,.decl .const x (.obj [.init (.str text) rhs]),env) peer src.reads := by
  refine ⟨away, fun n => MachineRegion.declaration
    (MachineRegion.Operand.record (MachineRegion.Fields.init
      (MachineRegion.Operand.literal (v := .str text) rfl)
      (sourceOperand src away) MachineRegion.Fields.nil))
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s live fits
  let start := {s with region := id+1}
  have available : start.region < start.heap.size := fits
  obtain ⟨a, t, made⟩ : ∃ a t, alloc {proto := some objectProto, props := []} start = .ok a t := by
    simp only [alloc, Array.getElem?_eq_getElem available]
    exact ⟨_, _, rfl⟩
  have nz : a.region ≠ 0 := by rw [alloc_region made]; exact Nat.succ_ne_zero _
  have kept : Initialized src.reads t := by
    unfold alloc at made
    split at made
    · cases made; exact live
    · cases made
  obtain ⟨v, read⟩ := sourceRead src kept
  obtain ⟨u, wrote⟩ := putFirst (key := key) (v := v) (alloc_objAt made) nz
  have run : ∃ t, Machine.execStmt (n+10+2) env (.decl .const x (.obj [.init (.str text) rhs]))
      start = .ok .normal t := by
    rw [MachineObject.objectRun made]
    simp only [M.bind_apply, MachineObject.initStep decoded read wrote,
      ite_eq_right (show ¬n+10 < 1+5 by omega), show n+10-(1+5) = n+4 by omega]
    change ∃ t, ((Next.over [] <$> guarded (do
      initVar env x (.obj a)
      give (.flow .normal))) >>= Machine.run (n+1) >>= Ret.flow?) u = .ok .normal t
    simp only [initVar, bound]
    exact ⟨_, rfl⟩
  obtain ⟨u, ok⟩ := run
  exact ⟨_, _, _, by omega, inRegion_of ok⟩

abbrev Isolated (u : LinkedUnit) (src : List Addr) :=
  ∀ w peer, (∀ c ∈ src, c.region ≠ peer+1) → Row w u peer src

/-- Classify a linked declaration once. A closed row has no source premise;
all other rows name every cell required by the same pair proof. -/
def classify? : (u : LinkedUnit) → Option ((src : List Addr) × PLift (Isolated u src))
  | (id,.decl .const x e,env) => do
    let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
    if own : dst.region = id+1 then
      match shape : e with
      | .obj [.init (.str text) rhs] =>
        let ⟨_, decoded⟩ ← text.toString?.attach
        let src ← SharedPrefix.resolveSource? env rhs
        return ⟨src.reads, ⟨fun _ _ away => shape ▸ oneField decoded src bound own away⟩⟩
      | .arr es =>
        let items ← inputs? env es
        return ⟨items.reads, ⟨fun _ _ away => shape ▸ sourceArray items bound own away none⟩⟩
      | .prim (.sparseArray hs) es =>
        let items ← inputs? env es
        return ⟨items.reads, ⟨fun _ _ away => shape ▸ sourceArray items bound own away (some hs)⟩⟩
      | _ =>
        let src ← SharedPrefix.resolveSource? env e
        return ⟨src.reads, ⟨fun _ _ away => scalar src bound own away⟩⟩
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

end EsmSplit.Approaches.Operations.MachineRegionExchange
end
