module

public import EsmSplit.CoreJS.AwaitFulfillment
public import QueuedReaction.Witness

@[expose] public section

namespace QueuedReaction

open CoreJS CoreJS.AwaitFulfillment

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
      awaitHandler rest scope .discard promise false, awaitHandler rest scope .discard promise true,
      AsyncPrefix.pendingObject promiseProto, awaited,
      awaitHandler rest secondScope .discard secondPromise false,
      awaitHandler rest secondScope .discard secondPromise true]]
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
    resume (n + 3) (both flag) = some (promise, .ok (some (.bool flag)) (remaining flag)) := by
  exact return_live (handler := handler) (argument := .bool false) (later := [second])
    (s := both flag) (env := scope) (x := "live") (cell := live) (mutable := true) (reactions := [])
    rfl rfl rfl rfl rfl n

/-- Changing only FIFO order now selects the other promise and returns
the other call's value even though the job arguments agree. -/
theorem reversed :
    resume 4 { both true with jobs := #[second, reaction] } =
      some (secondPromise, .ok (some (.bool false)) { both true with jobs := #[reaction] }) := by
  exact return_live (handler := secondHandler) (argument := .bool false) (later := [reaction])
    (s := { both true with jobs := #[second, reaction] })
    (env := secondScope) (x := "live") (cell := ⟨1, 1⟩)
    (mutable := true) (reactions := []) rfl rfl rfl rfl rfl 1

/-- Even with a runnable second job, do not treat the first call's
rejection handler as a fulfillment handler. -/
theorem wrong_handler (flag : Bool) :
    let wrong := Job.reaction .fulfill none (some (.obj ⟨1, 3⟩)) (.bool false)
    (both flag).objAt ⟨1, 3⟩ = some (awaitHandler rest scope .discard promise true) ∧
    resume 4 { both flag with jobs := #[wrong, second] } = none :=
  ⟨rfl, rfl⟩

/-- Settle separately, for this primitive result and an outer promise
with no registered reactions. No resolver callbacks or host reentry are
needed in this case. -/
def settled (flag : Bool) : State World.probe :=
  (match AsyncPrefix.finish (callFn 4) promise (.ok (some (.bool flag)) (remaining flag)) with
   | .ok _ s => some s
   | _ => none).get (by rfl)

theorem after_settlement (flag : Bool) (n : Nat) :
    ((remaining flag).objAt promise).bind Obj.promise = some (.pending []) ∧
    (resume (n + 3) (both flag)).map (fun step => AsyncPrefix.finish (callFn (n + 3)) step.1 step.2) =
      some (.ok (.obj promise) (settled flag)) ∧
    ((settled flag).objAt promise).bind Obj.promise = some (.fulfilled (.bool flag)) ∧
    (settled flag).jobs = #[second] ∧
    resume 4 (settled flag) =
      some (secondPromise, .ok (some (.bool false)) { settled flag with jobs := #[] }) := by
  rw [first_resume]
  exact ⟨rfl, rfl, rfl, rfl, rfl⟩

end QueuedReaction

end
