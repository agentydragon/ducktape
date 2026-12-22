module

public import Operations.Machine.ClassWorld
public import Operations.Machine.IteratorKey
public import Operations.Machine.Region

public section

namespace EsmSplit.Approaches.Operations.MachineClassMembers

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {G : World → Prop} {env : Env} {proto c : Addr} {s : State World.probe}

/-- Enter the key expression, evaluate it and install the member. The
membersCons frame will collect the field key after the remaining members. -/
structure Head (G : World → Prop) (env : Env) (proto c : Addr) (s : State World.probe) (m : ClassMember) where
  ticks : Nat
  next : State World.probe
  field : Option (Bool × PropertyKey)
  short : ∀ (w : World), G w → ∀ d ms k n, n < ticks →
    Machine.run n (.members env proto c (m :: ms), k) (linkState w d s) = .fuel
  step : ∀ (w : World), G w → ∀ d ms k n,
    Machine.run (n+ticks) (.members env proto c (m :: ms), k) (linkState w d s) =
      Machine.run n (.members env proto c ms, .membersCons field :: k) (linkState w d next)

abbrev SymbolRead (G : World → Prop) := ∀ w, G w → MachineIteratorKey.Stable w

structure Key (G : World → Prop) (e : Expr) where
  ticks : Nat
  value : Val
  key : PropertyKey
  short : ∀ w, G w → ∀ (s : State w) env k n, n < ticks →
    Machine.run n (.expr env e,k) s = .fuel
  read : ∀ w, G w → ∀ (s : State w) env, Evaluates s env e ticks value s
  convert : ∀ w, (toKey value : M w PropertyKey) = pure key

def key? (stable : Option (PLift (SymbolRead G))) : (e : Expr) → Option (Key G e)
  | .str a => do
    let some key := a.toString?.attach | none
    return ⟨1,.str a,.str key.val,by
      intro w hw s env k n low
      obtain rfl : n = 0 := by omega
      rfl, fun _ _ _ _ _ _ => rfl,fun _ => stringKey key.property⟩
  | .get (.prim (.globalRef "Symbol") []) (.str name) => do
    let ⟨native⟩ ← stable
    if h : name = "iterator" then
      return by
        subst name
        exact ⟨7,.symbol (.wellKnown .iterator),.symbol (.wellKnown .iterator),
          fun w hw s _ => MachineIteratorKey.short (native w hw) s,
          fun w hw s _ => MachineIteratorKey.evaluates (native w hw) s,fun _ => rfl⟩
    else none
  | _ => none

theorem Key.operand {w : World} {e : Expr} {r : Nat} {R : Addr → Prop}
    (key : Key G e) (hw : G w) : MachineRegion.Operand w r R env e := by
  intro k _ cont n
  by_cases low : n < key.ticks
  · intro s t v u _ hit
    rw [key.short w hw s env k n low] at hit
    cases hit
  obtain ⟨j,rfl⟩ : ∃ j, n = j + key.ticks := ⟨n - key.ticks, by omega⟩
  have done : (Machine.run (j+key.ticks) (.expr env e,k) : M w Ret) =
      Machine.run j (.ret (.val key.value),k) := by
    funext s
    exact key.read w hw s env k j
  rw [done]
  exact cont j _

def operands? (stable : Option (PLift (SymbolRead G))) : (ms : List ClassMember) →
    Option (PLift (∀ w, G w → ∀ r R, MachineRegion.MemberOperands w r R ms))
  | [] => some ⟨fun _ _ _ _ => True.intro⟩
  | .method _ e _ :: ms | .getter _ e _ :: ms | .setter _ e _ :: ms | .field _ e _ :: ms => do
    let key ← key? stable e
    let ⟨tail⟩ ← operands? stable ms
    return ⟨fun w hw r R => ⟨fun _ => key.operand hw,tail w hw r R⟩⟩
  | _ => none

private def member (st : Bool) (a : Expr) (f : Func) : MethodKind → ClassMember
  | .method => .method st a f
  | .getter => .getter st a f
  | .setter => .setter st a f

private def method? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe)
    (st : Bool) (a : Expr) (f : Func) (kind : MethodKind) :
    Option (Head G env proto c s (member st a f kind)) := do
  let key ← key? stable a
  let home := if st then c else proto
  let .isTrue own := (inferInstance : Decidable (home.region ≠ 0)) | none
  match made : defineMethod env home home key.key false kind f s with
  | .ok () t =>
    let m := member st a f kind
    have enter {w} (s : State w) ms k n :
        Machine.run (n+1) (.members env proto c (m :: ms),k) s =
          Machine.run n (.expr env a,.memberKey env proto c m ms :: k) s := by
      cases kind <;> rfl
    return ⟨key.ticks+2, t, none, by
      intro w hw d ms k n low
      cases n with
      | zero => rfl
      | succ n =>
        rw [enter]
        by_cases small : n < key.ticks
        · exact key.short w hw _ _ _ _ small
        rw [show n = 0 + key.ticks by omega, key.read w hw]
        rfl, by
      intro w hw d ms k n
      rw [show n + (key.ticks+2) = (n+1+key.ticks)+1 by omega, enter, key.read w hw]
      have done := defineMethod_from_probe own made w d
      unfold home at done
      have resumeStep : resume (hooks w n) (.val key.value)
          (.memberKey env proto c (member st a f kind) ms) (linkState w d s) =
          .ok (.members env proto c ms, [.membersCons none]) (linkState w d t) := by
        cases kind <;> simp only [member, resume, Ret.val?, pure_bind, key.convert w,
          M.bind_apply, done] <;> rfl
      change ((Next.over k <$> guarded (resume (hooks w n) (.val key.value)
        (.memberKey env proto c (member st a f kind) ms))) >>= Machine.run n) (linkState w d s) = _
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, resumeStep] <;> rfl⟩
  | _ => none

private def head? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe) :
    (m : ClassMember) → Option (Head G env proto c s m)
  | .method st a f => method? stable env proto c s st a f .method
  | .getter st a f => method? stable env proto c s st a f .getter
  | .setter st a f => method? stable env proto c s st a f .setter
  | .field st (.str a) init => do
    let some key := a.toString?.attach | none
    return ⟨3, s, some (st, .str key.val), by
      intro w _ d ms k n low
      match n with
      | 0 | 1 | 2 => rfl
      | n+3 => omega, by
      intro w _ d ms k n
      change ((Next.over k <$> guarded (resume (hooks w n) (.val (.str a))
          (.memberKey env proto c (.field st (.str a) init) ms))) >>= Machine.run n) (linkState w d s) = _
      simp only [resume, Ret.val?, pure_bind, stringKey key.property]
      rfl⟩
  | _ => none

/-- One return per member after its key and installation, plus the final
empty-list tick. No method body runs while creating its closure. -/
structure Budget (G : World → Prop) (env : Env) (proto c : Addr) (s : State World.probe) (ms : List ClassMember) where
  ticks : Nat
  next : State World.probe
  keys : List (Bool × PropertyKey)
  short : ∀ (w : World), G w → ∀ d k n, n < ticks →
    Machine.run n (.members env proto c ms, k) (linkState w d s) = .fuel
  run : ∀ (w : World), G w → ∀ d k n,
    Machine.run (n + ticks) (.members env proto c ms, k) (linkState w d s) =
      Machine.run n (.ret (.keys keys), k) (linkState w d next)

private def prepend {m ms} (first : Head G env proto c s m)
    (tail : Budget G env proto c first.next ms) : Budget G env proto c s (m :: ms) :=
  ⟨first.ticks + tail.ticks + 1, tail.next, first.field.toList ++ tail.keys, by
    intro w hw d k n low
    by_cases tiny : n < first.ticks
    · exact first.short w hw d ms k n tiny
    obtain ⟨j, rfl⟩ : ∃ j, n = j+first.ticks := ⟨n-first.ticks, by omega⟩
    rw [first.step w hw]
    by_cases short : j < tail.ticks
    · exact tail.short w hw d _ j short
    rw [show j = 0 + tail.ticks by omega, tail.run w hw]
    rfl, by
    intro w hw d k n
    rw [show n + (first.ticks + tail.ticks + 1) = (n+1 + tail.ticks) + first.ticks by
      omega, first.step w hw, tail.run w hw]
    rfl⟩

def check? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe) :
    (ms : List ClassMember) → Option (Budget G env proto c s ms)
  | [] => some ⟨1, s, [], by
      intro w _ d k n low
      have : n = 0 := by simpa using low
      subst n; rfl, by intro w _ d k n; rfl⟩
  | m :: ms => do
    let first ← head? stable env proto c s m
    let rest ← check? stable env proto c first.next ms
    return prepend first rest

end EsmSplit.Approaches.Operations.MachineClassMembers

end
