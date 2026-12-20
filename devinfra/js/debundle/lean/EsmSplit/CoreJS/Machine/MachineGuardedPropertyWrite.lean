module

public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.GuardedPropertyWrite

@[expose] public section

namespace CoreJS.Machine

/-- The conditional body of esbuild's normal-property helper. Re-reading the
three parameters is effect-free in this frame. A live negative lookup selects
the assignment, independent of the code in the other branch. -/
theorem guardedPropertyWrite {s : State W} {env : Env} {receiver : Addr} {o : Obj}
    {key : String} {v : Val} {baseName keyName valueName : Name}
    (base : readVar env baseName s = .ok (.obj receiver) s)
    (name : readVar env keyName s = .ok (.str key) s)
    (value : readVar env valueName s = .ok v s)
    (present : s.objAt receiver = some o) (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true)
    (unsealed : W.sealedBy receiver = none)
    (allows : s.rootAllowsOwnData receiver key v)
    (absent : hasProp (.str key) (.obj receiver) s = .ok (.bool false) s)
    (ordinaryMiss : missingIntegerIndexOwner s receiver (.str key) = none)
    (otherBranch : Expr) :
    Evaluates s env (.cond (.hasProp (.var keyName) (.var baseName)) otherBranch
      (.assign (.member (.var baseName) (.var keyName)) (.var valueName))) 16 v (s.withOwnData receiver key v) := by
  intro k n
  let assign := Expr.assign (.member (.var baseName) (.var keyName)) (.var valueName)
  let branch := Frame.condTest env otherBranch assign
  change run (n+13+1) (.expr env (.var keyName), .hasKey env (.var baseName) :: branch :: k) s = _
  rw [Evaluates.named name]
  change run (n+11+1) (.expr env (.var baseName), .hasBase (.str key) :: branch :: k) s = _
  rw [Evaluates.named base]
  have miss := resumeValue absent (branch :: k) (n+10)
  change ((Next.over (branch :: k) <$> guarded (do
    give (.val (← hasProp (.str key) (.obj receiver))))) >>= run (n+10)) s = _
  rw [miss]
  let put := Frame.assignTarget env (.var valueName)
  change run (n+6+1) (.expr env (.var baseName), .targetBase env (.var keyName) :: put :: k) s = _
  rw [Evaluates.named base]
  change run (n+4+1) (.expr env (.var keyName), .targetKey (.obj receiver) :: put :: k) s = _
  rw [Evaluates.named name]
  change run (n+1+1) (.expr env (.var valueName), .assignPut env (.prop (.obj receiver) (.str key)) :: k) s = _
  rw [Evaluates.named value]
  change ((Next.over k <$> guarded (do
    setProp (call n) (.obj receiver) (.str key) v
    give (.val v))) >>= run n) s = _
  have wrote := setProp_after_absent present ordinary noView extensible unsealed absent ordinaryMiss (call n) v allows
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, wrote]
  rfl

end CoreJS.Machine

end
