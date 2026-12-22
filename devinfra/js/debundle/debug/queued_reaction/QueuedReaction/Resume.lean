module

public import EsmSplit.CoreJS.AwaitReaction
public import QueuedReaction.Witness

@[expose] public section

namespace QueuedReaction

open CoreJS CoreJS.AwaitReaction

attribute [local cbv_opaque] builtins

/-!
Call the same async reader again with its own fresh cell. Both jobs
carry `false`. Only the first closure can see the intervening write.
-/

def secondPromise : Addr := ⟨1, 4⟩
def secondHandler : Addr := ⟨1, 6⟩
def secondScope : Env := ⟨[("live", ⟨1, 1⟩)], .undef, none⟩
def second := Job.reaction .fulfill none (some (.obj secondHandler)) (.bool false)

def awaited : Obj :=
  { proto := some promiseProto, props := [], kind := .promise (.fulfilled (.bool false)) }

/-- Explicit post-call state, checked against both invocations below. -/
def both (flag : Bool) : State World.probe :=
  { start with
    heap := #[builtins, #[
      AsyncPrefix.pendingObject promiseProto, awaited,
      continuation scope promise false, continuation scope promise true,
      AsyncPrefix.pendingObject promiseProto, awaited,
      continuation secondScope secondPromise false,
      continuation secondScope secondPromise true]]
    cells := #[#[], #[⟨some (.bool flag), true⟩, ⟨some (.bool false), true⟩]]
    jobs := #[reaction, second] }

def remaining (flag : Bool) := { both flag with jobs := #[second] }

theorem two_calls (flag : Bool) :
    (invoke >>= fun _ => writeVar scope "live" (.bool flag) >>= fun _ => invoke)
        { initialState World.probe 1 [] with region := 1 } =
      .ok (.obj secondPromise) (both flag) := by
  simp only [M.bind_apply, (suspends flag).1, (suspends flag).2.2]
  cbv

/-- The first resume only reads. In particular it neither settles the
outer promise nor consumes the other call's reaction. -/
theorem first_resume (flag : Bool) (n : Nat) :
    resume (n + 8) (both flag) = some (promise, .ok (.flow (.ret (.bool flag))) (remaining flag)) := by
  exact return_live (handler := handler) (argument := .bool false) (later := [second])
    (s := both flag) (o := continuation scope promise false) (env := scope) (x := "live") (cell := live) (mutable := true) (reactions := [])
    rfl rfl rfl rfl rfl rfl rfl n

/-- Changing only FIFO order now selects the other promise and returns
the other call's value even though the job arguments agree. -/
theorem reversed :
    resume 8 { both true with jobs := #[second, reaction] } =
      some (secondPromise, .ok (.flow (.ret (.bool false))) { both true with jobs := #[reaction] }) := by
  exact return_live (handler := secondHandler) (argument := .bool false) (later := [reaction])
    (s := { both true with jobs := #[second, reaction] })
    (o := continuation secondScope secondPromise false) (env := secondScope) (x := "live") (cell := ⟨1, 1⟩)
    (mutable := true) (reactions := []) rfl rfl rfl rfl rfl rfl rfl 0

/-- Even with a runnable second job, do not treat the first call's
rejection handler as a fulfillment handler. -/
theorem wrong_handler (flag : Bool) :
    let wrong := Job.reaction .fulfill none (some (.obj ⟨1, 3⟩)) (.bool false)
    (both flag).objAt ⟨1, 3⟩ = some (continuation scope promise true) ∧
    resume 8 { both flag with jobs := #[wrong, second] } = none :=
  ⟨rfl, rfl⟩

/-- The real job dispatch resumes the same frames and settles the outer
promise. This primitive result has no listeners to enqueue. -/
def settled (flag : Bool) : State World.probe :=
  (match AsyncPrefix.complete (Machine.call 8) promise (.ok (.bool flag)) (remaining flag) with
   | .ok _ s => some s
   | _ => none).get (by rfl)

theorem after_settlement (flag : Bool) (n : Nat) :
    ((remaining flag).objAt promise).bind Obj.promise = some (.pending []) ∧
    Machine.stepJob (n + 9) (both flag) =
      .ok (some (reaction, ⟨.ok (.obj promise), settled flag, none⟩)) (settled flag) ∧
    ((settled flag).objAt promise).bind Obj.promise = some (.fulfilled (.bool flag)) ∧
    (settled flag).jobs = #[second] ∧
    resume 8 (settled flag) =
      some (secondPromise, .ok (.flow (.ret (.bool false))) { settled flag with jobs := #[] }) := by
  refine ⟨rfl, (stepJob_complete_iff (first_resume flag n) .returned).mpr ?_, rfl, rfl, rfl⟩
  exact ⟨rfl, .obj promise, rfl, rfl⟩

/-- Swapping two equal-valued reactions settles the second invocation's
promise first. The first promise is still pending and its job is next. -/
theorem reversed_step :
    ∃ t, Machine.stepJob 9 { both true with jobs := #[second, reaction] } =
      .ok (some (second, ⟨.ok (.obj secondPromise), t, none⟩)) t ∧
      (t.objAt secondPromise).bind Obj.promise = some (.fulfilled (.bool false)) ∧
      (t.objAt promise).bind Obj.promise = some (.pending []) ∧ t.jobs = #[reaction] := by
  exact ⟨_, (stepJob_complete_iff reversed .returned).mpr ⟨rfl, .obj secondPromise, rfl, rfl⟩, rfl, rfl, rfl⟩

end QueuedReaction

end
