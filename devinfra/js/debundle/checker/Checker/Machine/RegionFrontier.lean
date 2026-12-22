module

import Checker.Machine.Declaration
public import Checker.Machine.Frontier
public import Checker.Machine.LiveBindings

public section

namespace Debundle.Checker.MachineRegionExchange

open CoreJS ScheduleFrontier MachineExchange MachineLiveBindings

/-- Cells and fresh objects written by a local row belong to its region.
A read conflicts with a write anywhere in its source region. -/
abbrev Frame (w : World) (u : LinkedUnit) (reads : List Nat) :=
  ∀ peer, peer+1 ∉ reads → ∀ n, Local (u.id+1) (fun c => c.region ≠ peer+1)
    (Machine.execStmt n u.env u.stmt : M w Flow)

def footprint (u : LinkedUnit) (reads : List Nat) : Access :=
  ⟨reads, [u.id+1]⟩

def Enabled (a : Action) (s : State w) : Prop :=
  a.effect = none ∨ ∃ reads, a.effect = some (footprint a.unit reads) ∧ Frame w a.unit reads ∧
    ∃ n t, Machine.runUnits n [a.unit] s = .ok () t

private theorem success {u : LinkedUnit} {s : State w} {src}
    (law : Isolated u src) (fits : u.id+1 < s.heap.size) (live : Initialized src s) :
    ∃ n t, Machine.runUnits n [u] s = .ok () t := by
  let peer := (src.map Addr.region).max?.getD 0
  have away : ∀ c ∈ src, c.region ≠ peer+1 := by
    intro c mem eq
    have le : c.region ≤ peer := List.le_max?_getD_of_mem (List.mem_map_of_mem mem)
    omega
  obtain ⟨n,_,t,_,ok⟩ := (law w peer away).completes 0 s live fits
  refine ⟨n,t,?_⟩
  obtain ⟨_,_,_⟩ := u
  simp only [rowAction,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt] at ok
  simp [Machine.runUnits,M.bind_apply,ok]
  rfl

/-- Success at one budget rules out any model stop at lower budgets. -/
private theorem outcome {s t : State w} {us n} (ran : Machine.runUnits n us s = .ok () t) (k : Nat) :
    Machine.runUnits k us s = .fuel ∨ Machine.runUnits k us s = .ok () t := by
  rcases Nat.le_total k n with le | le
  · exact (Machine.Suspending.runUnits_le le us s).imp_right (·.trans ran)
  have more := Machine.Suspending.runUnits_le le us s
  rw [ran] at more
  exact .inr (more.resolve_left (by simp)).symm

private theorem rotate {s t z : State w} {u v : LinkedUnit} {x y i j}
    (a : Frame w u x) (b : Frame w v y) (diff : u.id ≠ v.id)
    (left : v.id+1 ∉ x) (right : u.id+1 ∉ y)
    (one : Machine.runUnits i [u] s = .ok () t) (two : Machine.runUnits j [v] t = .ok () z) :
    ∃ mid, Machine.runUnits j [v] s = .ok () mid ∧ Machine.runUnits i [u] mid = .ok () z := by
  rw [Machine.runUnits] at one two
  obtain ⟨_,_,first,last⟩ := bind_ok one
  obtain ⟨_,_,second,finish⟩ := bind_ok two
  change Res.ok () _ = _ at last finish
  cases last
  cases finish
  obtain ⟨mid,h,k⟩ := local_inRegion_commute diff (a _ left i) (b _ right j)
    (fun _ h => h) (fun _ h => h) _ _ _ _ _ first second
  exact ⟨mid, by rw [Machine.runUnits, M.bind_apply, h]; rfl, by rw [Machine.runUnits, M.bind_apply, k]; rfl⟩

private theorem pair {s t z : State w} {u v : LinkedUnit} {i j k}
    (one : Machine.runUnits i [u] s = .ok () t) (two : Machine.runUnits j [v] t = .ok () z) :
    Machine.runUnits k [u,v] s = .fuel ∨ Machine.runUnits k [u,v] s = .ok () z := by
  change Machine.runUnits k ([u] ++ [v]) s = _ ∨ Machine.runUnits k ([u] ++ [v]) s = _
  rw [MachineExchange.append, M.bind_apply]
  rcases outcome one k with h | h
  · rw [h]; exact .inl rfl
  rw [h]
  exact outcome two k

/-- A frame provides both directions of successful replay. Use the
original intermediate state to witness the second row's precondition. -/
theorem exchange : ExchangeLaw (Enabled (w := w)) := by
  intro a b tail s apart start
  rw [ReadyFor] at start
  obtain ⟨_,_,hx,hy,reads,writes⟩ := apart
  rcases start.1 with no | ⟨x,ea,la,i,t,one⟩
  · rw [no] at hx; contradiction
  have more := start.2 i t one
  rw [ReadyFor] at more
  rcases more.1 with no | ⟨y,eb,lb,j,z,two⟩
  · rw [no] at hy; contradiction
  rw [ea] at hx
  rw [eb] at hy
  cases hx
  cases hy
  have different : a.unit.id ≠ b.unit.id := by
    have h := (writes (b.unit.id+1) List.mem_cons_self).2
    simpa [footprint,ne_comm] using h
  have left := (writes (b.unit.id+1) List.mem_cons_self).1
  have right : a.unit.id+1 ∉ y := fun h => reads _ h List.mem_cons_self
  obtain ⟨mid,first,second⟩ := rotate la lb different left right one two
  constructor
  · rw [ReadyFor]
    refine ⟨.inr ⟨y,eb,lb,j,mid,first⟩,?_⟩
    intro n u ran
    rcases outcome first n with h | h <;> rw [ran] at h
    · contradiction
    cases h
    rw [ReadyFor]
    refine ⟨.inr ⟨x,ea,la,i,z,second⟩,?_⟩
    intro k v done
    rcases outcome second k with h | h <;> rw [done] at h
    · contradiction
    cases h
    exact more.2 j _ two
  · intro k
    have flip {u v : LinkedUnit} {r q : List Nat} (a : Frame w u r) (b : Frame w v q)
        (diff : u.id ≠ v.id) (l : v.id+1 ∉ r) (h : u.id+1 ∉ q)
        (ok : Machine.runUnits k [u,v] s = .ok () z) : Machine.runUnits k [v,u] s = .ok () z := by
      change Machine.runUnits k ([u] ++ [v]) s = _ at ok
      rw [MachineExchange.append] at ok
      obtain ⟨⟨⟩,_,p,q⟩ := bind_ok ok
      obtain ⟨_,j,i⟩ := rotate a b diff l h p q
      change Machine.runUnits k ([v] ++ [u]) s = _
      rw [MachineExchange.append, M.bind_apply, j]
      exact i
    rcases pair (k := k) one two with low | ok
    · rcases pair (k := k) first second with short | ok
      · exact low.trans short.symm
      · exact (flip lb la (Ne.symm different) right left ok).trans ok.symm
    · exact ok.trans (flip la lb different left right ok).symm

/-- For each region, only its last writer can invalidate a binding fact.
All other regions retain the facts of their own last writer, or of the cut. -/
def atSource (f : Facts) (seen : Std.HashMap Nat Facts) (c : Addr) : Facts :=
  seen[c.region]?.getD f

def Known (f : Facts) (seen : Std.HashMap Nat Facts) (s : State w) : Prop :=
  ∀ c, (atSource f seen c).known c → ∃ v m, s.cellAt c = some ⟨some v,m⟩

theorem knownEntry {f : Facts} {s : State w} (held : f.Holds s) : Known f {} s := by
  intro c hit
  exact Facts.readable held (by simpa [atSource] using hit)

/-- A local declaration may use its binding proof for completion even
when it needs a writable destination. -/
structure LocalRow (f : Facts) (u : LinkedUnit) (size : Nat) (seen : Std.HashMap Nat Facts) (entry : Facts) where
  reads : List Nat
  frame : ∀ w, Frame w u reads
  done : ∀ {w} (s : State w), f.Holds s → s.heap.size = size → Known entry seen s →
    ∃ n t, Machine.runUnits n [u] s = .ok () t

private def fromBinding {f : Facts} {size seen entry} :
    (u : LinkedUnit) → MachineLiveBindings.Row f u → Option (LocalRow f u size seen entry)
  | (id,.decl kind x e,env), r => do
    if own : ∀ c ∈ (env.vars.lookup x).toList, c.region = id+1 then
      let ⟨locality⟩ ← MachineRegion.checkWith (id+1) (· ∈ r.reads) env e
      return ⟨r.reads.map Addr.region, by
        intro w peer away n
        have framed := MachineRegion.declaration (x := x) (locality w)
          (fun c h => own c (by simp [h])) kind n
        intro s t v z same ran
        exact framed s t v z ⟨same.region,same.region',same.heap,same.cells,
          fun c mem => same.reads c (fun eq => away (List.mem_map.mpr ⟨c,mem,eq⟩))⟩ ran,
        by
          intro w s h _ _
          obtain ⟨p,_,_⟩ := r.frame s h
          refine ⟨p.threshold,{s.assign p.cell p.value with region := 0},?_⟩
          rw [MachinePrefix.runCons _ [] (p.step p.threshold s (.refl _ _) rfl), ite_eq_right (Nat.lt_irrefl _)]
          rfl⟩
    else none
  | _, _ => none

/-- An anonymous closure without a prototype allocates one object. Its
captures are addresses, so it needs no values from the common prefix. -/
private def fromClosure {f : Facts} {size seen entry} :
    (u : LinkedUnit) → Option (LocalRow f u size seen entry)
  | (id, .decl .var x (.func fn), env) => do
    let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
    if ok : dst.region = id+1 ∧ id+1 < size ∧ f.mutableAt dst = true ∧
        fn.self = false ∧ fn.kind.hasOwnPrototype = false then
      return ⟨[], fun _ _ _ n => MachineRegion.declaration (MachineRegion.Operand.func fn)
        (fun c h => by rw [bound] at h; cases h; exact ok.1) .var n, by
        intro w s held eq _
        obtain ⟨old, live⟩ := Facts.writable held ok.2.2.1
        have fits : id+1 < s.heap.size := eq.symm ▸ ok.2.1
        have made : ∃ v t, makeFunc env fn fn.display {s with region := id+1} = .ok v t ∧
            t.cellAt dst = some ⟨some old,true⟩ := by
          simp only [makeFunc, selfScope, initSelf, ok.2.2.2.1, ok.2.2.2.2, Bool.false_eq_true,
            ↓reduceIte, pure_bind]
          rw [M.bind_apply]
          simp only [alloc, Array.getElem?_eq_getElem fits]
          refine ⟨_,_,rfl,?_⟩
          exact live
        obtain ⟨v,t,created,cell⟩ := made
        have step := SharedPrefix.varWrite (s := s) (id := id) bound cell 2
          (MachineDeclaration.functionTwo created .var x 2)
        refine ⟨4,{t.assign dst v with region := 0},?_⟩
        rw [Machine.runUnits, M.bind_apply, step, ite_eq_right (Nat.lt_irrefl _)]
        rfl⟩
    else none
  | _ => none

/-- Literal elements require no binding reads. The allocation touches only
the current heap region, leaving the destination writable for PutValue. -/
private def fromLiteralArray {f : Facts} {size seen entry} :
    (u : LinkedUnit) → Option (LocalRow f u size seen entry)
  | (id, .decl .var x e, env) => do
    let ⟨(cost, obj), hit⟩ ← (OrderedMachine.array? e).attach
    let ⟨dst, bound⟩ ← (env.vars.lookup x).attach
    if ok : dst.region = id+1 ∧ id+1 < size ∧ f.mutableAt dst = true then
      let ⟨locality⟩ ← MachineRegion.checkWith (id+1) (fun _ => False) env e
      return ⟨[], by
        intro w peer _ n
        have framed := MachineRegion.declaration (x := x) (locality w)
          (fun c h => by rw [bound] at h; cases h; exact ok.1) .var n
        intro s t v z same ran
        exact framed s t v z ⟨same.region,same.region',same.heap,same.cells,
          fun _ h => h.elim⟩ ran, by
        intro w s held eq _
        obtain ⟨old, live⟩ := Facts.writable held ok.2.2
        have fits : id+1 < s.heap.size := eq.symm ▸ ok.2.1
        let start := {s with region := id+1}
        have done : ∃ t, Machine.execStmt (cost+3+2) env (.decl .var x e) start = .ok .normal t := by
          rw [OrderedMachine.arrayDecl hit, Nat.add_sub_cancel_left, OrderedMachine.arrayRun, bind_assoc]
          simp only [M.bind_apply, start, alloc, Array.getElem?_eq_getElem fits]
          let v := Val.obj ⟨id+1,s.heap[id+1].size⟩
          change ∃ t, ((Machine.Next.over [] <$> Machine.guarded (do
            writeVar env x v
            Machine.give (.flow .normal))) >>= Machine.run 1 >>= Machine.Ret.flow?) _ = .ok .normal t
          simp only [map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply, writeVar, bound, getState,
            State.cellAt]
          unfold State.cellAt at live
          rw [live]
          exact ⟨_,rfl⟩
        obtain ⟨t, ran⟩ := done
        refine ⟨cost+3+2, {t with region := 0}, ?_⟩
        rw [Machine.runUnits, M.bind_apply, inRegion_of (id := id) (s := s) ran]
        rfl⟩
    else none
  | _ => none

private def fromPlainObject {f : Facts} {size seen entry} :
    (u : LinkedUnit) → Option (LocalRow f u size seen entry)
  | (id, .decl .var x (.obj ps), env) => do
    let ⟨dst, bound⟩ ← (env.vars.lookup x).attach
    if ok : dst.region = id+1 ∧ id+1 < size ∧ f.mutableAt dst = true then
      let ⟨done⟩ ← plainObject? env x ps id bound
      let ⟨locality⟩ ← MachineRegion.checkWith (id+1) (fun _ => False) env (.obj ps)
      return ⟨[], by
        intro w peer _ n
        have framed := MachineRegion.declaration (x := x) (locality w)
          (fun c h => by rw [bound] at h; cases h; exact ok.1) .var n
        intro s t v z same ran
        exact framed s t v z ⟨same.region,same.region',same.heap,same.cells,
          fun _ h => h.elim⟩ ran,
        fun s held eq _ => done s (eq.symm ▸ ok.2.1) (Facts.writable held ok.2.2)⟩
    else none
  | _ => none

private def fromRegion {f : Facts} {u : LinkedUnit} {size seen entry}
    (info : Evidence f u) : Option (LocalRow f u size seen entry) := do
  let ⟨src,⟨law⟩⟩ ← info.region.get
  if ok : u.id+1 < size ∧ ∀ c ∈ src, (atSource entry seen c).known c then
    return ⟨src.map Addr.region, by
      intro w peer away
      exact (law w peer (fun c mem eq => away (List.mem_map.mpr ⟨c,mem,eq⟩))).frame,
      fun s _ eq valid => success law (eq.symm ▸ ok.1) (fun c mem => valid c (ok.2 c mem))⟩
  else none

structure Block (f current : Facts) (size : Nat) (seen : Std.HashMap Nat Facts) (us : List LinkedUnit) where
  actions : List Action
  units : execute actions = us
  ready : ∀ {w} (s : State w), current.Holds s → s.heap.size = size → Known f seen s → ReadyFor Enabled actions s

def collect (f : Facts) (size : Nat) (seen : Std.HashMap Nat Facts) :
    {current : Facts} → (us : List LinkedUnit) → Rows current us → Option (Block f current size seen us)
  | _, [], .nil => some ⟨[],rfl,fun _ _ _ _ => trivial⟩
  | current, u :: us, .cons (next := next) info advance more => do
    let some row := (info.binding.bind (fromBinding (size := size) (seen := seen) (entry := f) u)) <|>
        fromClosure u <|> fromLiteralArray u <|> fromPlainObject u <|> fromRegion info
      | do
        -- Keep the precise cell scan if it can certify a row we cannot lift.
        if info.binding.isSome then none else
          let rest ← collect next size {} us more
          return ⟨⟨u,none⟩ :: rest.actions, congrArg (u :: ·) rest.units, by
            intro w s now eq _
            rw [ReadyFor]
            refine ⟨.inl rfl,?_⟩
            intro n t ran
            have held := advance now ran
            exact rest.ready t held ((prefixStore ran).1.trans eq) (knownEntry held)⟩
    let rest ← collect f size (seen.insert (u.id+1) next) us more
    return ⟨⟨u,some (footprint u row.reads)⟩ :: rest.actions, congrArg (u :: ·) rest.units, by
      intro w s now eq valid
      rw [ReadyFor]
      refine ⟨.inr ⟨_,rfl,row.frame w,row.done s now eq valid⟩,?_⟩
      intro n t ran
      have held := advance now ran
      refine rest.ready t held ((prefixStore ran).1.trans eq) ?_
      intro c hit
      by_cases same : u.id+1 = c.region
      · exact Facts.readable held (by simpa [atSource, Std.HashMap.getElem?_insert, same] using hit)
      obtain ⟨v,m,active⟩ := valid c (by simpa [atSource, Std.HashMap.getElem?_insert, same] using hit)
      obtain ⟨peer,away⟩ : ∃ p, p+1 ∉ row.reads := by
        refine ⟨row.reads.max?.getD 0,fun h => ?_⟩
        exact Nat.not_succ_le_self _ (List.le_max?_getD_of_mem h)
      have loc := row.frame w peer away n
      obtain ⟨id,stmt,env⟩ := u
      rw [Machine.runUnits] at ran
      obtain ⟨_,mid,h,last⟩ := bind_ok ran
      change Res.ok () mid = _ at last
      cases last
      obtain ⟨H,C,rfl⟩ := loc.inRegion_put h
      exact ⟨v,m,(State.cellAt_put s _ H C c).trans ((ite_eq_right (Ne.symm same)).trans active)⟩⟩

end Debundle.Checker.MachineRegionExchange
end
