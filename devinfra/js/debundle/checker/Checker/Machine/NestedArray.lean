module

public import Checker.Machine.LiteralBudget
public import Checker.Machine.LiteralObject
public import Checker.Machine.PathArray

public section

namespace Debundle.Checker.MachineNestedArray

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray

variable {keep : Nat → Prop} {r : Nat} {s : State World.probe} {env : Env}

/-- A replay records the private writes. The machine evaluates all property
paths on the state reached at each element. A nested call can require a
minimum remaining budget without consuming those ticks in its caller. -/
structure ReplayOn (keep : Nat → Prop) (r : Nat) (s : State World.probe) (c : Control) (result : Ret)
    (reserve : Nat := 0) where
  ticks : Nat
  next : State World.probe
  inside : next.region = r
  writes : ∀ w, M w Unit
  own : ∀ w, Local r (fun _ => False) (writes w)
  run : ∀ w d, writes w (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), PreservedOn keep s t → t.region = r →
    ∃ z, writes w t = .ok () z ∧ PreservedOn keep next z ∧ z.region = r ∧ ∀ n k,
      Machine.run (n+reserve+ticks) (c,k) t = Machine.run (n+reserve) (.ret result,k) z

def nil (reg : s.region = r) : ReplayOn keep r s (.args env []) (.vals []) :=
  ⟨1,s,reg,fun _ => pure (),fun _ => local_pure _,fun _ _ => rfl,
    fun _ _ t holds inside => ⟨t,rfl,holds,inside,fun _ _ => rfl⟩⟩

def leaf {e : Expr} (reg : s.region = r) (read : MachinePathArray.Input keep s env e) :
    ReplayOn keep r s (.expr env e) (.val read.value) :=
  ⟨read.cost,s,reg,fun _ => pure (),fun _ => local_pure _,fun _ _ => rfl,
    fun _ _ t holds inside => ⟨t,rfl,holds,inside,fun n k => read.read t holds k n⟩⟩

-- Inline cons, array and field so the caller can release an intermediate
-- replay before checking the next element, allocating the array or writing
-- the field. Retaining its next state would share the heap at each write.
@[inline]
def cons {e : Expr} {es : List Expr} {v : Val} {vs : List Val}
    (plain : e.argument.1 = false) (first : ReplayOn keep r s (.expr env e) (.val v))
    (tail : ReplayOn keep r first.next (.args env es) (.vals vs)) :
    ReplayOn keep r s (.args env (e :: es)) (.vals (v :: vs)) :=
  ⟨tail.ticks+first.ticks+3,tail.next,tail.inside,fun w => first.writes w >>= fun _ => tail.writes w,
    fun w => (first.own w).bind' fun _ => tail.own w,by
      intro w d
      rw [M.bind_apply,first.run]
      exact tail.run w d,by
      intro w d t holds reg
      obtain ⟨mid,wrote,next,inside,read⟩ := first.replay w d t holds reg
      obtain ⟨z,done,kept,region,rest⟩ := tail.replay w d mid next inside
      refine ⟨z,?_,kept,region,?_⟩
      · rw [M.bind_apply,wrote]; exact done
      intro n k
      simp only [Nat.add_zero] at read rest ⊢
      have same : e.argument.2 = e := by cases e <;> first | rfl | contradiction
      rw [show n+(tail.ticks+first.ticks+3) = n+1+tail.ticks+1+first.ticks+1 by omega]
      change Machine.run (n+1+tail.ticks+1+first.ticks)
        (.expr env e.argument.2,.argHead env e.argument.1 es :: k) t = _
      rw [plain,same,read]
      change Machine.run (n+1+tail.ticks) (.args env es,.argTail [v] :: k) mid = _
      rw [rest]
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl⟩

@[inline]
def array {es : List Expr} {vs : List Val} {a : Addr} {u : State World.probe}
    (away : r ≠ 0 ∧ keep r) (args : ReplayOn keep r s (.args env es) (.vals vs))
    (made : alloc (arrayObject vs) args.next = .ok a u) (region : u.region = r) :
    ReplayOn keep r s (.expr env (.arr es)) (.val (.obj a)) := by
  have linked (w : World) (d : Display) :
      alloc (arrayObject vs) (linkState w d args.next) = .ok a (linkState w d u) := by
    have h := wi_alloc (display := d) w (arrayObject vs) args.next
    rw [made,transportResult] at h
    exact h
  refine ⟨args.ticks+2,u,region,fun w => args.writes w >>= fun _ => alloc (arrayObject vs) >>= fun _ => pure (),
    fun w => (args.own w).bind' fun _ => (local_alloc _).bind' fun _ => local_pure _,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,args.run,linked]
    rfl
  intro w d t holds reg
  obtain ⟨mid,wrote,next,inside,read⟩ := args.replay w d t holds reg
  obtain ⟨z,done,kept,ok,_⟩ := MachinePathArray.advance d away.2 args.inside (local_alloc _) (linked w d) next inside
  refine ⟨z,?_,kept,ok,?_⟩
  · simp only [M.bind_apply,wrote,done]
    rfl
  intro n k
  simp only [Nat.add_zero] at read ⊢
  rw [show n+(args.ticks+2) = n+1+args.ticks+1 by omega]
  change Machine.run (n+1+args.ticks) (.args env es,.arrayDone :: k) t = _
  rw [read]
  have step : ((Next.over k <$> guarded (do give (.val (.obj (← alloc (arrayObject vs)))))) >>=
      Machine.run n) mid = Machine.run n (.ret (.val (.obj a)),k) z := by
    simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,done]
    rfl
  match vs with
  | [] | [_] | _ :: _ :: _ => exact step

def empty {a : Addr} (reg : s.region = r) :
    ReplayOn keep r s (.props env a []) .unit :=
  ⟨1,s,reg,fun _ => pure (),fun _ => local_pure _,fun _ _ => rfl,
    fun _ _ t holds inside => ⟨t,rfl,holds,inside,fun _ _ => rfl⟩⟩

@[inline]
def field {a : Addr} {e : Expr} {v : Val} {text : JSString} {key : String}
    {ps : List PropDef} {mid : State World.probe}
    (away : r ≠ 0 ∧ keep r) (own : a.region = r)
    (decoded : text.toString? = some key)
    (rhs : ReplayOn keep r s (.expr env e) (.val v))
    (made : createData a (.str key) v rhs.next = .ok () mid)
    (tail : ReplayOn keep r mid (.props env a ps) .unit) :
    ReplayOn keep r s (.props env a (.init (.str text) e :: ps)) .unit := by
  have linked := createData_from_probe (show a.region ≠ 0 by rw [own]; exact away.1) made
  refine ⟨rhs.ticks+5+tail.ticks,tail.next,tail.inside,fun w =>
    rhs.writes w >>= fun _ => createData a (.str key) v >>= fun _ => tail.writes w,
    fun w => (rhs.own w).bind' fun _ => (local_defineOwn own (.str key) _).bind' fun _ => tail.own w,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,rhs.run,linked,tail.run]
  intro w d t holds reg
  obtain ⟨u,h,kept,ok,read⟩ := rhs.replay w d t holds reg
  obtain ⟨z,put,next,inside,_⟩ := MachinePathArray.advance (m := createData a (.str key) v) d away.2 rhs.inside
    (local_defineOwn own (.str key) _) (linked w d) kept ok
  obtain ⟨final,done,stable,region,rest⟩ := tail.replay w d z next inside
  refine ⟨final,?_,stable,region,?_⟩
  · simp only [M.bind_apply,h,put,done]
  intro n k
  simp only [Nat.add_zero]
  rw [MachineObject.initStep decoded (fun k n => read n k) put,
    ite_eq_right (by omega),show n+(rhs.ticks+5+tail.ticks)-(rhs.ticks+5) = n+tail.ticks by omega]
  exact rest n k

private theorem recordStep {w : World} {t u z : State w} {a : Addr} {ps : List PropDef} {ticks : Nat}
    (hit : alloc { proto := some objectProto, props := [] } t = .ok a u)
    (read : ∀ n k, Machine.run (n+ticks) (.props env a ps,k) u = Machine.run n (.ret .unit,k) z)
    (n : Nat) (k : List Frame) :
    Machine.run (n+(ticks+2)) (.expr env (.obj ps),k) t = Machine.run n (.ret (.val (.obj a)),k) z := by
  rw [show n+(ticks+2) = n+1+ticks+1 by omega]
  let enter : M w Next := do
    let addr ← alloc { proto := some objectProto, props := [] }
    pure (.props env addr ps, [.objectDone addr])
  change ((Next.over k <$> guarded enter) >>= Machine.run (n+1+ticks)) t = _
  simp only [enter,map_eq_pure_bind,guarded,attempt,M.bind_apply,hit]
  exact read (n+1) (.objectDone a :: k)

def record {a : Addr} {ps : List PropDef} {u : State World.probe}
    (away : r ≠ 0 ∧ keep r) (reg : s.region = r)
    (made : alloc { proto := some objectProto, props := [] } s = .ok a u)
    (fields : ReplayOn keep r u (.props env a ps) .unit) :
    ReplayOn keep r s (.expr env (.obj ps)) (.val (.obj a)) := by
  let o : Obj := { proto := some objectProto, props := [] }
  have linked (w : World) (d : Display) :
      alloc o (linkState w d s) = .ok a (linkState w d u) := by
    have h := wi_alloc (display := d) w { proto := some objectProto, props := [] } s
    rw [made,transportResult] at h
    exact h
  refine ⟨fields.ticks+2,fields.next,fields.inside,fun w => alloc o >>= fun _ => fields.writes w,
    fun w => (local_alloc _).bind' fun _ => fields.own w,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,linked,fields.run]
  intro w d t holds inside
  obtain ⟨u',hit,next,ok,_⟩ := MachinePathArray.advance d away.2 reg (local_alloc _) (linked w d) holds inside
  obtain ⟨z,done,kept,region,read⟩ := fields.replay w d u' next ok
  refine ⟨z,?_,kept,region,?_⟩
  · simp only [M.bind_apply,hit,done]
  exact recordStep hit read

/-- Closed values cannot observe any prefix of the fresh object. Use one
private allocation and replay each property's machine steps. -/
def literalRecord {a : Addr} {ps : List PropDef} {u : State World.probe}
    (away : r ≠ 0 ∧ keep r) (reg : s.region = r)
    (fields : MachineLiteralObject.Fields {} ps)
    (made : alloc (MachineLiteralObject.ordinary fields.props) s = .ok a u) (inside : u.region = r) :
    ReplayOn keep r s (.expr env (.obj ps)) (.val (.obj a)) := by
  let o := MachineLiteralObject.ordinary fields.props
  have linked (w : World) (d : Display) :
      alloc o (linkState w d s) = .ok a (linkState w d u) := by
    have h := wi_alloc (display := d) w (MachineLiteralObject.ordinary fields.props) s
    rw [made,transportResult] at h
    exact h
  refine ⟨fields.cost+1+2,u,inside,fun _ => alloc o >>= fun _ => pure (),
    fun _ => (local_alloc _).bind' fun _ => local_pure _,?_,?_⟩
  · intro w d
    rw [M.bind_apply,linked]
    rfl
  intro w d t holds region
  obtain ⟨z,hit,next,ok,_⟩ := MachinePathArray.advance d away.2 reg (local_alloc _) (linked w d) holds region
  refine ⟨z,?_,next,ok,?_⟩
  · rw [M.bind_apply,hit]
    rfl
  have privateRegion : a.region ≠ 0 := ((alloc_region made).trans reg) ▸ away.1
  obtain ⟨mid,start,writes⟩ := fields.build [] (by simp [MachineLiteralObject.Covers]) privateRegion hit
  apply recordStep start
  intro n k
  rw [MachineObject.writesRun writes, ite_eq_right (by omega),
    show n+(fields.cost+1)-fields.cost = n+1 by omega]
  rfl

def closure {f : Func} {v : Val} {u : State World.probe} (away : r ≠ 0 ∧ keep r)
    (reg : s.region = r) (made : makeFunc env f f.display s = .ok v u) (inside : u.region = r) :
    ReplayOn keep r s (.expr env (.func f)) (.val v) := by
  let write := fun w => (makeFunc env f f.display >>= fun _ => pure () : M w Unit)
  refine ⟨1,u,inside,write,fun w => (local_makeFunc env f).bind' fun _ => local_pure _,?_,?_⟩
  · intro w d
    simp only [write,M.bind_apply,makeFunc_from_probe made w d]
    rfl
  intro w d t holds region
  obtain ⟨z,done,kept,ok,_⟩ := MachinePathArray.advance d away.2 reg (local_makeFunc env f)
    (makeFunc_from_probe made w d) holds region
  refine ⟨z,?_,kept,ok,?_⟩
  · simp only [write,M.bind_apply,done]
    rfl
  intro n k
  change ((Next.over k <$> guarded (do give (.val (← makeFunc env f)))) >>= Machine.run n) t = _
  simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,done]
  rfl

mutual
def element? (keep : Nat → Prop) [DecidablePred keep] (r : Nat) (env : Env)
    (lookup : MachineProjection.Lookup env) (away : r ≠ 0 ∧ keep r)
    (s : State World.probe) (reg : s.region = r) :
    (e : Expr) → Option ((v : Val) × ReplayOn keep r s (.expr env e) (.val v))
  | .func f => do
    match made : makeFunc env f f.display s with
    | .ok v t =>
      let .isTrue inside := (inferInstance : Decidable (t.region = r)) | none
      return ⟨v,closure away reg made inside⟩
    | _ => none
  | .arr es => do
    let ⟨vs,args⟩ ← elements? keep r env lookup away s reg es
    match made : alloc (arrayObject vs) args.next with
    | .ok a u =>
      let .isTrue inside := (inferInstance : Decidable (u.region = r)) | none
      return ⟨.obj a,array away args made inside⟩
    | _ => none
  | .obj ps => do
    if let some fields := MachineLiteralObject.check? s {} ps then
      match made : alloc (MachineLiteralObject.ordinary fields.props) s with
      | .ok a u =>
        let .isTrue inside := (inferInstance : Decidable (u.region = r)) | none
        return ⟨.obj a,literalRecord away reg fields made inside⟩
      | _ => none
    match made : alloc { proto := some objectProto, props := [] } s with
    | .ok a u =>
      let .isTrue inside := (inferInstance : Decidable (u.region = r)) | none
      let fields ← fields? keep r env lookup away a ((alloc_region made).trans reg) u inside ps
      return ⟨.obj a,record away reg made fields⟩
    | _ => none
  | e => do
    if let some x := MachineLiteralBudget.plain? s e then
      let read : MachinePathArray.Input keep s env e :=
        ⟨x.cost,x.value,fun t _ => x.run t env⟩
      return ⟨x.value,leaf reg read⟩
    let some read := MachinePathArray.input? keep s env e lookup | none
    return ⟨read.value,leaf reg read⟩
termination_by e => sizeOf e

def elements? (keep : Nat → Prop) [DecidablePred keep] (r : Nat) (env : Env)
    (lookup : MachineProjection.Lookup env) (away : r ≠ 0 ∧ keep r)
    (s : State World.probe) (reg : s.region = r) :
    (es : List Expr) → Option ((vs : List Val) × ReplayOn keep r s (.args env es) (.vals vs))
  | [] => some ⟨[],nil reg⟩
  | e :: es => do
    let .isTrue plain := (inferInstance : Decidable (e.argument.1 = false)) | none
    let ⟨v,head⟩ ← element? keep r env lookup away s reg e
    let ⟨vs,tail⟩ ← elements? keep r env lookup away head.next head.inside es
    return ⟨v :: vs,cons plain head tail⟩
termination_by es => sizeOf es

def fields? (keep : Nat → Prop) [DecidablePred keep] (r : Nat) (env : Env)
    (lookup : MachineProjection.Lookup env) (away : r ≠ 0 ∧ keep r)
    (a : Addr) (own : a.region = r) (s : State World.probe) (reg : s.region = r) :
    (ps : List PropDef) → Option (ReplayOn keep r s (.props env a ps) .unit)
  | [] => some (empty reg)
  | .init (.str text) e :: ps => do
    let some ⟨key,decoded⟩ := text.toString?.attach | none
    let ⟨v,rhs⟩ ← element? keep r env lookup away s reg e
    match made : createData a (.str key) v rhs.next with
    | .ok () mid =>
      let .isTrue inside := (inferInstance : Decidable (mid.region = r)) | none
      let tail ← fields? keep r env lookup away a own mid inside ps
      return field away own decoded rhs made tail
    | _ => none
  | _ => none
termination_by ps => sizeOf ps
end

/-- Resolve the binding and its write permission on the reached state.
The assignment can wait until the caller has discharged its frame checks. -/
private def preparePublication? {keep : Nat → Prop} {id reserve : Nat} {s : State World.probe} {e : Expr} {v : Val} (kind : DeclKind) (x : Name)
    (tree : ReplayOn keep (id+1) {s with region := id+1} (.expr env e) (.val v) reserve)
    (lookup : MachineProjection.Lookup env) :
    Option (Unit → PlanOn keep s (id,.decl kind x e,env)) := do
    let ⟨dest,hit⟩ ← (lookup.val x).attach
    have bound := (lookup.property x).symm.trans hit
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    guard (s.cellAt dest).isSome
    let ⟨_,written⟩ ← MachineObject.publish? tree.next kind env x dest v bound
    return fun _ => ⟨tree.ticks+reserve+4,{tree.next.assign dest v with region := 0},by
      intro w
      let put : M w Unit := if kind == .var then writeVar env x v else initVar env x v
      refine ⟨tree.writes w >>= fun _ => put >>= fun _ => pure .normal,?_,?_,?_⟩
      · have region : ∀ c, env.vars.lookup x = some c → c.region = id+1 := by
          intro c hit
          rw [bound] at hit
          cases hit
          exact own
        refine (tree.own w).bind' fun _ => Local.bind' ?_ fun _ => local_pure _
        unfold put
        split
        · exact local_writeVar region _
        · exact local_initVar region _
      · intro d
        have ran := tree.run w d
        change tree.writes w {linkState w d s with region := id+1} = _ at ran
        rw [CoreJS.inRegion_result]
        simp only [LinkedUnit.id,M.bind_apply,ran,put,written w d]
        rfl
      intro t holds _ fuel enough
      obtain ⟨n,rfl⟩ : ∃ n, fuel = n+3+reserve+tree.ticks+1 := ⟨fuel-(tree.ticks+reserve+4),by omega⟩
      obtain ⟨z,done,_,_,read⟩ := tree.replay w [] {t with region := id+1} ⟨holds.kept⟩ rfl
      have same : Machine.execStmt (n+3+reserve+tree.ticks+1) env (.decl kind x e)
          {t with region := id+1} = (put >>= fun _ => pure .normal) z := by
        change (Machine.run (n+3+reserve+tree.ticks) (.expr env e,[.declStmt env kind x]) >>= Ret.flow?)
          {t with region := id+1} = _
        rw [M.bind_apply,read,← M.bind_apply,show n+3+reserve = n+reserve+3 by omega,SharedPrefix.finish]
      simp only [CoreJS.inRegion_result,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt,same,M.bind_apply,done]⟩

def publish? {keep : Nat → Prop} {id reserve : Nat} {s : State World.probe} {e : Expr} {v : Val} (kind : DeclKind) (x : Name)
    (tree : ReplayOn keep (id+1) {s with region := id+1} (.expr env e) (.val v) reserve) :
    Option (PlanOn keep s (id,.decl kind x e,env)) := do
    return (← preparePublication? kind x tree (MachineProjection.direct env)) ()

private def prepareWith? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (u : LinkedUnit)
    (lookup : MachineProjection.Lookup u.env) : Option (Unit → PlanOn keep s u) :=
  match u with
  | (id,.decl kind x e,env) => do
    let .isTrue diff := (inferInstance : Decidable (keep (id+1))) | none
    let some ⟨_,tree⟩ := element? keep (id+1) env lookup ⟨Nat.succ_ne_zero _,diff⟩
      {s with region := id+1} rfl e | none
    preparePublication? kind x tree lookup
  | _ => none

/-- Resolve operands and the destination in the same linked scope. Each
read still uses the cell value at its own point in the allocation tree. -/
def prepareOn? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (u : LinkedUnit)
    (scope : Option {i : ScopeIndex // i.vars = u.env.vars} := none) : Option (Unit → PlanOn keep s u) :=
  prepareWith? keep s u (match scope with
    | none => MachineProjection.direct u.env
    | some ⟨i,vars⟩ => ⟨fun x => i.map[x]?,fun x => (i.exact x).trans (by rw [vars])⟩)

/-- Indexing changes neither refusal nor the complete deferred plan. -/
theorem prepareOn?_indexed (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (u : LinkedUnit)
    (scope : {i : ScopeIndex // i.vars = u.env.vars}) :
    prepareOn? keep s u (some scope) = prepareOn? keep s u := by
  have unique (a b : MachineProjection.Lookup u.env) : a = b :=
    Subtype.ext (funext fun x => (a.property x).trans (b.property x).symm)
  exact congrArg (prepareWith? keep s u) (unique _ _)

def planOn? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (u : LinkedUnit) : Option (PlanOn keep s u) := do
  return (← prepareOn? keep s u) ()

abbrev Replay (peer r : Nat) (s : State World.probe) (c : Control) (result : Ret)
    (reserve : Nat := 0) := ReplayOn (privateRegion peer) r s c result reserve

def plan? (peer : Nat) := planOn? (privateRegion peer)

end Debundle.Checker.MachineNestedArray

end
