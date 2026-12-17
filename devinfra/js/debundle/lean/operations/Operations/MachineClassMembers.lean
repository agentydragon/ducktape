module

public import Operations.MachineClassWorld

public section

namespace EsmSplit.Approaches.Operations.MachineClassMembers

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {env : Env} {proto c : Addr} {s : State World.probe}

/-- Enter the key expression, evaluate it and install the member. The
membersCons frame will collect the field key after the remaining members. -/
structure Head (env : Env) (proto c : Addr) (s : State World.probe) (m : ClassMember) where
  next : State World.probe
  field : Option (Bool × PropertyKey)
  short : ∀ (w : World) d ms k n, n < 3 →
    Machine.run n (.members env proto c (m :: ms), k) (linkState w d s) = .fuel
  step : ∀ (w : World) d ms k n,
    Machine.run (n+3) (.members env proto c (m :: ms), k) (linkState w d s) =
      Machine.run n (.members env proto c ms, .membersCons field :: k) (linkState w d next)

private theorem stringKey {a : JSString} {key : String} (hit : a.toString? = some key) :
    (toKey (.str a) : M w PropertyKey) = pure (.str key) := by
  unfold toKey
  simp only [toStr, pure_bind, hit]
  rfl

private def member (st : Bool) (a : JSString) (f : Func) : MethodKind → ClassMember
  | .method => .method st (.str a) f
  | .getter => .getter st (.str a) f
  | .setter => .setter st (.str a) f

private def method? (env : Env) (proto c : Addr) (s : State World.probe)
    (st : Bool) (a : JSString) (f : Func) (kind : MethodKind) :
    Option (Head env proto c s (member st a f kind)) := do
  let some key := a.toString?.attach | none
  let home := if st then c else proto
  let .isTrue own := (inferInstance : Decidable (home.region ≠ 0)) | none
  match made : defineMethod env home home (.str key.val) false kind f s with
  | .ok () t =>
    return ⟨t, none, by
      intro w d ms k n low
      match n with
      | 0 | 1 | 2 => cases kind <;> rfl
      | n+3 => omega, by
      intro w d ms k n
      have done := defineMethod_from_probe own made w d
      unfold home at done
      have resumeStep : resume (hooks w n) (.val (.str a))
          (.memberKey env proto c (member st a f kind) ms) (linkState w d s) =
          .ok (.members env proto c ms, [.membersCons none]) (linkState w d t) := by
        cases kind <;> simp only [member, resume, Ret.val?, pure_bind, stringKey key.property,
          M.bind_apply, done] <;> rfl
      have equation : Machine.run (n+3) (.members env proto c (member st a f kind :: ms), k)
          (linkState w d s) = ((Next.over k <$> guarded (resume (hooks w n) (.val (.str a))
          (.memberKey env proto c (member st a f kind) ms))) >>= Machine.run n) (linkState w d s) := by
        cases kind <;> rfl
      rw [equation]
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, resumeStep] <;> rfl⟩
  | _ => none

private def head? (env : Env) (proto c : Addr) (s : State World.probe) :
    (m : ClassMember) → Option (Head env proto c s m)
  | .method st (.str a) f => method? env proto c s st a f .method
  | .getter st (.str a) f => method? env proto c s st a f .getter
  | .setter st (.str a) f => method? env proto c s st a f .setter
  | .field st (.str a) init => do
    let some key := a.toString?.attach | none
    return ⟨s, some (st, .str key.val), by
      intro w d ms k n low
      match n with
      | 0 | 1 | 2 => rfl
      | n+3 => omega, by
      intro w d ms k n
      change ((Next.over k <$> guarded (resume (hooks w n) (.val (.str a))
          (.memberKey env proto c (.field st (.str a) init) ms))) >>= Machine.run n) (linkState w d s) = _
      simp only [resume, Ret.val?, pure_bind, stringKey key.property]
      rfl⟩
  | _ => none

/-- Three forward ticks and one return per member, plus the final
empty-list tick. No method body runs while creating its closure. -/
structure Budget (env : Env) (proto c : Addr) (s : State World.probe) (ms : List ClassMember) where
  next : State World.probe
  keys : List (Bool × PropertyKey)
  short : ∀ (w : World) d k n, n < ms.length * 4 + 1 →
    Machine.run n (.members env proto c ms, k) (linkState w d s) = .fuel
  run : ∀ (w : World) d k n,
    Machine.run (n + (ms.length * 4 + 1)) (.members env proto c ms, k) (linkState w d s) =
      Machine.run n (.ret (.keys keys), k) (linkState w d next)

private def prepend {m ms} (first : Head env proto c s m)
    (tail : Budget env proto c first.next ms) : Budget env proto c s (m :: ms) :=
  ⟨tail.next, first.field.toList ++ tail.keys, by
    intro w d k n low
    simp only [List.length_cons] at low
    by_cases tiny : n < 3
    · exact first.short w d ms k n tiny
    obtain ⟨j, rfl⟩ : ∃ j, n = j+3 := ⟨n-3, by omega⟩
    rw [first.step]
    by_cases short : j < ms.length * 4 + 1
    · exact tail.short w d _ j short
    rw [show j = 0 + (ms.length * 4 + 1) by omega, tail.run]
    rfl, by
    intro w d k n
    rw [show n + ((m :: ms).length * 4 + 1) = (n+1 + (ms.length * 4 + 1)) + 3 by
      simp only [List.length_cons]; omega, first.step, tail.run]
    rfl⟩

def check? (env : Env) (proto c : Addr) (s : State World.probe) :
    (ms : List ClassMember) → Option (Budget env proto c s ms)
  | [] => some ⟨s, [], by
      intro w d k n low
      have : n = 0 := by simpa using low
      subst n; rfl, by intro w d k n; rfl⟩
  | m :: ms => do
    let first ← head? env proto c s m
    let rest ← check? env proto c first.next ms
    return prepend first rest

end EsmSplit.Approaches.Operations.MachineClassMembers

end
