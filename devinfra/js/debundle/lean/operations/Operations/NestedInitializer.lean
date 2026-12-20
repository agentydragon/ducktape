module

public import Operations.Machine.InitializerWrapper
public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.RegionLocal
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.NestedInitializer

open CoreJS CoreJS.Machine InitializerCallBody MachineInitializerWrapper

variable {w : World} {s : State w} {v : Val} {env caller : Env} {name : Name}

structure Live (s : State w) (env : Env) (name : Name) (v : Val) where
  cell : Addr
  mutable : Bool
  binding : env.vars.lookup name = some cell
  value : s.cellAt cell = some ⟨some v, mutable⟩

theorem Live.read (h : Live s env name v) : readVar env name s = .ok v s := by
  simp only [readVar, h.binding, M.bind_apply, getState, h.value]
  rfl

def Live.check (s : State w) (env : Env) (name : Name) :
    Option ((v : Val) × Live s env name v) := do
  match found : env.vars.lookup name with
  | some cell =>
    match bound : s.cellAt cell with
    | some ⟨some v, mutable⟩ => return ⟨v, cell, mutable, found, bound⟩
    | _ => none
  | none => none

def Live.project (h : Live s env name v) {q : Nat} (away : h.cell.region ≠ q) :
    Live (s.put q #[] #[]) env name v :=
  { h with value := by rw [State.cellAt_put, ite_eq_right away]; exact h.value }

inductive Leaf (s : State w) (env : Env) : Expr → Val → Type where
  | number (x : Float) : Leaf s env (.num x) (.num x)
  | binding {x v} (live : Live s env x v) : Leaf s env (.var x) v

theorem Leaf.runs {b : Expr} (l : Leaf s env b v) : Evaluates s env b 1 v s := by
  cases l with
  | number x => intro k n; rfl
  | binding live => exact .named live.read

def Leaf.check (s : State w) (env : Env) : (b : Expr) → Option ((v : Val) × Leaf s env b v)
  | .num x => some ⟨_, .number x⟩
  | .var x => do let ⟨v, live⟩ ← Live.check s env x; return ⟨v, .binding live⟩
  | _ => none

/-- An ordinary local arrow can consume a live binding without calling back
into the host. Its object, capture and code must still exist at dispatch. -/
structure Local (s : State w) (env : Env) (name : Name) (v : Val) where
  addr : Addr
  object : Obj
  display : DisplayName
  closed : Env
  body : Expr
  fields : List (PropertyKey × Expr)
  live : Live s env name (.obj addr)
  found : s.objAt addr = some object
  plain : object.proxy = none
  code : object.code = some (.closure (returnArrow display body) closed fields)
  leaf : Leaf s closed body v

def Local.check (s : State w) (env : Env) (name : Name) :
    Option ((v : Val) × Local s env name v) := do
  let ⟨.obj addr, live⟩ ← Live.check s env name | none
  match found : s.objAt addr with
  | some o =>
    match code : o.code with
    | some (.closure (.mk display .arrow false [] [.ret body]) closed fields) =>
      if plain : o.proxy = none then
        let ⟨v, leaf⟩ ← Leaf.check s closed body
        return ⟨v, addr, o, display, closed, body, fields, live, found, plain, code, leaf⟩
      else none
    | _ => none
  | none => none

abbrev Outside (q : Nat) (n : HeapNode) := n.addr.region ≠ q

def Local.project (h : Local s env name v) {q : Nat}
    (binding : h.live.cell.region ≠ q) (object : h.addr.region ≠ q)
    (captures : h.closed.Safe (Outside q)) : Local (s.put q #[] #[]) env name v := by
  refine { h with live := h.live.project binding, found := ?_, leaf := ?_ }
  · rw [State.objAt_put, ite_eq_right object]; exact h.found
  · have projectLeaf {b : Expr} {a : Val} (l : Leaf s h.closed b a) : Leaf (s.put q #[] #[]) h.closed b a := by
      cases l with
      | number x => exact .number x
      | binding l => exact .binding (l.project (captures.lookup l.binding))
    exact projectLeaf h.leaf

private theorem localCall (h : Local s env name v) (n : Nat) :
    Machine.call (n+7) (.obj h.addr) .undef [] s = .ok v s := by
  rw [Machine.call_local h.found h.plain h.code rfl rfl (n+6) .undef []]
  change (enterFunction (returnArrow h.display h.body) h.closed .undef [] >>= fun inner =>
    Machine.run (n+6) (.stmts inner [.ret h.body], []) >>= Ret.flow? >>= Flow.functionResult) s = _
  have enter : (enterFunction (returnArrow h.display h.body) h.closed .undef [] : M w Env) = pure h.closed := by
    cases h.closed; rfl
  rw [enter, pure_bind]
  change bodyRun (n+4) h.closed h.closed h.body s = _
  simp only [bodyRun, M.bind_apply]
  rw [h.leaf.runs _ (n+3)]
  rfl

private theorem invoke {a : Addr} (read : readVar env name s = .ok (.obj a) s)
    {n : Nat} (call : Machine.call n (.obj a) .undef [] s = .ok v s) (k : List Frame) :
    Machine.run (n+5) (.expr env (.call (.var name) []), k) s =
      Machine.run n (.ret (.val v), k) s := by
  rw [(Evaluates.beforeArguments (.named read) [] k (n+2)).1]
  exact resumeValue call k n

private theorem helper {candidate : Expr} (h : ClosureAt s env (.call (.var name) []) caller candidate)
    (inner : Local s env name v) (n : Nat) :
    Machine.call (n+15) (.obj h.addr) .undef [] s = .ok v s := by
  rw [Machine.call_local h.found h.plain h.code rfl rfl (n+14) .undef []]
  change (enterFunction (returnArrow h.display (.call (.var name) [])) h.closed .undef [] >>= fun inner =>
    Machine.run (n+14) (.stmts inner [.ret (.call (.var name) [])], []) >>= Ret.flow? >>= Flow.functionResult) s = _
  have enter : (enterFunction (returnArrow h.display (.call (.var name) [])) h.closed .undef [] : M w Env) =
      pure h.closed := by cases h.closed; rfl
  rw [enter, pure_bind]
  have read : readVar h.closed name s = .ok (.obj inner.addr) s := by
    rw [← readVar_agree (h.captures.vars name (by simp [Expr.free, freeExprs]))]
    exact inner.live.read
  change bodyRun (n+12) h.closed h.closed (.call (.var name) []) s = _
  simp only [bodyRun, M.bind_apply]
  rw [invoke read (localCall inner n)]
  rfl

/-- Source and replacement use the same per-unit bound. The caller's saved
frames resume with the original store, so neither call drains jobs or
introduces new roots. The wrapper spends eight more transitions. -/
theorem calls {s t : State w} {candidate : Expr}
    (original : Local s env name v) (inner : Local t env name v)
    (wrap : ClosureAt t env (.call (.var name) []) caller candidate) (k l : List Frame) (n : Nat) :
    Machine.run (n+20) (.expr env (.call (.var name) []), k) s =
      Machine.run (n+15) (.ret (.val v), k) s ∧
    Machine.run (n+20) (.expr caller candidate, l) t =
      Machine.run (n+15) (.ret (.val v), l) t := by
  refine ⟨invoke original.live.read (localCall original (n+8)) k, ?_⟩
  conv => lhs; rw [wrap.shape]
  exact invoke wrap.bound (helper wrap inner n) l

end EsmSplit.Approaches.Operations.NestedInitializer

end
