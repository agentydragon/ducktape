module

public import Operations.MachinePathRecord

public section

namespace EsmSplit.Approaches.Operations.MachineNestedArray

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray

variable {peer r : Nat} {s : State World.probe} {env : Env}

/-- A replay records only the private allocations. The machine still
evaluates all property paths, on the state reached at each element. -/
structure Replay (peer r : Nat) (s : State World.probe) (c : Control) (result : Ret) where
  ticks : Nat
  next : State World.probe
  inside : next.region = r
  writes : ∀ w, M w Unit
  own : ∀ w, Local r (fun _ => False) (writes w)
  run : ∀ w d, writes w (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), Preserved peer s t → t.region = r →
    ∃ z, writes w t = .ok () z ∧ Preserved peer next z ∧ z.region = r ∧ ∀ n k,
      Machine.run (n+ticks) (c,k) t = Machine.run n (.ret result,k) z

def nil (reg : s.region = r) : Replay peer r s (.args env []) (.vals []) :=
  ⟨1,s,reg,fun _ => pure (),fun _ => local_pure _,fun _ _ => rfl,
    fun _ _ t holds inside => ⟨t,rfl,holds,inside,fun _ _ => rfl⟩⟩

def leaf {e : Expr} (reg : s.region = r) (read : MachinePathRecord.Input peer s env e) :
    Replay peer r s (.expr env e) (.val read.value) :=
  ⟨read.cost,s,reg,fun _ => pure (),fun _ => local_pure _,fun _ _ => rfl,
    fun _ _ t holds inside => ⟨t,rfl,holds,inside,fun n k => read.read t holds k n⟩⟩

def cons {e : Expr} {es : List Expr} {v : Val} {vs : List Val}
    (plain : e.argument.1 = false) (first : Replay peer r s (.expr env e) (.val v))
    (tail : Replay peer r first.next (.args env es) (.vals vs)) :
    Replay peer r s (.args env (e :: es)) (.vals (v :: vs)) :=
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
      have same : e.argument.2 = e := by cases e <;> first | rfl | contradiction
      rw [show n+(tail.ticks+first.ticks+3) = n+1+tail.ticks+1+first.ticks+1 by omega]
      change Machine.run (n+1+tail.ticks+1+first.ticks)
        (.expr env e.argument.2,.argHead env e.argument.1 es :: k) t = _
      rw [plain,same,read]
      change Machine.run (n+1+tail.ticks) (.args env es,.argTail [v] :: k) mid = _
      rw [rest]
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl⟩

def array {es : List Expr} {vs : List Val} {a : Addr} {u : State World.probe}
    (away : r ≠ 0 ∧ r ≠ peer+1) (args : Replay peer r s (.args env es) (.vals vs))
    (made : alloc (arrayObject vs) args.next = .ok a u) (region : u.region = r) :
    Replay peer r s (.expr env (.arr es)) (.val (.obj a)) := by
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
  obtain ⟨z,done,kept,ok,_⟩ := MachinePathRecord.advance d away args.inside (local_alloc _) (linked w d) next inside
  refine ⟨z,?_,kept,ok,?_⟩
  · simp only [M.bind_apply,wrote,done]
    rfl
  intro n k
  rw [show n+(args.ticks+2) = n+1+args.ticks+1 by omega]
  change Machine.run (n+1+args.ticks) (.args env es,.arrayDone :: k) t = _
  rw [read]
  have step : ((Next.over k <$> guarded (do give (.val (.obj (← alloc (arrayObject vs)))))) >>=
      Machine.run n) mid = Machine.run n (.ret (.val (.obj a)),k) z := by
    simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,done]
    rfl
  match vs with
  | [] | [_] | _ :: _ :: _ => exact step

mutual
def element? (peer r : Nat) (env : Env) (away : r ≠ 0 ∧ r ≠ peer+1)
    (s : State World.probe) (reg : s.region = r) :
    (e : Expr) → Option ((v : Val) × Replay peer r s (.expr env e) (.val v))
  | .arr es => do
    let ⟨vs,args⟩ ← elements? peer r env away s reg es
    match made : alloc (arrayObject vs) args.next with
    | .ok a u =>
      let .isTrue inside := (inferInstance : Decidable (u.region = r)) | none
      return ⟨.obj a,array away args made inside⟩
    | _ => none
  | e => do
    let some read := MachinePathRecord.input? peer s env e | none
    return ⟨read.value,leaf reg read⟩
termination_by e => sizeOf e

def elements? (peer r : Nat) (env : Env) (away : r ≠ 0 ∧ r ≠ peer+1)
    (s : State World.probe) (reg : s.region = r) :
    (es : List Expr) → Option ((vs : List Val) × Replay peer r s (.args env es) (.vals vs))
  | [] => some ⟨[],nil reg⟩
  | e :: es => do
    let .isTrue plain := (inferInstance : Decidable (e.argument.1 = false)) | none
    let ⟨v,head⟩ ← element? peer r env away s reg e
    let ⟨vs,tail⟩ ← elements? peer r env away head.next head.inside es
    return ⟨v :: vs,cons plain head tail⟩
termination_by es => sizeOf es
end

def plan? (peer : Nat) (s : State World.probe) : (u : LinkedUnit) → Option (Plan peer s u)
  | (id,.decl kind x (.arr es),env) => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    let .isTrue diff := (inferInstance : Decidable (id+1 ≠ peer+1)) | none
    guard (s.cellAt dest).isSome
    let some ⟨v,tree⟩ := element? peer (id+1) env ⟨Nat.succ_ne_zero _,diff⟩
      {s with region := id+1} rfl (.arr es) | none
    let ⟨_,written⟩ ← MachineObject.publish? tree.next kind env x dest v bound
    return ⟨tree.ticks+4,{tree.next.assign dest v with region := 0},by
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
      intro t holds fuel enough
      obtain ⟨n,rfl⟩ : ∃ n, fuel = n+3+tree.ticks+1 := ⟨fuel-(tree.ticks+4),by omega⟩
      obtain ⟨z,done,_,_,read⟩ := tree.replay w [] {t with region := id+1} ⟨holds.kept⟩ rfl
      have same : Machine.execStmt (n+3+tree.ticks+1) env (.decl kind x (.arr es))
          {t with region := id+1} = (put >>= fun _ => pure .normal) z := by
        change (Machine.run (n+3+tree.ticks) (.expr env (.arr es),[.declStmt env kind x]) >>= Ret.flow?)
          {t with region := id+1} = _
        rw [M.bind_apply,read,← M.bind_apply,SharedPrefix.finish]
      simp only [CoreJS.inRegion_result,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt,same,M.bind_apply,done]⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineNestedArray

end
