module

public import Operations.Machine.ReadArgument
public import EsmSplit.CoreJS.Machine.MachineCallIsolation

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineReadArgument

open CoreJS CoreJS.Machine MachineScope

variable {w : World} {env : Env} {fn x : Name} {tail : List Expr}
  {r : Nat} {source a : Addr} {s : State w} {v : Val}

/-- Keep the callee lookup, including its possible ReferenceError. Once
it succeeds the machine can continue with the saved first operand. -/
def effect (env : Env) (fn : Name) (v : Val) (tail : List Expr) (n : Nat) : M w Flow := do
  let f ← readVar env fn
  let closed := env.capture (freeExprs tail)
  let ret ← Machine.run (n+1) (.args closed tail, [.argTail [v], .callArgs f .undef, .exprStmt])
  ret.flow?

private theorem saved_frame (nz : r ≠ 0) {f : Val}
    (safe : SafeVal (ArgumentEnvelope r source) f) (first : SafeVal (ArgumentEnvelope r source) v)
    (scope : Env.Safe (ArgumentEnvelope r source) (env.capture (freeExprs tail))) (n : Nat) :
    ReachFrame (· ≠ source.region) r (· = source) [] (ArgumentEnvelope r source)
      (ResultSafe (ArgumentEnvelope r source)) (Machine.run (W := w) n
        (.args (env.capture (freeExprs tail)) tail, [.argTail [v], .callArgs f .undef, .exprStmt])) := by
  have away := ArgumentEnvelope.away (r := r) (source := source)
  have intrinsic := ArgumentEnvelope.intrinsic source nz
  have fresh := ArgumentEnvelope.fresh r source
  have frames := machineFrames (W := w) n away (fun a h => (fresh a h).1)
    (fun a h => (fresh a h).2) intrinsic
  have roots : SavedRoots (ArgumentEnvelope r source) [.argTail [v], .callArgs f .undef, .exprStmt] := by
    simpa [CoreJS.Frame.nodes, Val.nodes, SafeVal] using And.intro first safe
  exact frames.execute [] (by simp) (.args (env.capture (freeExprs tail)) tail,
    [.argTail [v], .callArgs f .undef, .exprStmt]) ⟨scope,roots⟩

theorem Checked.rest_frame (hit : Checked s r source env fn x tail) (n : Nat) :
    FramesAt r (· = source) (hit.rest (env.capture (freeExprs tail)) [.exprStmt] n) s :=
  (saved_frame (w := w) (env := env) (tail := tail) hit.site.region.1 hit.site.fnSafe hit.site.firstSafe
    hit.site.tailSafe n).framesAt s hit.site.access hit.site.region.2

theorem effect_frame (nz : r ≠ 0) (found : env.vars.lookup fn = some a)
    (allowed : ArgumentEnvelope r source (.cell a)) (first : SafeVal (ArgumentEnvelope r source) v)
    (scope : Env.Safe (ArgumentEnvelope r source) (env.capture (freeExprs tail))) (n : Nat) :
    ReachFrame (· ≠ source.region) r (· = source) [] (ArgumentEnvelope r source)
      (FlowSafe (ArgumentEnvelope r source)) (effect env fn v tail n : M w Flow) := by
  have away := ArgumentEnvelope.away (r := r) (source := source)
  have intrinsic := ArgumentEnvelope.intrinsic source nz
  have fresh := ArgumentEnvelope.fresh r source
  unfold effect
  apply (reachFrame_resolvedReadVar away (nativeErrorsFramed (fun a h => (fresh a h).1) intrinsic)
    found allowed).bind
  intro f safe
  exact (saved_frame (w := w) (env := env) (tail := tail) nz safe first scope (n+1)).bind
    fun _ h => h.flow_frame

theorem statement_effect (found : env.vars.lookup fn = some a) (first : readVar env x s = .ok v s)
    (args : Args tail) (n : Nat) :
    Machine.execStmt (n+8) env (.expr (.call (.var fn) (.var x :: tail))) s =
      effect env fn v tail n s := by
  cases live : (s.cellAt a).bind Binding.value with
  | some f =>
    obtain ⟨b, cell, value⟩ := Option.bind_eq_some_iff.mp live
    have read := (ArgumentRead.of_cell (r := a.region+1) found (by omega) cell value).live
    change (Machine.run (n+7) (.expr env (.call (.var fn) (.var x :: tail)), [.exprStmt]) >>= Ret.flow?) s = _
    rw [M.bind_apply, enter read first args (Agree.capture env _) _ (n+1)]
    simp only [effect, M.bind_apply, read]
  | none =>
    change ((Next.over [.callCallee env (.var x :: tail), .exprStmt] <$>
      guarded (do give (.val (← readVar env fn)))) >>= Machine.run (n+5) >>= Ret.flow?) s = _
    simp only [effect, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases read : readVar env fn s with
    | ok f t =>
      have eq := readVar_failed_bind found live (fun _ => pure true) (fun _ => pure false)
      rw [M.bind_apply, M.bind_apply, read] at eq
      cases eq
    | _ => rfl

end EsmSplit.Approaches.Operations.MachineReadArgument
