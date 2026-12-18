module

public import Operations.MachinePrefix
public import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.FunctionEntry
import EsmSplit.CoreJS.MachineCall
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.ForwardedClosure

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

/-- Resolve the callee before argument evaluation, dispatch on the object after
allocation, and check the return in the scope entered with that exact argument. -/
structure Call (s : State World.probe) (id : Nat) (env : Env) (f x : Name) (cb : Func) where
  fn : Addr
  dest : Addr
  obj : Obj
  label : DisplayName
  self : Bool
  param : Name
  site : Option (Nat × Nat)
  closed : Env
  arg : Val
  made : State World.probe
  inner : Env
  post : State World.probe
  target : env.vars.lookup x = some dest
  read : ∀ w d, readVar env f {linkState w d s with region := id+1} =
    .ok (.obj fn) {linkState w d s with region := id+1}
  alloc : makeFunc env cb cb.display {s with region := id+1} = .ok arg made
  found : made.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk label .normal self [param] [.ret (.var param)] site) closed [])
  enter : ∀ w d, enterFunction (.mk label .normal self [param] [.ret (.var param)] site)
    closed .undef [arg] .undef (linkState w d made) = .ok inner (linkState w d post)
  reply : ∀ w d, readVar inner param (linkState w d post) = .ok arg (linkState w d post)

section

variable {s : State World.probe} {id : Nat} {env : Env} {f x : Name} {cb : Func}

private theorem readCell {w : World} {t : State w} {src : Addr} {v : Val} {m : Bool}
    (bound : env.vars.lookup x = some src) (live : t.cellAt src = some ⟨some v, m⟩) :
    readVar env x t = .ok v t := by
  simp only [readVar, bound, M.bind_apply, getState, live]
  rfl

private def call? (s : State World.probe) (id : Nat) (env : Env) (f x : Name) (cb : Func) :
    Option (Call s id env f x cb) := do
  let ⟨dest, target⟩ ← (env.vars.lookup x).attach
  let some ⟨none, _⟩ := s.cellAt dest | none
  let ⟨src, bound⟩ ← (env.vars.lookup f).attach
  match cell : s.cellAt src with
  | some ⟨some (.obj fn), m⟩ =>
    match alloc : makeFunc env cb cb.display {s with region := id+1} with
    | .ok arg made =>
      let ⟨obj, found⟩ ← (made.objAt fn).attach
      match plain : obj.proxy, code : obj.code with
      | none, some (.closure (.mk label .normal self [param] [.ret (.var p)] site) closed []) =>
        if same : p = param then
          let body := [Stmt.ret (.var param)]
          if free : (freeStmts body).contains "arguments" = false ∧
              (freeStmts body).contains newTargetName = false then
            let funDef := Func.mk label .normal self [param] body site
            match entered : enterFunction funDef closed .undef [arg] .undef made with
            | .ok inner post =>
              let ⟨a, linked⟩ ← (inner.vars.lookup param).attach
              if value : post.cellAt a = some ⟨some arg, true⟩ then
                return ⟨fn, dest, obj, label, self, param, site, closed, arg, made, inner, post,
                  target, fun _ _ => readCell bound cell, alloc, found, plain, by rwa [same] at code, by
                    intro w d
                    have transfer : WorldIndependent w d (enterFunction funDef closed .undef [arg])
                        (enterFunction funDef closed .undef [arg]) := by
                      simp only [funDef, FunctionEntry.simpleParameter label self param body site closed arg
                        free.1 free.2 (by simp [body, varNamesOf, Stmt.varNames])
                        (by simp [body, lexDecls]) (by simp [body, funDecls])]
                      exact (wi_newCell w _).bind fun _ => wi_pure w _
                    rw [transfer made, entered]
                    rfl, fun _ _ => readCell linked value⟩
              else none
            | _ => none
          else none
        else none
      | _, _ => none
    | _ => none
  | _ => none


private theorem giveValue {w : World} {s t : State w} {m : M w Val} {v : Val}
    (ok : m s = .ok v t) (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

private theorem dispatch (c : Call s id env f x cb) (w : World) (d : Display) (n : Nat) :
    Machine.call (n+4) (.obj c.fn) .undef [c.arg] (linkState w d c.made) =
      (Machine.run n (.ret (.val c.arg), [.retStmt, .stmtsRest c.inner []]) >>=
        Ret.flow? >>= Flow.functionResult) (linkState w d c.post) := by
  have found : (linkState w d c.made).objAt c.fn = some c.obj := c.found
  rw [Machine.call_local found c.plain c.code rfl rfl (n+3) .undef [c.arg]]
  change (enterFunction (.mk c.label .normal c.self [c.param] [.ret (.var c.param)] c.site)
      c.closed .undef [c.arg] >>= fun inner =>
        Machine.run (n+3) (.stmts inner [.ret (.var c.param)], []) >>= Ret.flow? >>= Flow.functionResult) _ = _
  rw [M.bind_apply, c.enter]
  change ((Next.over [.retStmt, .stmtsRest c.inner []] <$> guarded (do
      give (.val (← readVar c.inner c.param)))) >>= Machine.run n >>= Ret.flow? >>=
        Flow.functionResult) (linkState w d c.post) = _
  simp only [M.bind_apply, giveValue (c.reply w d)]

private theorem invoke (c : Call s id env f x cb) (w : World) (d : Display) (n : Nat) :
    Machine.execStmt (n+10) env (.decl .const x (.call (.var f) [.func cb]))
        {linkState w d s with region := id+1} =
      ((Next.over [.declStmt env .const x] <$> guarded (do
        give (.val (← Machine.call n (.obj c.fn) .undef [c.arg])))) >>=
          Machine.run n >>= Ret.flow?) (linkState w d c.made) := by
  let stack := [Frame.declStmt env .const x]
  change ((Next.over (.callCallee env [.func cb] :: stack) <$> guarded (do
    give (.val (← readVar env f)))) >>= Machine.run (n+7) >>= Ret.flow?) _ = _
  simp only [M.bind_apply, giveValue (c.read w d)]
  let next := Frame.argHead env false [] :: .callArgs (.obj c.fn) .undef :: stack
  have made : makeFunc env cb cb.display {linkState w d s with region := id+1} =
      .ok c.arg (linkState w d c.made) := makeFunc_from_probe c.alloc w d
  change ((Next.over next <$> guarded (do give (.val (← makeFunc env cb)))) >>=
      Machine.run (n+4) >>= Ret.flow?) {linkState w d s with region := id+1} = _
  simp only [M.bind_apply, giveValue made]
  rfl


/-- Ten steps reach dispatch and seven more reach the parameter and
return. The three ticks to resume the declaration fit in that call budget. -/
private def budget (c : Call s id env f x cb) :
    MachineDeclaration.Budget s (id, .decl .const x (.call (.var f) [.func cb]), env) :=
  ⟨17, {c.post.assign c.dest c.arg with region := 0}, by
    intro fuel w _ d
    change inRegion id (Machine.execStmt fuel env (.decl .const x (.call (.var f) [.func cb]))) _ = _
    by_cases low : fuel < 17
    · rw [ite_eq_left low]
      apply Suspending.unitStep_fuel_of_le (m := 16) (by omega)
      rw [inRegion_result, invoke c w d 6]
      have short : Machine.call 6 (.obj c.fn) .undef [c.arg] (linkState w d c.made) = .fuel := by
        rw [dispatch c w d 2]
        rfl
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, short]
    · rw [ite_eq_right low, show fuel = fuel-17+7+10 by omega, inRegion_result, invoke c]
      have called : Machine.call (fuel-17+7) (.obj c.fn) .undef [c.arg] (linkState w d c.made) =
          .ok c.arg (linkState w d c.post) := by
        rw [dispatch c w d (fuel-17+3)]
        rfl
      simp only [M.bind_apply, giveValue called]
      have done := congrFun (SharedPrefix.finish (w := w) env .const x c.arg (fuel-17+4))
        (linkState w d c.post)
      simp only [M.bind_apply, initVar, c.target] at done
      rw [done]
      rfl⟩

end

/-- Store the actual derivation for the evaluator audit. -/
inductive Row : State World.probe → LinkedUnit → State World.probe → Nat → Prop where
  | forward {s id env f x cb} (c : Call s id env f x cb) :
      Row s (id, .decl .const x (.call (.var f) [.func cb]), env)
        {c.post.assign c.dest c.arg with region := 0} 6
  | lexical {s env x id} {e : Expr} {v : Val} (r : SharedPrefix.ResolvedWrite env x e)
      (value : SharedPrefix.Source.Value s r.source v) :
      Row s (id, .decl .const x e, env) {s.assign r.dest v with region := 0} 2


private structure Step (s : State World.probe) (u : LinkedUnit) where
  machine : MachineDeclaration.Budget s u
  depth : Nat
  row : Row s u machine.next depth

private def step? (s : State World.probe) : (u : LinkedUnit) → Option (Step s u)
  | (id, .decl .const x (.call (.var f) [.func cb]), env) => do
    let c ← call? s id env f x cb
    return ⟨budget c, 6, .forward c⟩
  | (id, .decl .const x e, env) => do
    let r ← SharedPrefix.resolve? env x e
    let ⟨b, written⟩ ← MachineDeclaration.lexicalBudget? s id
      (show DeclKind.const ≠ .var by decide) r
    return ⟨b, 2, by
      obtain ⟨v, val, next⟩ := written.2
      rw [next]
      exact .lexical r val⟩
  | _ => none

inductive Pair : State World.probe → List LinkedUnit → State World.probe → Nat → Prop where
  | mk {s a b mid last n m} (first : Row s a mid n) (second : Row mid b last m) :
      Pair s [a,b] last (max n m)

structure Checked (s : State World.probe) (us : List LinkedUnit) where
  machine : MachinePrefix.PrefixBudget s us
  depth : Nat
  pair : Pair s us machine.next depth

def check? (s : State World.probe) : (us : List LinkedUnit) → Option (Checked s us)
  | [a,b] => do
    let first ← step? s a
    let second ← step? first.machine.next b
    return ⟨MachinePrefix.pair first.machine second.machine,
      max first.depth second.depth, .mk first.row second.row⟩
  | _ => none

end EsmSplit.Approaches.Operations.ForwardedClosure

end
