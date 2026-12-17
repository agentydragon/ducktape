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
  source : Intrinsic (HostPromise.intrinsics ps) e
  bound : env.vars.lookup x = some dest
  access : Access s dest kind
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl kind x e, env)
  cost : budget.threshold = source.cost + 3
  written : budget.next = {s.assign dest source.value with region := 0}

private def checked {ps : List HostPromise} {s : State World.probe} {id : Nat}
    {env : Env} {x : Name} {e : Expr} {kind : DeclKind} {dest : Addr}
    (bound : env.vars.lookup x = some dest) (access : Access s dest kind)
    (source : Intrinsic (HostPromise.intrinsics ps) e) :
    Capture ps s id env x e kind :=
  ⟨dest, source, bound, access, ⟨source.cost + 3, {s.assign dest source.value with region := 0}, by
    intro fuel w hw d
    have read := source.read w (HostPromise.intrinsics_worlds hw) {linkState w d s with region := id+1} env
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
  return checked capture.bound access capture.source

/-- Closed primitive expressions use direct descriptor reads only from the
effective promise list. No call is authorized by recognizing a property. -/
def capture? (ps : List HostPromise) (s : State World.probe) (id : Nat) (env : Env)
    (x : Name) (e : Expr) (kind : DeclKind := .var) : Option (Capture ps s id env x e kind) := do
  let some dest := (env.vars.lookup x).attach | none
  let ⟨access⟩ ← access? s dest.val kind
  let source ← intrinsic? (HostPromise.intrinsics ps) e
  return checked dest.property access source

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
      cases intrinsic? (HostPromise.intrinsics ps) e with
      | none => simp [h, bind]
      | some choice =>
        simp only [h, bind, Option.bind_some, pure, Option.some.injEq]
        intro hit
        subst capture
        rfl

private theorem memberDescriptor {entries : List StableIntrinsic} {base key : Expr}
    (source : Intrinsic entries (.get base key)) :
    ∃ d ∈ entries, Expr.get base key = d.readExpr := by
  obtain ⟨_, _, _, derivation, _⟩ := source
  cases derivation with
  | literal hit => cases hit
  | direct mem _ => exact ⟨_, mem, rfl⟩

theorem noCapture_after_write (ps : List HostPromise) {written : List HostRef} {binding : String}
    (hit : HostRef.binding binding ∈ written)
    {s : State World.probe} {id : Nat} {env : Env} {x : Name} {key : JSString} {kind : DeclKind}
    (found : Capture (HostPromise.withoutReads written ps).1 s id env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind) : False := by
  obtain ⟨entry, mem, same⟩ := memberDescriptor found.source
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
  obtain ⟨entry, mem, same⟩ := memberDescriptor found.source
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
