module

public import Operations.Machine.Sites
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.Private.PrivateDrain

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineSites

variable {w : World} {n : Nat} {hidden result : Addr}

export CoreJS.PrivateFrame (replay)

/-- Describe the observable continuation, independent of local spelling.
A read must use the live result cell, never an alias for the hidden one. -/
inductive Action where
  | done
  | copy (dest : Addr)
  | raiseResult (id : Nat)
  | raiseNull (id : Nat)
  deriving DecidableEq

inductive Suffix (hidden result : Addr) : List LinkedUnit → Action → Prop where
  | done : Suffix hidden result [] .done
  | copy {id} {env : Env} {x y dest} (read : env.vars.lookup y = some result)
      (write : env.vars.lookup x = some dest) (apart : dest ≠ hidden) :
      Suffix hidden result [(id, .decl .const x (.var y), env)] (.copy dest)
  | raiseResult {id} {env : Env} {x} (read : env.vars.lookup x = some result) :
      Suffix hidden result [(id, .throw (.var x), env)] (.raiseResult id)
  | raiseNull {id env} : Suffix hidden result [(id, .throw .null, env)] (.raiseNull id)

def Action.finish (v : Val) (s : State w) : Action → Res w Unit
  | .done => .ok () s
  | .copy dest => .ok () (s.assign dest v)
  | .raiseResult id => .throw v { s with region := id+1 }
  | .raiseNull id => .throw .null { s with region := id+1 }

private theorem live {env : Env} {x : Name} {s : State w} {v : Val} {writable : Bool}
    (read : env.vars.lookup x = some result)
    (bound : s.cellAt result = some ⟨some v, writable⟩) (id : Nat) :
    readVar env x { s with region := id+1 } =
      .ok v { s with region := id+1 } := by
  have cell : ({ s with region := id+1 } : State w).cellAt result = some ⟨some v, writable⟩ := bound
  simp only [readVar, read, M.bind_apply, getState, cell]
  rfl

theorem Suffix.run {units : List LinkedUnit} {action : Action}
    (tail : Suffix hidden result units action) {s : State w} {v : Val} {writable : Bool}
    (root : s.region = 0) (bound : s.cellAt result = some ⟨some v, writable⟩) (n : Nat) :
    Machine.runUnits (n+15) units s = action.finish v s := by
  cases tail with
  | done => rfl
  | raiseNull => rfl
  | @raiseResult id env x read =>
    rw [Machine.runUnits, M.bind_apply, inRegion_result]
    let k := [Frame.throwStmt]
    have step : Machine.execStmt (n+15) env (.throw (.var x)) { s with region := id+1 } =
        .throw v { s with region := id+1 } := by
      change ((Next.over k <$> guarded (do give (.val (← readVar env x)))) >>=
        Machine.run (n+13) >>= Ret.flow?) { s with region := id+1 } = _
      simp only [M.bind_apply, SharedPrefix.value_ok (live read bound id)]
      rfl
    rw [step]
    rfl
  | @copy id env x y dest read write apart =>
    rw [Machine.runUnits, M.bind_apply, inRegion_result]
    have step : Machine.execStmt (n+15) env (.decl .const x (.var y)) { s with region := id+1 } =
        .ok .normal { s.assign dest v with region := id+1 } := by
      change ((Next.over [.declStmt env .const x] <$> guarded (do give (.val (← readVar env y)))) >>=
        Machine.run (n+13) >>= Ret.flow?) { s with region := id+1 } = _
      rw [MachineSites.applyCall env x (readVar env y) (n+10), M.bind_apply, live read bound id]
      simp only [initVar, write, M.bind_apply, setCell]
      rfl
    rw [step]
    cases s
    simp_all only [Machine.runUnits, Action.finish, State.assign]
    rfl

variable {a b : Cut w n .lexical}

/-- The two calls agree on what is invoked and where to publish it.
The remaining units can have different scopes or local names. -/
structure Matched (hidden : Addr) (a b : Cut w n .lexical) : Prop where
  callee : a.callee = b.callee
  argument : a.argument = b.argument
  result : a.result = b.result
  apart : a.result ≠ hidden
  rest : ∃ action, Suffix hidden a.result a.rest action ∧ Suffix hidden b.result b.rest action

theorem Suffix.commutes {units : List LinkedUnit} {action : Action}
    (tail : Suffix hidden result units action) (s : State w) (v flag : Val) :
    action.finish v (s.assign hidden flag) = replay hidden flag (action.finish v s) := by
  cases tail with
  | copy read write apart =>
    simp only [Action.finish, replay, State.assign_comm _ _ _ _ _ apart.symm]
  | _ => rfl

/-- A returned value requires the result cell to still exist. No cell
or suffix condition is needed on the state carried by a throw. -/
def ReturnsTo (result : Addr) : Res w Val → Prop
  | .ok _ s => (s.cellAt result).isSome
  | _ => True

/-- Dispatch may change the binding. Publishing its answer needs only
the address, which a frame keeps live even outside the hidden row. -/
theorem ReturnsTo.of_preserves {r : Nat} {R : Addr → Prop} {s : State w} {reply : Res w Val}
    (kept : reply.Preserves r R s) (allocated : (s.cellAt result).isSome) :
    ReturnsTo result reply := by
  cases reply with
  | ok _ t => exact (show Preserves r R s t from kept).live result allocated
  | _ => trivial

theorem Matched.resume (ok : Matched hidden a b) (flag : Val)
    {reply : Res w Val} (valid : ReturnsTo a.result reply) :
    b.resume (replay hidden flag reply) = replay hidden flag (a.resume reply) := by
  cases reply with
  | ok v s =>
    obtain ⟨action, left, right⟩ := ok.rest
    obtain ⟨cell, bound⟩ := Option.isSome_iff_exists.mp (show (s.cellAt a.result).isSome = true from valid)
    have source : (a.after v s).cellAt a.result = some ⟨some v, cell.mutable⟩ := by
      change (s.assign a.result v).cellAt a.result = _
      rw [State.cellAt_assign_self, bound]
      rfl
    have eq : b.after v (s.assign hidden flag) = (a.after v s).assign hidden flag := by
      unfold Cut.after
      rw [← ok.result, State.assign_comm _ _ _ _ _ ok.apart.symm]
      rfl
    have target : (b.after v (s.assign hidden flag)).cellAt b.result = some ⟨some v, cell.mutable⟩ := by
      rw [eq, ← ok.result, State.cellAt_assign_other _ _ _ _ ok.apart, source]
    change Machine.runUnits (n+15) b.rest (b.after v (s.assign hidden flag)) =
      replay hidden flag (Machine.runUnits (n+15) a.rest (a.after v s))
    rw [left.run rfl source, right.run rfl target, eq]
    exact left.commutes _ _ _
  | _ => rfl


variable {p q : Program} {d : Display}

/-- A frame at the reached dispatch is enough to derive both the changed
reply and preservation of the source binding, including on a throw. -/
theorem Matched.production (ok : Matched hidden a b) (flag : Val)
    (state : b.atCall = a.atCall.assign hidden flag)
    (frame : FramesAt hidden.region (fun _ => False)
      (Machine.call (Kind.dispatch .lexical n) a.callee .undef [a.argument]) a.atCall) :
    b.production = replay hidden flag a.production ∧
    a.production.StateOutcome (fun t => t.cellAt hidden = a.atCall.cellAt hidden) := by
  unfold Cut.production
  rw [state, ← ok.callee, ← ok.argument]
  exact frame.replayAssign hidden flag

/-- Compare real programs at the reached dispatch, without assuming
either completed the suffix. A throw bypasses the job checkpoint. -/
theorem Matched.before (ok : Matched hidden a b)
    (left : Reached p d a) (right : Reached q d b) (flag : Val)
    (equal : b.production = replay hidden flag a.production)
    (valid : ReturnsTo a.result a.production) :
    beforeJobs w d (n+15) q = replay hidden flag (beforeJobs w d (n+15) p) := by
  rw [left.before, right.before, equal, ok.resume flag valid]

def NoJobs : Res w Unit → Prop
  | .ok () s => s.jobs.toList = []
  | _ => True

/-- Only a normal suffix enters the checkpoint. A throw retains the exact
pending FIFO and needs no premise about how those jobs would run. -/
theorem checkpoint_of_steps {fuel : Nat} {flag : Val} {I : State w → Prop} {r : Res w Unit}
    (step : ∀ s, r = .ok () s → PrivateFrame.DrainStep fuel hidden flag I)
    (ready : ∀ s, r = .ok () s → I s) :
    checkpoint fuel (replay hidden flag r) = replay hidden flag (checkpoint fuel r) ∧
    ∀ s, r = .ok () s →
      (checkpoint fuel r).StateOutcome (fun t => I t ∧ t.cellAt hidden = s.cellAt hidden) := by
  cases r with
  | ok _ s =>
    obtain ⟨same, kept⟩ := (step s rfl).drain (ready s rfl) fuel
    exact ⟨same, by rintro _ ⟨⟩; exact kept⟩
  | _ => exact ⟨rfl, by intro _ h; cases h⟩

theorem checkpoint_replay (hidden : Addr) (flag : Val) (r : Res w Unit)
    (empty : NoJobs r) (n : Nat) :
    checkpoint (n+1) (replay hidden flag r) = replay hidden flag (checkpoint (n+1) r) := by
  apply (checkpoint_of_steps (r := r) (fun _ _ => PrivateFrame.DrainStep.empty) ?_).1
  intro s ran
  rw [ran] at empty
  exact empty

theorem Matched.program (ok : Matched hidden a b)
    (left : Reached p d a) (right : Reached q d b) (flag : Val)
    (equal : b.production = replay hidden flag a.production)
    (valid : ReturnsTo a.result a.production)
    (empty : NoJobs (a.resume a.production)) :
    Machine.runProgram w d (n+15) q = replay hidden flag (Machine.runProgram w d (n+15) p) := by
  rw [left.program, right.program, equal, ok.resume flag valid]
  exact checkpoint_replay _ _ _ empty (n+14)


def describe (hidden result : Addr) (units : List LinkedUnit) :
    Option { action : Action // Suffix hidden result units action } :=
  match units with
  | [] => some ⟨.done, .done⟩
  | [(_, .decl .const x (.var y), env)] => do
    match write : env.vars.lookup x with
    | some dest =>
      if read : env.vars.lookup y = some result then
        if apart : dest ≠ hidden then return ⟨.copy dest, .copy read write apart⟩
        else none
      else none
    | none => none
  | [(id, .throw (.var x), env)] =>
    if read : env.vars.lookup x = some result then some ⟨.raiseResult id, .raiseResult read⟩
    else none
  | [(id, .throw .null, _)] => some ⟨.raiseNull id, .raiseNull⟩
  | _ => none

def checkPair (hidden : Addr) (a b : Cut w n .lexical) : Except String (PLift (Matched hidden a b)) := do
  let .isTrue same := (inferInstance : Decidable (a.callee = b.callee ∧ a.argument = b.argument ∧
    a.result = b.result ∧ a.result ≠ hidden)) | throw "changed request or private result"
  let some ⟨x, left⟩ := describe hidden a.result a.rest | throw "unsupported source suffix"
  let some ⟨y, right⟩ := describe hidden b.result b.rest | throw "unsupported candidate suffix"
  if eq : x = y then
    return ⟨⟨same.1, same.2.1, same.2.2.1, same.2.2.2, x, left, eq.symm ▸ right⟩⟩
  else throw "changed suffix action"

end EsmSplit.Approaches.Operations.MachinePrivate

end
