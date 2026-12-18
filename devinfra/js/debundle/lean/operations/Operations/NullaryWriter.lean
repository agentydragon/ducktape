module

public import Operations.MachineInitializer
public import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.MachineCall
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.NullaryWriter

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

@[expose] def body (x : Name) (delta result : Float) : List Stmt :=
  [.expr (.assignOp (.var x) .add (.num delta)), .ret (.num result)]

/-- The live closure supplies the captured name's address. The two free-name
checks rule out an implicit arguments or new.target binding at entry. -/
structure Checked (s : State World.probe) (callee : Val) where
  fn : Addr
  obj : Obj
  name : DisplayName
  self : Bool
  site : Option (Nat × Nat)
  closed : Env
  x : Name
  cell : Addr
  old : Float
  delta : Float
  result : Float
  receiver : callee = .obj fn
  found : s.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk name .normal self [] (body x delta result) site) closed [])
  argsFree : (freeStmts (body x delta result)).contains "arguments" = false
  targetFree : (freeStmts (body x delta result)).contains newTargetName = false
  bound : closed.vars.lookup x = some cell
  live : s.cellAt cell = some ⟨some (.num old), true⟩

@[expose] def Checked.value (c : Checked s f) : Val := .num c.result
@[expose] def Checked.post (c : Checked s f) := s.assign c.cell (.num (c.old + c.delta))
@[expose] def Checked.machineCost (_ : Checked s f) := 16
@[expose] def Checked.evalCost (_ : Checked s f) := 5

def check? (s : State World.probe) : (f : Val) → Option (Checked s f)
  | .obj a => do
    let ⟨o, found⟩ ← (s.objAt a).attach
    match plain : o.proxy, code : o.code with
    | none, some (.closure (.mk name .normal self [] [.expr (.assignOp (.var x) .add (.num delta)),
          .ret (.num result)] site) closed []) =>
      let ⟨c, bound⟩ ← (closed.vars.lookup x).attach
      match live : s.cellAt c with
      | some ⟨some (.num old), true⟩ =>
        if h : (freeStmts (body x delta result)).contains "arguments" = false ∧
            (freeStmts (body x delta result)).contains newTargetName = false then
          return ⟨a, o, name, self, site, closed, x, c, old, delta, result, rfl, found, plain,
            code, h.1, h.2, bound, live⟩
        else none
      | _ => none
    | _, _ => none
  | _ => none

theorem Checked.entry (c : Checked s f) (w : World) :
    (enterFunction (.mk c.name .normal c.self [] (body c.x c.delta c.result) c.site)
      c.closed .undef [] : M w Env) = pure {c.closed with this := .undef} := by
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, Func.kind, Func.body,
    c.argsFree, c.targetFree, Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  rfl

/-- Evaluate a numeric compound assignment above arbitrary saved frames in
the actual body store, including any parameter cells allocated at entry. -/
theorem incrementMachine {s : State w} {env : Env} {x : Name} {cell : Addr} {old : Float}
    (bound : env.vars.lookup x = some cell) (live : s.cellAt cell = some ⟨some (.num old), true⟩)
    (delta : Float) :
    Evaluates s env (.assignOp (.var x) .add (.num delta)) 5 (.num (old+delta)) (s.assign cell (.num (old+delta))) := by
  intro stack n
  have read : readVar env x s = .ok (.num old) s := by
    simp only [readVar, bound, M.bind_apply, getState, live]; rfl
  let rhs (v : Val) : Next := (.expr env (.num delta), [.assignOpRhs env (.name x) .add v])
  change ((Next.over stack <$> guarded (readVar env x >>= fun v => pure (rhs v))) >>= Machine.run (n+2)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
  change ((Next.over stack <$> guarded (do writeVar env x (.num (old+delta)); give (.val (.num (old+delta))))) >>=
    Machine.run n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, SharedPrefix.writeLive bound live]
  rfl

theorem Checked.machine (c : Checked s f) (w : World) (d : Display) (fuel : Nat) :
    Machine.call fuel f .undef [] (linkState w d s) =
      if fuel < c.machineCost then .fuel else .ok c.value (linkState w d c.post) := by
  let t := linkState w d s
  let env := {c.closed with this := Val.undef}
  let rest := [Stmt.ret (.num c.result)]
  let stack : List Frame := [.exprStmt, .stmtsRest env rest]
  let newVal := Val.num (c.old+c.delta)
  have inc := incrementMachine (s := t) (env := env) c.bound c.live c.delta
  have step (n : Nat) : Machine.call (n+8) f .undef [] t =
      (Machine.run n (.ret (.val newVal), stack) >>= Ret.flow? >>= Flow.functionResult) (t.assign c.cell newVal) := by
    refine Eq.trans (congrArg (fun a => Machine.call (n+8) a .undef [] t) c.receiver) ?_
    rw [Machine.call_local (show t.objAt c.fn = _ from c.found) c.plain c.code rfl rfl (n+7)]
    change (enterFunction _ c.closed .undef [] >>= fun inner =>
      Machine.run (n+7) (.stmts inner (body c.x c.delta c.result), []) >>= Ret.flow? >>= Flow.functionResult) t = _
    rw [c.entry w, pure_bind]
    change (Machine.run (n+5) (.expr env (.assignOp (.var c.x) .add (.num c.delta)), stack) >>=
      Ret.flow? >>= Flow.functionResult) t = _
    simp only [M.bind_apply, inc stack n, newVal]
  change Machine.call fuel f .undef [] t = if fuel < 16 then .fuel else _
  by_cases low : fuel < 16
  · rw [ite_eq_left low]
    have short : Machine.call 15 f .undef [] t = .fuel := by rw [step 7]; rfl
    exact ((Machine.Suspending.mono fuel 15 (by omega)).call f .undef [] t).elim id (·.trans short)
  · rw [ite_eq_right low, show fuel = (fuel-16+8)+8 by omega, step]
    rfl

end EsmSplit.Approaches.Operations.NullaryWriter
