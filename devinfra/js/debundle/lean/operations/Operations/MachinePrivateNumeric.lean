module

public import Operations.MachineOuterOrdered
public import Operations.MachineSites
public import Operations.MachinePrivate

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink MachineOuter

variable {w : World} {d : Display} {p : Program} {n : Nat}

/-- A cut on the actual linked environments. The argument expression
has finished, so the pending call records its own residual budget. -/
structure Request (l : CheckedLink p w d) (n : Nat) where
  call : Pending
  state : State w
  root : l.ready.region = 0
  reached : ∃ pre stmt env s,
    OrderedMachine.active l = pre ++ (call.id, stmt, env) :: call.rest ∧
    Machine.runUnits (n+2) pre l.ready = .ok () s ∧
    inspectStmt (n+2) env stmt { s with region := call.id + 1 } = .atCall call.site call.spare state

variable {l : CheckedLink p w d}

theorem Request.before (a : Request l n) :
    beforeJobs w d (n+2) p = a.call.invoke Machine.call (n+2) a.state := by
  obtain ⟨pre, stmt, env, s, cut, ran, found⟩ := a.reached
  simp only [beforeJobs, M.bind_apply, l.equation]
  rw [OrderedMachine.filter_inert n _ _ a.root]
  change Machine.runUnits (n+2) (OrderedMachine.active l) l.ready = _
  rw [cut, ← MachineOuter.run_machine, MachineOuter.append, MachineOuter.run_machine,
    M.bind_apply, ran]
  change MachineOuter.run Machine.call (n+2) ((a.call.id, stmt, env) :: a.call.rest) s = _
  rw [MachineOuter.run, M.bind_apply, inRegion_result]
  unfold MachineOuter.exec
  rw [found]
  simp only [Split.run, Pending.invoke, Pending.continueWith, M.bind_apply, modifyState]
  cases a.call.site.resume a.call.spare
    (Machine.call a.call.spare a.call.site.callee .undef a.call.site.args) a.state <;> rfl

theorem Request.program (a : Request l n) :
    Machine.runProgram w d (n+2) p =
      MachineSites.checkpoint (n+2) (a.call.invoke Machine.call (n+2) a.state) := by
  rw [← a.before]
  exact MachineCheckpoint.finish w d (n+2) p

/-- A returned value is initialized and then re-read by the throwing
suffix. No checkpoint changes the thrown state. -/
theorem Request.raiseResult (a : Request l (n+13)) {env : Env} {x : Name} {id : Nat}
    {result hidden : Addr} {v : Val} {s : State w} {cell : Binding}
    (enough : 3 ≤ a.call.spare)
    (bind : a.call.site.use = .bindResult env x) (dest : env.vars.lookup x = some result)
    (tail : Suffix hidden result a.call.rest (.raiseResult id))
    (reply : Machine.call a.call.spare a.call.site.callee .undef a.call.site.args a.state = .ok v s)
    (bound : s.cellAt result = some cell) :
    Machine.runProgram w d (n+15) p = .throw v { s.assign result v with region := id+1 } := by
  let after := { s.assign result v with region := 0 }
  have live : after.cellAt result = some ⟨some v, cell.mutable⟩ := by
    change (s.assign result v).cellAt result = _
    rw [State.cellAt_assign_self, bound]
    rfl
  rw [a.program, Pending.invoke, Pending.reply enough, M.bind_apply, reply]
  simp only [M.bind_apply, bind, Use.accept, initVar, dest, setCell, modifyState]
  change MachineSites.checkpoint (n+15) (MachineOuter.run Machine.call (n+15) a.call.rest after) = _
  rw [MachineOuter.run_machine, tail.run rfl live]
  rfl

def request (l : CheckedLink p w d) (n count : Nat) : Except String (Request l n) := do
  let .isTrue root := (inferInstance : Decidable (l.ready.region = 0)) | throw "not at root"
  let rows := OrderedMachine.active l
  let pre := rows.take count
  match cut : rows.drop count with
  | [] => throw "missing call"
  | (id, stmt, env) :: rest =>
    match ran : Machine.runUnits (n+2) pre l.ready with
    | .ok () s =>
      match found : inspectStmt (n+2) env stmt { s with region := id+1 } with
      | .atCall site fuel t =>
        return ⟨⟨id, site, fuel, rest⟩, t, root, pre, stmt, env, s,
          (List.take_append_drop count rows).symm.trans (congrArg (pre ++ ·) cut), ran, found⟩
      | _ => throw "missing outer call"
    | _ => throw "incomplete prefix"

end EsmSplit.Approaches.Operations.MachinePrivate

end
