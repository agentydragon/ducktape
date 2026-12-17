module

public import Operations.MachineDeclaration
public import Operations.MachineProjection
import EsmSplit.CoreJS.HostAdmission

public section

namespace EsmSplit.Approaches.Operations.MachineIntrinsicBudget

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineProjection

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
    have live : kind = .var → ∃ old, (linkState w d s).cellAt dest = some ⟨some old, true⟩ := by
      cases access with
      | var cell => exact fun _ => ⟨_, cell⟩
      | lexical lex _ => exact fun h => (lex h).elim
    exact Reads.declarationBudget read bound live fuel⟩, rfl, rfl⟩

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
