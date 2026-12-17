module

public import Operations.RecursiveSource
public import Operations.SourceAllocation

public section

namespace EsmSplit.Approaches.Operations.SourceAllocation

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {s : State W} {a : Addr} {env : Env}

/-- The existing evaluator law holds at its own bound. No equal-fuel
correspondence for arbitrary functions is assumed. -/
theorem Live.transfer {display x key} (live : Live s a env (reader display x key)) (m n : Nat) :
    Machine.call (m + 7) (.obj a) .undef [] s = callFn (n + 4) (.obj a) .undef [] s := by
  rw [live.machine]
  obtain ⟨o, found, plain, code⟩ := live
  let closed := captured env (reader display x key)
  rw [callFn_local found plain code rfl rfl (n + 3) .undef []]
  have body (inner : Env) :
      (execStmts (W := W) (n + 3) inner (reader display x key).body >>= Flow.functionResult) =
        readVar inner x := by
    funext t
    change (((readVar inner x >>= fun y => pure (Flow.ret y)) >>= fun flow =>
      match flow with
      | .normal => execStmts (n + 2) inner []
      | other => pure other) >>= Flow.functionResult) t = _
    simp only [M.bind_apply]
    cases readVar inner x t <;> rfl
  change _ = ((enterFunction (reader display x key) closed .undef [] >>= fun inner =>
    execStmts (n + 3) inner (reader display x key).body >>= Flow.functionResult) s)
  simp only [body] <;> rfl

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {start : State W} {fn : Addr} {arg : Val}

/-- A factory returns a function literal, so its body never calls the
reader. The same entry and allocation witness both dispatch modes. -/
theorem Allocation.dispatched (r : Allocation origin start fn arg)
    (source : Option (View p tree)) (n : Nat) :
    RecursiveSource.call source (n + 4) (.obj fn) .undef [arg] start = .ok (.obj r.addr) r.state := by
  obtain ⟨o, found, plain, code⟩ := r.factoryCode
  have entered := r.entry
  unfold Shape.factory at entered
  unfold RecursiveSource.call
  rw [RecursiveSource.call_return callSite source found plain code [arg] n, M.bind_apply, entered]
  exact r.expression

theorem Allocation.call (r : Allocation origin start fn arg) :
    callFn 4 (.obj fn) .undef [arg] start = .ok (.obj r.addr) r.state := by
  rw [← RecursiveSource.call_stock (p := p) (tree := tree)]
  exact r.dispatched none 0

end EsmSplit.Approaches.Operations.SourceAllocation

end
