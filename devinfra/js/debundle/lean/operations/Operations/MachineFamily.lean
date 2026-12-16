module

public import Operations.CheckpointSelection
public import Operations.SuspendExchange
public import Operations.MachineSites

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
  apply OrderedGlobalRead.resumeRead (MachineSites.Kind.global.resolve (n+3) e binding)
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

/-- Congruence at the callback boundary does not require reaching the
call. Include short bounds, failed lookups and abrupt calls, and preserve
the callee cell for lexical resolution. -/
theorem callback {e e' : Env} (site : MachineSites.Kind) (kind : DeclKind) (x f arg : Name)
    (agree : Agree (Stmt.decl kind x (.call (site.callee f) [.var arg])).free e e') (n : Nat) :
    (Machine.execStmt true (n+8) e (.decl kind x (.call (site.callee f) [.var arg])) : M w Flow) =
      Machine.execStmt true (n+8) e' (.decl kind x (.call (site.callee f) [.var arg])) := by
  have dest := agree.vars x (by simp [Stmt.free])
  have read := agree.vars arg (by simp [Stmt.free, Expr.free, freeExprs])
  cases site with
  | global => exact globalCall dest read kind f n
  | lexical =>
    exact OrderedCall.declaration dest
      (agree.vars f (by simp [Stmt.free, MachineSites.Kind.callee, Expr.free]))
      (.inr ⟨arg, rfl, read⟩) kind (n+6)

def callbackInitializer (lexical : Bool) : Stmt → Bool
  | .decl _ _ (.call (.var _) [.var _]) => lexical
  | .decl _ _ (.call (.prim (.globalRef _) []) [.var _]) => true
  | _ => false

def globalInitializer := callbackInitializer false

def scopesOk : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (callbackInitializer true u.stmt || compatible [u] [v]) && scopesOk us vs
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
      rcases ok.1 with extra | ordinary
      case inr => exact run_same (.cons head .nil) ordinary m
      obtain ⟨id, stmt, env⟩ := u
      obtain ⟨id', stmt', env'⟩ := v
      obtain ⟨ids, stmts, agree⟩ := head
      dsimp only [LinkedUnit.id, LinkedUnit.stmt] at ids stmts extra
      subst id'; subst stmt'
      unfold callbackInitializer at extra
      split at extra
      · rename_i kind x f arg
        have h := callback (w := world) .lexical kind x f arg agree m
        simp only [MachineSites.Kind.callee, LinkedUnit.env] at h
        simp only [Machine.runUnits, h]
      · rename_i kind x f arg
        have h := callback (w := world) .global kind x f arg agree m
        simp only [MachineSites.Kind.callee, LinkedUnit.env] at h
        simp only [Machine.runUnits, h]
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

/-- Cut after the last displaced executable unit. Unmatched units are
still checked by the suffix proof. -/
def exchangeCount (us vs : List LinkedUnit) : Nat :=
  (us.zip vs).zipIdx.foldl (fun k ((a,b),i) => if a.id == b.id then k else i+1) 0

/-- The reusable part of an exchange. The caller proves the prefix
either statically for every bound or just at the requested bound. -/
structure Schedule (pair : CheckedProbePair p q) (count : Nat) : Prop where
  ready : pair.before.ready = pair.after.ready
  root : pair.before.ready.region = 0
  tail : MachineExchange.EqualRuns ((active pair.before).drop count) ((active pair.after).drop count)

def schedule (pair : CheckedProbePair p q) (count : Nat) :
    Except String (PLift (Schedule pair count)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "changed link state"
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0))
    | throw "non-root region"
  let us := active pair.before
  let vs := active pair.after
  if (us.take count).map LinkedUnit.id == (vs.take count).map LinkedUnit.id then
    throw "expected an exchange"
  let some ⟨tail⟩ := sameUnits? (us.drop count) (vs.drop count) | throw "changed suffix"
  let .isTrue ok := (inferInstance : Decidable (scopesOk (us.drop count) (vs.drop count) = true))
    | throw "unsupported suffix scope"
  return ⟨ready, root, suffix tail ok⟩

theorem Schedule.before {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (exchanged : SuspendExchange.EqualPrefix pair.before.ready n
      ((active pair.before).take count) ((active pair.after).take count)) (w : World) (d : Display) :
    beforeJobs w d (n+8) p = beforeJobs w d (n+8) q := by
  have initial : (linkState w d pair.before.ready).region = 0 := c.root
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
    ← c.ready]
  rw [filter_inert (n+6) (unitsOf pair.before.linked) _ initial,
    filter_inert (n+6) (unitsOf pair.after.linked) _ initial]
  let us := active pair.before
  let vs := active pair.after
  change Machine.runUnits true (n+8) us _ = Machine.runUnits true (n+8) vs _
  rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
    MachineExchange.append, MachineExchange.append, c.tail w n, M.bind_apply, M.bind_apply, exchanged w d]

def check (p q : Program) : Except String (Checked p q) := do
  let pair ← checkProbePair p q
  let .isTrue publicNames := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw "changed public cells"
  let us := active pair.before
  let vs := active pair.after
  let count := exchangeCount us vs
  let ⟨checked⟩ ← schedule pair count
  let some ⟨direct⟩ := MachineExchange.checkStatic? (us.take count) (vs.take count)
    | throw "unsupported static exchange"
  return ⟨pair.sameExports publicNames, fun w d n =>
    checked.before (n := n) (fun v display => congrFun (direct v n) (linkState v display pair.before.ready)) w d⟩

theorem finish (w : World) (d : Display) (fuel : Nat) (p : Program) :
    Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) :=
  MachineCheckpoint.finish w d fuel p

namespace Checked

variable (c : Checked p q)

include c

theorem run (w : World) (d : Display) (n : Nat) :
    Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q :=
  MachineCheckpoint.transfer (c.before w d n)

theorem beforeAt (w : World) (d : Display) (fuel : Nat) (h : 8 ≤ fuel) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  simpa only [Nat.sub_add_cancel h] using c.before w d (fuel-8)

theorem runAt (w : World) (d : Display) (fuel : Nat) (h : 8 ≤ fuel) :
    Machine.runProgram true w d fuel p = Machine.runProgram true w d fuel q :=
  MachineCheckpoint.transfer (c.beforeAt w d fuel h)

end Checked


/-- A throw returns the synchronous state, even when a later host
checkpoint drains jobs. Normal startup includes that drain. -/
abbrev ending (error : Option Val) (paused final : State w) :=
  MachineCheckpoint.ending error paused final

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
    Observed p w d fuel error paused final :=
  ⟨user, hit, drain, MachineCheckpoint.of_drain hit drain⟩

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
  let reached ← MachineCheckpoint.select (beforeJobs w d fuel p) error
  match drain : Machine.drainJobs fuel fuel reached.paused with
  | .ok () t =>
    let source := observe reached.user reached.hit drain
    return ⟨reached.paused, t, source, c.transfer bound source⟩
  | _ => throw "incomplete checkpoint"

end EsmSplit.Approaches.Operations.MachineFamily

end
