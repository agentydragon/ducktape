module

public import Checker.Machine.NestedArray
public import EsmSplit.CoreJS.FactoryScope
import EsmSplit.CoreJS.Machine.MachineCall

public section

namespace Debundle.Checker.MachineFactory

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray MachineNestedArray

variable {peer r : Nat} {s : State World.probe} {env : Env}

structure Body (peer r : Nat) (s : State World.probe) (env : Env) (body : List Stmt) where
  ticks : Nat
  value : Val
  next : State World.probe
  inside : next.region = r
  writes : ∀ w, M w Unit
  own : ∀ w, Local r (fun _ => False) (writes w)
  run : ∀ w d, writes w (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), Preserved peer s t → t.region = r →
    ∃ z, writes w t = .ok () z ∧ Preserved peer next z ∧ z.region = r ∧ ∀ n,
      ((Machine.run (n+ticks) (.stmts env body,[]) >>= Ret.flow?) >>= Flow.functionResult) t =
        .ok value z

/-- Function declarations have already been installed by block entry.
Executing a declaration still takes three machine steps. -/
def body? (peer r : Nat) (env : Env) (away : r ≠ 0 ∧ r ≠ peer+1)
    (s : State World.probe) (reg : s.region = r) : (body : List Stmt) → Option (Body peer r s env body)
  | [.ret e] => do
    let ⟨v,h⟩ ← element? (privateRegion peer) r env (MachineProjection.direct env) ⟨away.1,away⟩ s reg e
    return ⟨3+h.ticks+2,v,h.next,h.inside,h.writes,h.own,h.run,by
      intro w d t holds inside
      obtain ⟨z,done,kept,ok,read⟩ := h.replay w d t holds inside
      refine ⟨z,done,kept,ok,?_⟩
      intro n
      rw [show n+(3+h.ticks+2) = n+3+h.ticks+2 by omega]
      change ((Machine.run (n+3+h.ticks) (.expr env e,[.retStmt,.stmtsRest env []]) >>=
        Ret.flow?) >>= Flow.functionResult) t = _
      simp only [M.bind_apply,read (n+3)]
      rfl⟩
  | .funDecl _ :: tail => do
    let b ← body? peer r env away s reg tail
    return ⟨b.ticks+3,b.value,b.next,b.inside,b.writes,b.own,b.run,by
      intro w d t holds inside
      obtain ⟨z,done,kept,ok,read⟩ := b.replay w d t holds inside
      refine ⟨z,done,kept,ok,?_⟩
      intro n
      rw [← Nat.add_assoc]
      exact read n⟩
  | _ => none

structure Invocation (peer r : Nat) (s : State World.probe) (fn : Addr) (args : List Val) where
  ticks : Nat
  value : Val
  next : State World.probe
  inside : next.region = r
  writes : ∀ w, M w Unit
  own : ∀ w, Local r (fun _ => False) (writes w)
  run : ∀ w d, writes w (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), Preserved peer s t → t.region = r →
    ∃ z, writes w t = .ok () z ∧ Preserved peer next z ∧ z.region = r ∧ ∀ n,
      Machine.call (n+ticks) (.obj fn) .undef args t = .ok value z

def invocation? (peer r : Nat) (away : r ≠ 0 ∧ r ≠ peer+1)
    (s : State World.probe) (reg : s.region = r) (f : FactoryBinding)
    (live : f.Holds s) (args : List Val) : Option (Invocation peer r s f.addr args) := do
  let .isTrue hidden := (inferInstance : Decidable (Private peer f.addr)) | none
  let fn := Func.mk f.name .normal f.self f.params f.body f.site
  match entry : enterFunction fn f.closed .undef args .undef s with
  | .ok inner mid =>
    let .isTrue same := (inferInstance : Decidable (mid.region = r)) | none
    let b ← body? peer r inner away mid same f.body
    have entered (w : World) (d : Display) :
        enterFunction fn f.closed .undef args .undef (linkState w d s) = .ok inner (linkState w d mid) := by
      have h := wi_enterFactory (display := d) w f.name f.self f.params f.body f.site f.closed args s
      change enterFunction fn _ _ _ _ _ = transportResult _ _ (enterFunction fn _ _ _ _ _) at h
      rw [entry] at h
      exact h
    return ⟨b.ticks+1,b.value,b.next,b.inside,
      fun w => enterFunction fn f.closed .undef args >>= fun _ => b.writes w,
      fun w => (local_enterFactory _ _ _ _ _ _).bind' fun _ => b.own w,by
        intro w d
        rw [M.bind_apply,entered]
        exact b.run w d,by
        intro w d t holds region
        obtain ⟨u,done,kept,inside,_⟩ := MachinePathArray.advance d away reg (local_enterFactory _ _ _ _ _ _)
          (entered w d) holds region
        obtain ⟨z,wrote,next,ok,read⟩ := b.replay w d u kept inside
        refine ⟨z,?_,next,ok,?_⟩
        · rw [M.bind_apply,done]; exact wrote
        intro n
        obtain ⟨_,obj,found,plain,code⟩ := live
        rw [← Nat.add_assoc, Machine.call_local ((holds.heap _ hidden).trans found) plain code rfl rfl]
        change (enterFunction fn f.closed .undef args >>= fun e =>
          (Machine.run (n+b.ticks) (.stmts e f.body, []) >>= Ret.flow?) >>= Flow.functionResult) t = _
        rw [M.bind_apply,done]
        exact read n⟩
  | _ => none

def expression {es : List Expr} {vs : List Val} {name : Name} {fn : Addr}
    (args : Replay peer r s (.args env es) (.vals vs))
    (hit : Invocation peer r args.next fn vs)
    (live : ∀ {w} (t : State w), Preserved peer s t → readVar env name t = .ok (.obj fn) t) :
    Replay peer r s (.expr env (.call (.var name) es)) (.val hit.value) hit.ticks :=
  ⟨args.ticks+4,hit.next,hit.inside,fun w => args.writes w >>= fun _ => hit.writes w,
    fun w => (args.own w).bind' fun _ => hit.own w,by
      intro w d
      rw [M.bind_apply,args.run]
      exact hit.run w d,by
      intro w d t holds reg
      obtain ⟨u,wrote,next,inside,read⟩ := args.replay w d t holds reg
      obtain ⟨z,done,kept,region,invoke⟩ := hit.replay w d u next inside
      refine ⟨z,?_,kept,region,?_⟩
      · rw [M.bind_apply,wrote]; exact done
      intro n k
      rw [show n+hit.ticks+(args.ticks+4) = n+hit.ticks+1+args.ticks+2+1 by omega]
      rw [((Evaluates.named (live t holds)).beforeArguments es k (n+hit.ticks+1+args.ticks)).1]
      simp only [Nat.add_zero] at read
      rw [read]
      have step (values : List Val) (t : State w) :
          Machine.run (n+hit.ticks+1) (.ret (.vals values),.callArgs (.obj fn) .undef :: k) t =
            ((Next.over k <$> guarded (do give (.val (← Machine.call (n+hit.ticks) (.obj fn) .undef values))))
              >>= Machine.run (n+hit.ticks)) t := by
        match values with
        | [] | [_] | _ :: _ :: _ => rfl
      have jump := resumeValue (invoke n) k (n+hit.ticks)
      exact (step vs u).trans jump⟩

def plan? (peer : Nat) (s : State World.probe) :
    (u : LinkedUnit) → Option (Plan peer s u)
  | (id,.decl kind x (.call (.var name) es),env) => do
    let .isTrue away := (inferInstance : Decidable (id+1 ≠ 0 ∧ id+1 ≠ peer+1)) | none
    let ⟨cell,bound⟩ ← (env.vars.lookup name).attach
    let .isTrue safe := (inferInstance : Decidable (Private peer cell)) | none
    let start := {s with region := id+1}
    let some ⟨vs,args⟩ := elements? (privateRegion peer) (id+1) env (MachineProjection.direct env) ⟨away.1,away⟩ start rfl es | none
    let ⟨f,⟨_,live⟩⟩ ← FactoryBinding.atCell? args.next cell
    let some hit := invocation? peer _ away args.next args.inside f live vs | none
    let .isTrue check := (inferInstance : Decidable
      (start.cellAt cell = some ⟨some (.obj f.addr),f.mutable⟩)) | none
    MachineNestedArray.publish? kind x (expression (name := name) args hit (by
      intro w t holds
      simp [readVar, bound, M.bind_apply, getState, holds.cells cell safe, check]; rfl))
  | _ => none

end Debundle.Checker.MachineFactory
