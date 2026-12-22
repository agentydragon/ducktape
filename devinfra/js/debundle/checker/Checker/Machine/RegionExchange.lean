module

public import Checker.Machine.Exchange
public import Checker.Machine.Object
public import Checker.Machine.Region
public import Checker.Ordered.Execution
public import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

namespace Debundle.Checker.MachineRegionExchange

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

/-- Each own property of this new ordinary object was introduced by
CreateDataPropertyOrThrow. A duplicate key replaces a configurable
property; its earlier initializer was still evaluated. -/
private def Ordinary (ps : List (PropertyKey × Property)) : Prop :=
  ∀ e ∈ ps, ∃ v, e.2 = .data v true true true

private theorem Ordinary.set {ps} (ok : Ordinary ps) (k : PropertyKey) (v : Val) :
    Ordinary (setOwn ps k (.data v true true true)) := by
  intro e mem
  unfold setOwn at mem
  split at mem
  · obtain ⟨⟨key,p⟩,h,rfl⟩ := List.mem_map.mp mem
    by_cases same : (key == k) = true
    · exact ⟨v, by simp [same]⟩
    · simpa [same] using ok (key,p) h
  · rcases List.mem_append.mp mem with h | h
    · exact ok e h
    · simp only [List.mem_singleton] at h
      exact ⟨v,by subst e; rfl⟩

private theorem Ordinary.get {ps} (ok : Ordinary ps) {k p} (hit : ps.lookup k = some p) :
    ∃ v, p = .data v true true true := by
  induction ps with
  | nil => contradiction
  | cons hd tail ih =>
    obtain ⟨key,q⟩ := hd
    simp only [List.lookup] at hit
    split at hit
    · cases hit; exact ok (key,p) List.mem_cons_self
    · exact ih (fun e h => ok e (List.mem_cons_of_mem _ h)) hit

private def Fresh (s : State w) (a : Addr) : Prop :=
  ∃ ps, s.objAt a = some {proto := some objectProto, props := ps} ∧ Ordinary ps

private theorem putData {s : State w} {a : Addr} (fresh : Fresh s a) (own : a.region ≠ 0)
    (key : String) (v : Val) :
    ∃ t, createData a (.str key) v s = .ok () t ∧ Fresh t a ∧ t.cells = s.cells := by
  obtain ⟨ps,obj,ok⟩ := fresh
  let o : Obj := {proto := some objectProto, props := ps}
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, obj, o]
  have desc : applyDesc (ps.lookup (.str key))
      {value := some v, writable := some true, enumerable := some true, configurable := some true} =
      .ok (some (.data v true true true)) := by
    cases hit : ps.lookup (.str key) with
    | none => rfl
    | some p =>
      obtain ⟨_,rfl⟩ := ok.get hit
      rfl
  let f := fun x : Obj => {x with props := setOwn x.props (.str key) (.data v true true true)}
  let t := {s with heap := s.heap.modify a.region (·.modify a.index (Obj.withWrite f))}
  refine ⟨t,?_,⟨_,?_,ok.set (.str key) v⟩,rfl⟩
  · simp only [createData, defineOwn, defineOwnWith, M.bind_apply, get, o, desc, writeObj_of_region own]
    rfl
  · have update : t.objAt a = (s.objAt a).map (Obj.withWrite f) := by
      simp only [t, State.objAt, Array.getElem?_modify, ↓reduceIte]
      cases s.heap[a.region]? <;> simp [Array.getElem?_modify]
    rw [update, obj]
    rfl

/-- A closed field initializer may take several ticks (for example `!0`).
Adding data properties to a fresh ordinary object never changes the binding
cells that the final assignment will use. -/
private structure PlainFields (env : Env) (ps : List PropDef) where
  cost : Nat
  run : ∀ {w} (s : State w) (a : Addr), a.region ≠ 0 → Fresh s a →
    ∃ t, t.cells = s.cells ∧ ∀ n k, Machine.run (n+cost) (.props env a ps, .objectDone a :: k) s =
      Machine.run n (.ret (.val (.obj a)), k) t

private def plainFields? (env : Env) : (ps : List PropDef) → Option (PlainFields env ps)
  | [] => some ⟨2, fun s _ _ _ => ⟨s,rfl,fun _ _ => rfl⟩⟩
  | .init (.str text) rhs :: ps => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let value ← MachineLiteralBudget.plain? (initialState World.probe 0 []) rhs
    let tail ← plainFields? env ps
    return ⟨value.cost+5+tail.cost, by
      intro w s a own fresh
      obtain ⟨mid,wrote,next,cells⟩ := putData fresh own key value.value
      obtain ⟨t,kept,rest⟩ := tail.run mid a own next
      refine ⟨t,kept.trans cells,?_⟩
      intro n k
      rw [MachineObject.initStep decoded (value.run s env) wrote, ite_eq_right (by omega),
        show n+(value.cost+5+tail.cost)-(value.cost+5) = n+tail.cost by omega, rest]⟩
  | _ => none

/-- Complete a literal object assignment from any reached store with
space for the allocation and a writable destination. -/
def plainObject? (env : Env) (x : Name) (ps : List PropDef) (id : Nat) {dst : Addr}
    (bound : env.vars.lookup x = some dst) :
    Option (PLift (∀ {w} (s : State w), id+1 < s.heap.size →
      (∃ old, s.cellAt dst = some ⟨some old,true⟩) →
      ∃ n t, Machine.runUnits n [(id,.decl .var x (.obj ps),env)] s = .ok () t)) := do
  let fields ← plainFields? env ps
  return ⟨by
    intro w s fits active
    obtain ⟨old,live⟩ := active
    let start := {s with region := id+1}
    have available : start.region < start.heap.size := fits
    obtain ⟨a,t,made⟩ : ∃ a t, alloc {proto := some objectProto, props := []} start = .ok a t := by
      simp only [alloc, Array.getElem?_eq_getElem available]
      exact ⟨_,_,rfl⟩
    have nz : a.region ≠ 0 := by rw [alloc_region made]; exact Nat.succ_ne_zero _
    obtain ⟨u,cells,read⟩ := fields.run t a nz ⟨[],alloc_objAt made,by simp [Ordinary]⟩
    have kept : u.cellAt dst = some ⟨some old,true⟩ := by
      simp only [State.cellAt,cells]
      unfold alloc at made
      split at made
      · cases made; exact live
      · cases made
    have run : ∃ z, Machine.execStmt (2+fields.cost+2) env (.decl .var x (.obj ps))
        start = .ok .normal z := by
      rw [MachineObject.objectRun made]
      simp only [M.bind_apply, read]
      change ∃ z, ((Next.over [] <$> guarded (do
        writeVar env x (.obj a)
        give (.flow .normal))) >>= Machine.run 1 >>= Ret.flow?) u = .ok .normal z
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, SharedPrefix.writeLive bound kept]
      exact ⟨_,rfl⟩
    obtain ⟨z,ran⟩ := run
    refine ⟨2+fields.cost+2,{z with region := 0},?_⟩
    rw [Machine.runUnits, M.bind_apply, inRegion_of (id := id) (s := s) ran]
    rfl⟩

private structure RecordInputs (env : Env) (ps : List PropDef) where
  reads : List Addr
  frame : ∀ {w r} {R : Addr → Prop}, (∀ c ∈ reads, R c) → MachineRegion.Fields w r R env ps
  run : ∀ {w} (s : State w) (a : Addr), a.region ≠ 0 → Fresh s a → Initialized reads s →
    ∃ t, ∀ n k, Machine.run (n+6*ps.length+2) (.props env a ps, .objectDone a :: k) s =
      Machine.run n (.ret (.val (.obj a)), k) t

private def fields? (env : Env) : (ps : List PropDef) → Option (RecordInputs env ps)
  | [] => some ⟨[], fun _ => MachineRegion.Fields.nil, fun s _ _ _ _ => ⟨s,fun _ _ => rfl⟩⟩
  | .init (.str text) rhs :: ps => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let src ← SharedPrefix.resolveSource? env rhs
    let tail ← fields? env ps
    return ⟨src.reads ++ tail.reads, by
      intro w r R seen
      exact MachineRegion.Fields.init (MachineRegion.Operand.literal (v := .str text) rfl)
        (sourceOperand src (fun c mem => seen c (List.mem_append_left _ mem)))
        (tail.frame (fun c mem => seen c (List.mem_append_right _ mem))), by
      intro w s a own fresh live
      obtain ⟨v,head⟩ := sourceRead (s := s) src (fun c mem => live c (List.mem_append_left _ mem))
      obtain ⟨mid,wrote,next,cells⟩ := putData fresh own key v
      have kept : Initialized tail.reads mid := by
        intro c mem
        simp only [State.cellAt,cells]
        exact live c (List.mem_append_right _ mem)
      obtain ⟨t,rest⟩ := tail.run mid a own next kept
      refine ⟨t,?_⟩
      intro n k
      rw [List.length_cons, MachineObject.initStep decoded head wrote, ite_eq_right (by omega),
        show n+6*(ps.length+1)+2-(1+5) = n+6*ps.length+2 by omega, rest]⟩
  | _ => none

private theorem record {env : Env} {x : Name} {ps : List PropDef}
    {id peer : Nat} {dst : Addr} (fields : RecordInputs env ps)
    (bound : env.vars.lookup x = some dst) (own : dst.region = id+1)
    (away : ∀ c ∈ fields.reads, c.region ≠ peer+1) :
    Row w (id,.decl .const x (.obj ps),env) peer fields.reads := by
  refine ⟨away, fun n => MachineRegion.declaration
    (MachineRegion.Operand.record (fields.frame away))
    (fun c h => by rw [bound] at h; cases h; exact own) _ n, ?_⟩
  intro n s live fits
  let start := {s with region := id+1}
  have available : start.region < start.heap.size := fits
  obtain ⟨a, t, made⟩ : ∃ a t, alloc {proto := some objectProto, props := []} start = .ok a t := by
    simp only [alloc, Array.getElem?_eq_getElem available]
    exact ⟨_, _, rfl⟩
  have nz : a.region ≠ 0 := by rw [alloc_region made]; exact Nat.succ_ne_zero _
  have kept : Initialized fields.reads t := by
    unfold alloc at made
    split at made
    · cases made; exact live
    · cases made
  obtain ⟨u,read⟩ := fields.run t a nz ⟨[],alloc_objAt made,by simp [Ordinary]⟩ kept
  have run : ∃ t, Machine.execStmt (n+2+6*ps.length+2+2) env (.decl .const x (.obj ps))
      start = .ok .normal t := by
    rw [MachineObject.objectRun made]
    simp only [M.bind_apply, read]
    change ∃ t, ((Next.over [] <$> guarded (do
      initVar env x (.obj a)
      give (.flow .normal))) >>= Machine.run (n+1) >>= Ret.flow?) u = .ok .normal t
    simp only [initVar, bound]
    exact ⟨_, rfl⟩
  obtain ⟨_,ok⟩ := run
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
      | .obj ps =>
        let fields ← fields? env ps
        return ⟨fields.reads, ⟨fun _ _ away => shape ▸ record fields bound own away⟩⟩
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

end Debundle.Checker.MachineRegionExchange
end
