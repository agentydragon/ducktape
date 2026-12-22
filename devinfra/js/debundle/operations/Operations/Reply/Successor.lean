module

public import Operations.Interactive.Pair
public import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace EsmSplit.Approaches.Operations.InteractiveCall.Two

open CoreJS

variable {w : World} {n : Nat} {d : Display} {p q : Program} {spec : Protocol}

/-- Operand evaluation may leave different dispatch budgets. The smaller
one must finish before its result can be used at the other cut. -/
private theorem dispatch_le {a b : MachineCallBoundary.Request w}
    (same : (⟨a.callee, .undef, a.args⟩ : Request) = ⟨b.callee, .undef, b.args⟩)
    (state : a.state = b.state) (le : a.spare ≤ b.spare)
    (finished : a.dispatch a.state ≠ .fuel) :
    a.dispatch a.state = b.dispatch b.state := by
  obtain ⟨callee, _, args⟩ := Request.mk.inj same
  unfold MachineCallBoundary.Request.dispatch at *
  rw [← callee, ← args, ← state]
  exact Or.resolve_left ((Machine.Suspending.mono _ _ (Nat.add_le_add_right le 3)).call
    a.callee .undef a.args a.state) finished

private theorem answers_le {a b : MachineCallBoundary.Request w} {r : Answer}
    (same : (⟨a.callee, .undef, a.args⟩ : Request) = ⟨b.callee, .undef, b.args⟩)
    (state : a.state = b.state) (le : a.spare ≤ b.spare) (served : Answers a r) : Answers b r := by
  unfold Answers at *
  have eq := dispatch_le (a := a) (b := b) same state le
    (by rw [served]; cases r <;> simp [answer, pure, throwVal])
  exact eq.symm.trans (served.trans (congrArg (answer r) state))

variable (a : Cut p w d n) (b : Cut q w d n)

/-- Reentry can write cells, retain a handle or queue a job. Both
actual returns carry the same value and entire successor state, even
when the subsequent initializers will make different requests. -/
theorem sameReturn (initial : AtRequest spec a.request b.request a.state b.state)
    (x : MachineCallBoundary.Next a.reached.segment a.call.dispatch)
    (y : MachineCallBoundary.Next b.reached.segment b.call.dispatch) :
    x.value = y.value ∧ x.returned = y.returned := by
  have left : a.call.dispatch a.state = .ok x.value x.returned := x.ok
  have right : b.call.dispatch b.state = .ok y.value y.returned := y.ok
  have same : a.call.dispatch a.state = b.call.dispatch b.state := by
    rcases Nat.le_total a.call.spare b.call.spare with le | le
    · exact dispatch_le initial.same initial.state le (by rw [left]; simp)
    · exact (dispatch_le initial.same.symm initial.state.symm le (by rw [right]; simp)).symm
  exact Res.ok.inj (left.symm.trans (same.trans right))

/-- A first throw retains the exact post-callback state on both sides.
No second request, binding initialization or drain intervenes. -/
theorem raisedFirst (initial : AtRequest spec a.request b.request a.state b.state)
    {e : Primitive} {written : State w}
    (failed : (if a.call.spare ≤ b.call.spare then a.call.dispatch a.state else b.call.dispatch b.state) =
      .throw e.val written) :
    Machine.runProgram w d (n+2) p = .throw e.val written ∧
    Machine.runProgram w d (n+2) q = .throw e.val written := by
  have both : a.call.dispatch a.state = .throw e.val written ∧
      b.call.dispatch b.state = .throw e.val written := by
    split at failed
    · rename_i le
      exact ⟨failed, (dispatch_le initial.same initial.state le (by rw [failed]; simp)).symm.trans failed⟩
    · rename_i lt
      exact ⟨(dispatch_le initial.same.symm initial.state.symm (Nat.le_of_not_ge lt)
        (by rw [failed]; simp)).symm.trans failed, failed⟩
  obtain ⟨left, right⟩ := both
  rw [a.reached.program, b.reached.program]
  change MachineSites.checkpoint (n+2) (a.reached.segment.resume a.call.dispatch) = _ ∧
    MachineSites.checkpoint (n+2) (b.reached.segment.resume b.call.dispatch) = _
  simp only [MachineCallBoundary.Segment.resume, M.bind_apply, Cut.state, Cut.call] at left right ⊢
  rw [left, right]
  exact ⟨rfl, rfl⟩

/-- The next request comes from the binding and suffix reached by real
dispatch. The primitive first-reply cursor cannot supply this state. -/
def afterReturn {units} {start : State w} {s : MachineCallBoundary.Segment n units start}
    (x : MachineCallBoundary.Next s s.request.dispatch) : Cursor w n :=
  .waiting ⟨_, _, x.later⟩

/-- Only the second handler must preserve state. Use its checked answer
at the smaller budget, and the existing all-replies relation on the
actual continuations, to recover both synchronous and drained endings. -/
theorem resumeReturned {first : Protocol} (initial : AtRequest first a.request b.request a.state b.state)
    (x : MachineCallBoundary.Next a.reached.segment a.call.dispatch)
    (y : MachineCallBoundary.Next b.reached.segment b.call.dispatch)
    (rel : Related spec (afterReturn x) (afterReturn y))
    (r : Reply spec)
    (served : (if x.later.request.spare ≤ y.later.request.spare then afterReturn x else afterReturn y).handles
      (some r)) :
    x.value = y.value ∧ x.returned = y.returned ∧
    SameEnd (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q) ∧
    SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
  have handles : (afterReturn x).handles (some r) ∧ (afterReturn y).handles (some r) := by
    cases rel with
    | waiting req _ =>
      split at served
      · rename_i le
        exact ⟨served, answers_le (a := x.later.request) (b := y.later.request) (r := r.val)
          req.same req.state le served⟩
      · rename_i lt
        exact ⟨answers_le (a := y.later.request) (b := x.later.request) (r := r.val)
          req.same.symm req.state.symm (Nat.le_of_not_ge lt) served, served⟩
  have matched : Matching n (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q) :=
    rel.realize (a.reached.before.trans x.run) (b.reached.before.trans y.run)
      (some r) handles.1 handles.2
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish]
  have same := sameReturn a b initial x y
  exact ⟨same.1, same.2, matched⟩

end EsmSplit.Approaches.Operations.InteractiveCall.Two

end
