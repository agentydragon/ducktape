module

public import Operations.SuspendExchange
public import Operations.Reference

@[expose] public section

/-! Check a changed schedule once. Its derivation does not inspect the
world, presentation, fuel or any execution. Equality before the FIFO
drain includes the saved activations, host state and handed objects.
Only a separate source witness below can establish a modeled ending. -/

namespace EsmSplit.Approaches.Operations.MachineFamily

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program} {w : World} {d : Display} {fuel : Nat}

open Machine in
/-- A global lookup need not be pure. Evaluate the variable argument
in the state returned by that lookup, including any TDZ failure. -/
theorem globalCall {e e' : Env} {x arg : Name}
    (dest : e.vars.lookup x = e'.vars.lookup x)
    (read : e.vars.lookup arg = e'.vars.lookup arg)
    (kind : DeclKind) (binding : String) (n : Nat) :
    (Machine.execStmt true (n+8) e
      (.decl kind x (.call (.prim (.globalRef binding) []) [.var arg])) : M w Flow) =
    Machine.execStmt true (n+8) e'
      (.decl kind x (.call (.prim (.globalRef binding) []) [.var arg])) := by
  unfold Machine.execStmt
  apply M.bind_congr _ (fun _ => rfl)
  let dst (env : Env) := [Frame.declStmt env kind x]
  let callStack (env : Env) := Frame.callCallee env [.var arg] :: dst env
  apply OrderedGlobalRead.resumeRead (prim (Machine.call true (n+3)) (.globalRef binding) [])
    (callStack e) (callStack e') (n+3)
  · intro f
    let argv (env : Env) := Frame.argHead env false [] :: Frame.callArgs f .undef :: dst env
    have step (env : Env) : (Machine.run true (n+1) (.expr env (.var arg), argv env) : M w Ret) =
        (Next.over (argv env) <$> guarded (do give (.val (← readVar env arg))) >>= Machine.run true n) := rfl
    change (Machine.run true (n+1) (.expr e (.var arg), argv e) : M w Ret) =
      Machine.run true (n+1) (.expr e' (.var arg), argv e')
    rw [step, step, readVar_agree read]
    apply OrderedGlobalRead.resumeRead
    · intro v
      match n with
      | 0 | 1 | 2 | 3 => rfl
      | m+4 =>
        apply OrderedGlobalRead.resumeRead (Machine.call true m f .undef [v]) (dst e) (dst e') m
        · exact OrderedGlobalRead.finish dest kind m
        · intro err; cases m <;> rfl
    · intro err; match n with
      | 0 | 1 | 2 | _+3 => rfl
  · intro err; rfl

def globalInitializer : Stmt → Bool
  | .decl _ _ (.call (.prim (.globalRef _) []) [.var _]) => true
  | _ => false

def scopesOk : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (compatible [u] [v] || globalInitializer u.stmt) && scopesOk us vs
  | _, _ => false

theorem suffix {us vs : List LinkedUnit} (same : SameUnits us vs) (ok : scopesOk us vs)
    : MachineExchange.EqualRuns us vs := by
  intro world m
  induction same with
  | nil => rfl
  | @cons u v us vs head tail ih =>
    simp only [scopesOk, Bool.and_eq_true, Bool.or_eq_true] at ok
    have first : (Machine.runUnits true (m+8) [u] : M world Unit) =
        Machine.runUnits true (m+8) [v] := by
      rcases ok.1 with ordinary | extra
      · exact run_same (.cons head .nil) ordinary m
      obtain ⟨id, stmt, env⟩ := u
      obtain ⟨id', stmt', env'⟩ := v
      obtain ⟨ids, stmts, agree⟩ := head
      dsimp only [LinkedUnit.id, LinkedUnit.stmt] at ids stmts extra
      subst id'; subst stmt'
      unfold globalInitializer at extra
      split at extra
      · rename_i kind x binding arg
        simp only [Machine.runUnits]
        rw [globalCall
          (agree.vars x (by simp [Stmt.free]))
          (agree.vars arg (by simp [Stmt.free, Expr.free, freeExprs]))]
      · contradiction
    change (Machine.runUnits true (m+8) ([u] ++ us) : M world Unit) =
      Machine.runUnits true (m+8) ([v] ++ vs)
    rw [MachineExchange.append,
      MachineExchange.append, first, ih ok.2]

structure Checked (p q : Program) : Type where
  sameExports : SameExports p q
  before : ∀ w d n, beforeJobs w d (n+8) p = beforeJobs w d (n+8) q

/-- Turn a family of static exchanges into one pre-drain equality at
each bound, on the linked programs rather than just their unit lists. -/
theorem beforeOfExchange {n : Nat} (c : SuspendExchange.Checked p q n) (w : World) (d : Display) :
    beforeJobs w d (n+8) p = beforeJobs w d (n+8) q := by
  simp only [beforeJobs, M.bind_apply, (c.pair.before.forWorld w d).equation,
    (c.pair.after.forWorld w d).equation]
  exact c.beforeDrain w d

/-- Use the static part of SuspendExchange.checkPrefix. Unlike a
reached-state exchange, this script works at every supported bound.
The cut goes through the last displaced executable unit. -/
def check (p q : Program) : Except String (Checked p q) := do
  let pair ← checkProbePair p q
  let .isTrue publicNames := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw "changed public cells"
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "changed link state"
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0))
    | throw "non-root region"
  let us := active pair.before
  let vs := active pair.after
  let count := (us.zip vs).zipIdx.foldl (fun k ((a,b),i) => if a.id == b.id then k else i+1) 0
  if same : (us.take count).map LinkedUnit.id = (vs.take count).map LinkedUnit.id then
    throw "expected an exchange"
  else
    let some ⟨prefixEq⟩ := MachineExchange.checkStatic? (us.take count) (vs.take count)
      | throw "unsupported static exchange"
    let some ⟨tail⟩ := sameUnits? (us.drop count) (vs.drop count) | throw "changed suffix"
    if scopes : compatible (us.drop count) (vs.drop count) then
      return ⟨pair.sameExports publicNames, fun w d n =>
        beforeOfExchange (n := n) ⟨pair, ready, root, count, same,
          fun v display => congrFun (prefixEq v n) (linkState v display pair.before.ready),
          tail, scopes⟩ w d⟩
    let .isTrue ok := (inferInstance : Decidable (scopesOk (us.drop count) (vs.drop count) = true))
      | throw "unsupported suffix scope"
    return ⟨pair.sameExports publicNames, by
      intro w d n
      have initial : (linkState w d pair.before.ready).region = 0 := root
      simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
        ← ready]
      rw [filter_inert (n+6) (unitsOf pair.before.linked) _ initial,
        filter_inert (n+6) (unitsOf pair.after.linked) _ initial]
      change Machine.runUnits true (n+8) us _ = Machine.runUnits true (n+8) vs _
      rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
        MachineExchange.append, MachineExchange.append, prefixEq w n, suffix tail ok w n]⟩

theorem finish (w : World) (d : Display) (fuel : Nat) (p : Program) :
    Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl

namespace Checked

variable (c : Checked p q)

include c

theorem run (w : World) (d : Display) (n : Nat) :
    Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q := by
  rw [finish, finish, c.before]

theorem beforeAt (w : World) (d : Display) (fuel : Nat) (h : 8 ≤ fuel) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  simpa only [Nat.sub_add_cancel h] using c.before w d (fuel-8)

theorem runAt (w : World) (d : Display) (fuel : Nat) (h : 8 ≤ fuel) :
    Machine.runProgram true w d fuel p = Machine.runProgram true w d fuel q := by
  simpa only [Nat.sub_add_cancel h] using c.run w d (fuel-8)

end Checked


/-- A throw returns the synchronous state, even when a later host
checkpoint drains jobs. Normal startup includes that drain. -/
def ending (error : Option Val) (paused final : State w) : Res w Unit :=
  match error with
  | none => .ok () final
  | some e => .throw e paused

structure Observed (p : Program) (w : World) (d : Display) (fuel : Nat)
    (error : Option Val) (paused final : State w) : Prop where
  user : ∀ e, error = some e → e.engineError = false
  before : beforeJobs w d fuel p = ending error paused paused
  drained : Machine.drainJobs fuel fuel paused = .ok () final
  run : Machine.runProgram true w d fuel p = ending error paused final

variable {error : Option Val} {paused final : State w}

theorem observe (user : ∀ e, error = some e → e.engineError = false)
    (hit : beforeJobs w d fuel p = ending error paused paused)
    (drain : Machine.drainJobs fuel fuel paused = .ok () final) :
    Observed p w d fuel error paused final := by
  refine ⟨user, hit, drain, ?_⟩
  rw [finish, hit]
  cases error with
  | none => exact drain
  | some => rfl

/-- Transport any facts about the two states without re-running the
candidate, including identities across the host checkpoint. -/
theorem Checked.transfer (c : Checked p q) (bound : 8 ≤ fuel)
    (source : Observed p w d fuel error paused final) :
    Observed q w d fuel error paused final :=
  observe source.user ((c.beforeAt w d fuel bound).symm.trans source.before) source.drained

/-- Exact synchronous outcome and two shared checkpoints. The caller
chooses the expected user exception (or none for a normal branch). -/
structure Branch (p q : Program) (w : World) (d : Display) (fuel : Nat) (error : Option Val) where
  paused : State w
  final : State w
  source : Observed p w d fuel error paused final
  target : Observed q w d fuel error paused final

/-- Only the source executes. Reject missing replies, engine diagnostics,
violations, fuel exhaustion and an incomplete job drain. -/
def Checked.branch (c : Checked p q) (w : World) (d : Display) (fuel : Nat)
    (error : Option Val) : Except String (Branch p q w d fuel error) := do
  let .isTrue bound := (inferInstance : Decidable (8 ≤ fuel)) | throw "insufficient machine bound"
  let finishBranch (s : State w) (user : ∀ e, error = some e → e.engineError = false)
      (hit : beforeJobs w d fuel p = ending error s s) :
      Except String (Branch p q w d fuel error) :=
    match drain : Machine.drainJobs fuel fuel s with
    | .ok () t =>
      let source := observe user hit drain
      .ok ⟨s, t, source, c.transfer bound source⟩
    | _ => .error "incomplete checkpoint"
  match hit : beforeJobs w d fuel p with
  | .ok () s =>
    if normal : error = none then
      finishBranch s (by simp [normal]) (by rw [normal]; exact hit)
    else throw "expected a throw"
  | .throw e s =>
    if raised : error = some e ∧ e.engineError = false then
      finishBranch s (by simp [raised.1, raised.2]) (by rw [raised.1]; exact hit)
    else throw "unexpected or opaque exception"
  | _ => throw "incomplete startup"

end EsmSplit.Approaches.Operations.MachineFamily

end
