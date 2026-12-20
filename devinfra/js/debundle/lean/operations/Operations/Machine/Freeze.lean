module

public import Operations.Machine.Collection

public section

namespace EsmSplit.Approaches.Operations.MachineFreeze

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineRegion

variable {w : World} {a : Addr} {env : Env} {fields : List PropDef}

private abbrev invoke : Frame := .callArgs (.host Object.freezeHandle) (.host IntrinsicName.object)

private theorem enter (native : StableIntrinsic.objectFreeze.Satisfied w) (env : Env)
    (fields : List PropDef) (k : List Frame) (n : Nat) :
    (Machine.run (n+7) (.expr env (FreezeInitializer.expression fields), k) : M w Ret) =
      Machine.run n (.args env [.obj fields], invoke :: k) := by
  funext s
  have route : StableIntrinsic.objectFreeze.dispatched = true := by
    have prefixNe : IntrinsicName.object.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    simp [StableIntrinsic.dispatched, StableIntrinsic.objectFreeze, IntrinsicIdentity.object, observedHostProperty, prefixNe]
  change Machine.run (n+3+3) (.expr env (.prim (.globalRef "Object") []),
    .methodBase env (.str "freeze") [.obj fields] :: k) s = _
  have binding : Evaluates s env (.prim (.globalRef "Object") []) 3 (.host IntrinsicName.object) s :=
    Evaluates.stableBinding native.1 (by decide)
  rw [binding]
  change ((Next.over k <$> guarded (do
    let f ← hostMember StableIntrinsic.objectFreeze.binding.identity.handle StableIntrinsic.objectFreeze.property.key
    pure (.args env [.obj fields], [.callArgs f (.host IntrinsicName.object)]))) >>= Machine.run n) s = _
  rw [StableIntrinsic.member_ok native route (by decide)]
  rfl

theorem evaluates {s t u : State w} {cost : Nat}
    (native : StableIntrinsic.objectFreeze.Satisfied w)
    (arg : Evaluates s env (.obj fields) cost (.obj a) t)
    (froze : objectFreeze (.obj a) t = .ok (.obj a) u) :
    Evaluates s env (FreezeInitializer.expression fields) (cost+12) (.obj a) u := by
  intro k n
  rw [show n+(cost+12) = n+4+cost+1+7 by omega, enter native]
  change Machine.run (n+4+cost) (.expr env (.obj fields),.argHead env false [] :: invoke :: k) s = _
  rw [arg]
  change ((Next.over k <$> guarded (do
    give (.val (← call n (.host Object.freezeHandle) (.host IntrinsicName.object) [.obj a])))) >>= Machine.run n) t = _
  cases n with
  | zero => rfl
  | succ n => exact resumeValue (m := objectFreeze (.obj a)) froze k (n+1)

private theorem localFreeze {r R} (own : a.region = r) :
    Local r R (objectFreeze (.obj a) : M w Val) := by
  unfold objectFreeze
  refine (local_getNonProxyObj own).bind' fun o => ?_
  split
  · exact local_unknown _
  split
  · exact local_unknown _
  exact (local_writeObj own _).bind' fun _ => local_pure _

/-- Keep the address from allocation through argument evaluation. Only
this address may be modified by the native method. -/
theorem operand {r R} (native : StableIntrinsic.objectFreeze.Satisfied w)
    (args : Fields w r R env fields) :
    Operand w r R env (FreezeInitializer.expression fields) := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | 4 | 5 | 6 =>
    have early (n : Nat) :
        (Machine.run (n+4) (.expr env (FreezeInitializer.expression fields),k) : M w Ret) =
          Machine.run n (.ret (.val (.host IntrinsicName.object)),
            .methodBase env (.str "freeze") [.obj fields] :: k) := by
      funext s
      have binding : Evaluates s env (.prim (.globalRef "Object") []) 3 (.host IntrinsicName.object) s :=
        Evaluates.stableBinding native.1 (by decide)
      exact binding _ n
    rw [early]
    exact local_outOfFuel
  | n+7 =>
    rw [enter native]
    match n with
    | 0 | 1 => exact local_outOfFuel
    | n+2 =>
      have tail := (h.cons invoke (fun _ _ => rfl)).cons (.argHead env false []) (fun _ _ => rfl)
      refine advance (n := n) (next := fun a => (.props env a fields,[.objectDone a]))
        tail (local_alloc { proto := some objectProto, props := [] }) ?_
      rintro a ⟨s,t,region,hit⟩
      have own := (alloc_region hit).trans region
      refine args own (tail.cons (.objectDone a) (fun _ _ => rfl)) ?_ n
      intro i
      match i with
      | 0 | 1 | 2 | 3 | 4 | 5 => exact local_outOfFuel
      | i+6 =>
        exact advance (n := i+1) (next := fun v => (.ret (.val v), []))
          h (localFreeze own) fun v _ => cont (i+1) v

private theorem wi_freeze (w : World) (d : Display) (own : a.region ≠ 0) :
    WorldIndependent w d (objectFreeze (.obj a)) (objectFreeze (.obj a)) := by
  unfold objectFreeze
  apply (wi_nonProxy w a).bind
  intro o
  split
  · exact fun _ => rfl
  split
  · exact fun _ => rfl
  simp only [writeObj_of_region own]
  exact fun _ => rfl

private def literal? (ps : List HostPromise) (s : State World.probe) (env : Env)
    (fields : List PropDef) (mem : .intrinsic .objectFreeze ∈ HostPromise.closure ps) :
    Option (MachineCollection.Initializer ps s env (FreezeInitializer.expression fields)) := do
  match made : alloc { proto := some objectProto, props := [] } s with
  | .ok a t =>
    let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
    let record ← MachineObject.remaining? a own t env fields
    match ran : objectFreeze (.obj a) record.next with
    | .ok (.obj b) u =>
      let .isTrue same := (inferInstance : Decidable (b = a)) | none
      have stable : ∀ w, HostPromise.Worlds ps w → StableIntrinsic.objectFreeze.Satisfied w :=
        fun w hw => HostPromise.closure_worlds hw _ mem
      return ⟨record.cost+1+12,.obj a,u,fun w hw r => operand (stable w hw) (record.operand w r),by
        intro w hw d
        have frozen := wi_freeze w d own record.next
        rw [ran,same,transportResult] at frozen
        refine evaluates (stable w hw) ?_ frozen
        intro k n
        have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] } s
        rw [made,transportResult] at linked
        let start : M w Next := do
          let addr ← alloc { proto := some objectProto, props := [] }
          pure (.props env addr fields, [.objectDone addr])
        change ((Next.over k <$> guarded start) >>= Machine.run (n+record.cost)) (linkState w d s) = _
        simp only [start,map_eq_pure_bind,guarded,attempt,M.bind_apply,linked]
        exact record.step w d k n⟩
    | _ => none
  | _ => none

def check? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (MachineCollection.Initializer ps s env e)
  | .callMethod (.prim (.globalRef global) []) (.str key) [.obj props] =>
    if h : global = "Object" ∧ key = "freeze" ∧ .intrinsic .objectFreeze ∈ HostPromise.closure ps then
      by obtain ⟨rfl,rfl,mem⟩ := h; exact literal? ps s env props mem
    else none
  | _ => none

end EsmSplit.Approaches.Operations.MachineFreeze

end
