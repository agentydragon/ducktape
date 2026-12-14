module

public import Operations.SourceReplayWorld
public import EsmSplit.CoreJS.ClassOrigin

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceAllocation

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

def captured (env : Env) (f : Func) : Env :=
  { env.capture f.closes with home := none }

/-- Exact closure code and scope at this address, including its lexical site. -/
def Live (s : State W) (a : Addr) (env : Env) (f : Func) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.proxy = none ∧ o.code = some (.closure f (captured env f) [])

/-- Follow the two allocations and prototype setup of an ordinary expression
without a lexical self binding. The second allocation cannot replace the first. -/
theorem allocated {s t : State W} {a : Addr} {env : Env} {f : Func} {n : Nat}
    (normal : f.kind = .normal) (anonymous : f.self = false)
    (ran : evalExpr (n + 1) env (.func f) s = .ok (.obj a) t) :
    s.objAt a = none ∧ Live t a env f := by
  simp only [evalExpr, makeFunc, selfScope, anonymous, Bool.false_eq_true, ↓reduceIte,
    pure_bind, normal, beq_self_eq_true, FuncKind.hasOwnPrototype, initSelf] at ran
  obtain ⟨addr, u, first, rest⟩ := bind_ok ran
  obtain ⟨_, v, setup, result⟩ := bind_ok rest
  cases result
  obtain ⟨proto, w, second, update⟩ := bind_ok setup
  have current : a.region = w.region :=
    (alloc_region first).trans ((alloc_ok first).2.region.symm.trans (alloc_ok second).2.region.symm)
  simp only [initializeObj, current, ↓reduceIte] at update
  have kept := (alloc_ok second).2.objs _ _ (alloc_objAt first)
  exact ⟨(alloc_ok first).1, _, modifyObj_self kept update, rfl, rfl⟩

variable {s : State W} {a : Addr} {env : Env} {f : Func}

/-- A different code, site or environment cannot also describe this object. -/
theorem Live.unique (live : Live s a env f) {o g scope fields}
    (atAddr : s.objAt a = some o) (code : o.code = some (.closure g scope fields)) :
    g = f ∧ scope = captured env f ∧ fields = [] := by
  obtain ⟨_, found, _, expected⟩ := live
  rw [atAddr] at found
  cases found
  rw [code] at expected
  cases expected
  exact ⟨rfl, rfl, rfl⟩

def reader (display : DisplayName) (x : Name) (key : InputSliceCheck.Key) : Func :=
  .mk display .normal false [] [.ret (.var x)] (some key)

/-- The zero-argument reader returns its actual captured binding and
preserves the whole state, hence also the allocation evidence. -/
theorem Live.call {display x key cell v} (live : Live s a env (reader display x key))
    (empty : enterFunction (reader display x key) (captured env (reader display x key)) .undef [] .undef s =
      .ok { captured env (reader display x key) with this := .undef } s)
    (binding : (captured env (reader display x key)).vars.lookup x = some cell)
    (value : s.cellAt cell = some ⟨some v, true⟩) (n : Nat) :
    callFn (n + 4) (.obj a) .undef [] s = .ok v s := by
  obtain ⟨o, found, plain, code⟩ := live
  let closed := captured env (reader display x key)
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, found, plain]
  have dispatch : callFn (n + 4) (.obj a) .undef [] s =
      runLocalCall (execStmts (n + 3)) (reader display x key) closed .undef [] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, found, Option.bind_some, plain, get, code]
    rfl
  rw [dispatch]
  let inner := { closed with this := Val.undef }
  have read : readVar (W := W) inner x s = .ok v s := by
    change readVar closed x s = _
    simp only [readVar, closed, binding, M.bind_apply, getState, value]
    rfl
  unfold runLocalCall ordinaryCallBody
  have start : enterFunction (reader display x key) closed .undef [] .undef s = .ok inner s := empty
  simp only [show (reader display x key).kind.isAsync = false from rfl, Bool.false_eq_true,
    ↓reduceIte, M.bind_apply, start]
  change (((readVar inner x >>= fun y => pure (Flow.ret y)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 2) inner []
    | other => pure other) >>= Flow.functionResult) s = _
  simp only [M.bind_apply, read]
  rfl

end EsmSplit.Approaches.Operations.SourceAllocation

end
