module

public import Operations.MachineDeclaration
public import Operations.MachineProjection
public import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.HostAdmission

public section

namespace EsmSplit.Approaches.Operations.MachineIntrinsicBudget

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineProjection

/-- At nine ticks the declaration enters, reads the property in seven
transitions and performs the live write. The stop still needs one tick. -/
private theorem boundary {w : World} {s : State w} {env : Env} {x : Name} {e : Expr}
    {dest : Addr} {old v : Val} (bound : env.vars.lookup x = some dest)
    (live : s.cellAt dest = some ⟨some old, true⟩) (read : Reads s env e 7 v) (n : Nat) :
    Machine.execStmt (n+9) env (.decl .var x e) s =
      if n = 0 then .fuel else .ok .normal (s.assign dest v) := by
  have write : writeVar env x v s = .ok () (s.assign dest v) := by
    simp only [writeVar, bound, M.bind_apply, getState, live]
    rfl
  change (Machine.run (n+1+7) (.expr env e, [.declStmt env .var x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, read, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
    Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  cases n <;> rfl

/-- A lexical initializer needs its linked cell; var assignment must also
find an initialized writable binding in the reached store. -/
inductive Access (s : State w) (dest : Addr) : DeclKind → Prop where
  | var {old} (live : s.cellAt dest = some ⟨some old, true⟩) : Access s dest .var
  | lexical {kind} (lex : kind ≠ .var) (existsCell : (s.cellAt dest).isSome) : Access s dest kind

private def access? (s : State World.probe) (dest : Addr) (kind : DeclKind) :
    Option (PLift (Access s dest kind)) := do
  if h : kind = .var then
    match live : s.cellAt dest with
    | some ⟨some _, true⟩ => return ⟨h ▸ .var live⟩
    | _ => none
  else
    let .isTrue present := (inferInstance : Decidable ((s.cellAt dest).isSome = true)) | none
    return ⟨.lexical h present⟩

private theorem declBoundary {env : Env} {s : State w} {x : Name} {e : Expr} {k : DeclKind}
    {id dest v} (bound : env.vars.lookup x = some dest) (access : Access s dest k)
    (read : Reads {s with region := id+1} env e 7 v) (n : Nat) :
    CoreJS.inRegion id (Machine.execStmt (n+9) env (.decl k x e)) s =
      if n = 0 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  cases access with
  | var live =>
    have step := boundary bound (by exact live) read n
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step]
    cases n <;> rfl
  | lexical lex _ =>
    have step : Machine.execStmt (n+9) env (.decl k x e) {s with region := id+1} =
        (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) >>= Ret.flow?) {s with region := id+1} := by
      change (Machine.run (n+1+7) (.expr env e, [.declStmt env k x]) >>= Ret.flow?) _ = _
      rw [M.bind_apply, read, ← M.bind_apply]
    have finish : (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) : M w Ret) =
        ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>= Machine.run n) := by
      cases k <;> first | contradiction | rfl
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step, finish, initVar, bound]
    cases n <;> rfl

structure Capture (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (e : Expr) (kind : DeclKind := .var) where
  dest : Addr
  value : Val
  bound : env.vars.lookup x = some dest
  access : Access s dest kind
  descriptor : ∃ entry ∈ HostPromise.intrinsics ps, e = entry.readExpr ∧ entry.DirectRead
  read : ∀ w, HostPromise.Worlds ps w → ∀ r : State w, Reads r env e 7 value
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl kind x e, env)
  cost : budget.threshold = 10
  written : budget.next = {s.assign dest value with region := 0}

private def checked {ps : List HostPromise} {s : State World.probe} {id : Nat}
    {env : Env} {x : Name} {e : Expr} {kind : DeclKind} {dest : Addr} {v : Val}
    (bound : env.vars.lookup x = some dest) (access : Access s dest kind)
    (descriptor : ∃ entry ∈ HostPromise.intrinsics ps, e = entry.readExpr ∧ entry.DirectRead)
    (step : ∀ w, HostPromise.Worlds ps w → ∀ r : State w, Reads r env e 7 v) :
    Capture ps s id env x e kind :=
  ⟨dest, v, bound, access, descriptor, step, ⟨10, {s.assign dest v with region := 0}, by
    intro fuel w hw d
    have read := step w hw {linkState w d s with region := id+1}
    have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+9) env (.decl kind x e)) (linkState w d s) =
        if n = 0 then .fuel else .ok .normal (linkState w d {s.assign dest v with region := 0}) := by
      apply declBoundary bound _ read
      cases access with
      | var live => exact .var live
      | lexical lex present => exact .lexical lex present
    simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
    by_cases low : fuel < 10
    · rw [ite_eq_left low]
      have small := run 0
      rw [ite_eq_left rfl] at small
      exact Machine.Suspending.unitStep_fuel_of_le (by omega) small
    · rw [ite_eq_right low, show fuel = fuel - 9 + 9 by omega, run, ite_eq_right (by omega)]⟩, rfl, rfl⟩

/-- The marker can change the store, but not the linked environment or the
effective promises. Recheck access to the same destination in that store. -/
def Capture.after? {ps : List HostPromise} {s : State World.probe} {id : Nat}
    {env : Env} {x : Name} {e : Expr} {kind : DeclKind}
    (capture : Capture ps s id env x e kind) (next : State World.probe) :
    Option (Capture ps next id env x e kind) := do
  let ⟨access⟩ ← access? next capture.dest kind
  return checked capture.bound access capture.descriptor capture.read

/-- Only direct descriptor reads in the effective promise list qualify.
No claim is made about invoking the resulting value. -/
def capture? (ps : List HostPromise) (s : State World.probe) (id : Nat) (env : Env)
    (x : Name) (e : Expr) (kind : DeclKind := .var) : Option (Capture ps s id env x e kind) := do
  let some dest := (env.vars.lookup x).attach | none
  let ⟨access⟩ ← access? s dest.val kind
  let ⟨entry, mem, same, direct⟩ ← StableIntrinsic.selectDirect? (HostPromise.intrinsics ps) e
  return checked (v := entry.property.value.val) dest.property access ⟨entry, mem, same, direct⟩ (by
    intro w hw r
    rw [same]
    exact Reads.intrinsic (HostPromise.intrinsics_worlds hw entry mem) direct)

/-- Reusing a successful lookup agrees with resolving from scratch at any
reached store, including when the destination no longer permits the write. -/
theorem Capture.after?_eq_capture? {ps : List HostPromise} {s : State World.probe} {id : Nat}
    {env : Env} {x : Name} {e : Expr} {kind : DeclKind} {capture : Capture ps s id env x e kind}
    (hit : capture? ps s id env x e kind = some capture) (next : State World.probe) :
    capture.after? next = capture? ps next id env x e kind := by
  unfold capture? at hit ⊢
  revert hit
  cases (env.vars.lookup x).attach with
  | none => simp
  | some dest =>
    cases h : access? s dest.val kind with
    | none => simp [h]
    | some access =>
      cases StableIntrinsic.selectDirect? (HostPromise.intrinsics ps) e with
      | none => simp [h, bind]
      | some choice =>
        simp only [h, bind, Option.bind_some, pure, Option.some.injEq]
        intro hit
        subst capture
        rfl

theorem noCapture_after_write (ps : List HostPromise) {written : List HostRef} {binding : String}
    (hit : HostRef.binding binding ∈ written)
    {s : State World.probe} {id : Nat} {env : Env} {x : Name} {key : JSString} {kind : DeclKind}
    (found : Capture (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind) : False := by
  obtain ⟨entry, mem, same, _⟩ := found.descriptor
  have name : binding = entry.binding.name := by
    simp [StableIntrinsic.readExpr] at same
    exact same.1
  subst binding
  exact (HostPromise.intrinsic_after_write ps hit (d := entry)
    (value := .identity entry.binding.identity.handle) (by simp [HostPromise.reads]) mem).elim
/-- After a write to the receiver binding, no property of that binding
can be captured, even via a descriptor implied by a remaining promise. -/
theorem capture_after_write (ps : List HostPromise) {written : List HostRef} {binding : String}
    (hit : HostRef.binding binding ∈ written) (s : State World.probe) (id : Nat) (env : Env)
    (x : Name) (key : JSString) (kind : DeclKind) :
    capture? (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind = none := by
  cases capture? (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind with
  | none => rfl
  | some found =>
    exact (noCapture_after_write ps hit found).elim

/-- A write excludes a capture only for the receiver that the binding
actually denotes. Observed properties cannot be constant descriptors. -/
theorem noCapture_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    {s : State World.probe} {id : Nat} {env : Env} {x : Name} {kind : DeclKind}
    (found : Capture (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind) : False := by
  obtain ⟨entry, mem, same, _⟩ := found.descriptor
  simp [StableIntrinsic.readExpr] at same
  obtain ⟨name, member⟩ := same
  subst binding
  have holds := HostPromise.intrinsics_worlds ((HostPromise.withoutReads written ps).2 w hw) entry mem
  have identity := (receiver w.init).symm.trans (holds.1 w.init)
  simp only [Option.some.injEq, Prod.mk.injEq, HostValue.identity.injEq] at identity
  have eq := identity.1
  subst owner
  subst key
  have mutableMember : entry.constant = false := by simp [StableIntrinsic.constant, observed]
  exact HostPromise.intrinsic_after_write ps hit (d := entry)
    (value := entry.property.value) (by simp [HostPromise.reads, mutableMember]) mem

theorem capture_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    (s : State World.probe) (id : Nat) (env : Env) (x : Name) (kind : DeclKind) :
    capture? (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind = none := by
  cases capture? (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind with
  | none => rfl
  | some found => exact (noCapture_after_member_write ps hw receiver observed hit found).elim

end EsmSplit.Approaches.Operations.MachineIntrinsicBudget

end
