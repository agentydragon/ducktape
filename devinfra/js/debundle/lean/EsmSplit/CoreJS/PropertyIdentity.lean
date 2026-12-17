module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.ObjectIdentity

public section

namespace CoreJS.PropertyIdentity

open Machine

variable {W : World} {s t u : State W} {env : Env} {root convert : Expr}
    {key : String} {a b : Addr} {o : Obj} {w e c : Bool}

/-- A resolved global object and a same-spelled lexical binding have
independent lookup paths. Only an own data descriptor licenses this shortcut.
The global object can also have been saved in a local alias. -/
theorem shadow (fuel n : Nat) {cell : Addr} {localValue : Val} {mutable : Bool}
    (base : ∀ k, run fuel (.expr env root, k) s = run (n+4) (.ret (.val (.obj a)), k) s)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data (.obj b) w e c))
    (binding : env.vars.lookup key = some cell)
    (value : s.cellAt cell = some ⟨some localValue, mutable⟩) (k : List Frame) :
    run (fuel+1) (.expr env (.get root (.str key)), k) s = run (n+1) (.ret (.val (.obj b)), k) s ∧
    run (n+2) (.expr env (.var key), k) s = run (n+1) (.ret (.val localValue), k) s := by
  constructor
  · change run fuel (.expr env root, .getBase env (.str key) :: k) s = _
    rw [base]
    change ((Next.over k <$> guarded (do give (.val (← getProp (Machine.call (n+1)) (.obj a) (.str key))))) >>=
      run (n+1)) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply,
      getProp_ownData (Machine.call (n+1)) found plain field]
    rfl
  · change ((Next.over k <$> guarded (do give (.val (← readVar env key)))) >>= run (n+1)) s = _
    simp only [map_eq_pure_bind, guarded, attempt, readVar, binding, M.bind_apply, getState, value]
    rfl

variable {fuel readFuel restFuel : Nat}
    (callee : ∀ k, run fuel (.expr env convert, k) s =
      run (readFuel+2) (.ret (.val (.host IntrinsicName.object)), k) t)
    (read : ∀ k, run readFuel (.expr env (.get root (.str key)), k) t =
      run (restFuel+1) (.ret (.val (.obj b)), k) u)

include callee read

/-- Evaluate the property once, including any inherited getter. The two
frames retain its result and the resolved converter across all the
remaining arguments, including any replacement of either binding. -/
theorem arguments (rest : List Expr) (k : List Frame) :
    run (fuel+1) (.expr env (.call convert (.get root (.str key) :: rest)), k) s =
      run restFuel (.args env rest,
        .argTail [.obj b] :: .callArgs (.host IntrinsicName.object) .undef :: k) u := by
  change run fuel (.expr env convert, .callCallee env (.get root (.str key) :: rest) :: k) s = _
  rw [callee]
  change run readFuel (.expr env (.get root (.str key)),
    .argHead env false rest :: .callArgs (.host IntrinsicName.object) .undef :: k) t = _
  rw [read]
  rfl

/-- Liveness is required in the state after all argument effects. No
classification of the object as a particular constructor is needed. -/
theorem converted (n : Nat) (rest : List Expr) {final : State W} {tail : List Val}
    (effects : ∀ k, run restFuel (.args env rest, k) u = run (n+3) (.ret (.vals tail), k) final)
    (live : final.objAt b = some o) (k : List Frame) :
    run (fuel+1) (.expr env (.call convert (.get root (.str key) :: rest)), k) s =
      run (n+1) (.ret (.val (.obj b)), k) final := by
  rw [arguments callee read rest, effects]
  have invoke := Machine.call_object_live live n .undef tail
  let resumeCall := (Next.over k <$> guarded (do give (.val (← Machine.call (W := W) (n+1)
    (.host IntrinsicName.object) .undef (.obj b :: tail))))) >>= run (n+1)
  have step : run (n+3) (.ret (.vals tail),
      .argTail [.obj b] :: .callArgs (.host IntrinsicName.object) .undef :: k) final =
      resumeCall final := by
    -- The await pause test distinguishes singleton argument lists.
    cases tail with
    | nil => rfl
    | cons _ more => cases more <;> rfl
  rw [step]
  simp only [resumeCall, map_eq_pure_bind, guarded, attempt, M.bind_apply, invoke]
  rfl

end CoreJS.PropertyIdentity

end
