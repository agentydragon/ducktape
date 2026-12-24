module

public import Checker.Machine.Projection
import EsmSplit.CoreJS.Host.HostAdmission

public section

namespace Debundle.Checker.MachineIntrinsicBudget

open CoreJS MachineProjection

structure Capture (ps : List HostPromise) (s : State World.probe)
    (env : Env) (x : Name) (e : Expr) (kind : DeclKind := .var) where
  dest : Addr
  source : Intrinsic (HostPromise.intrinsics ps) s env e
  bound : env.vars.lookup x = some dest
  access : Access (s.cellAt dest) kind
  primitive : ∀ a, source.value ≠ .obj a

/-- Primitive expressions use direct descriptor reads only from the
effective promise list. No call is authorized by recognizing a property. -/
def capture? (ps : List HostPromise) (s : State World.probe) (env : Env)
    (x : Name) (e : Expr) (kind : DeclKind := .var) : Option (Capture ps s env x e kind) := do
  let ⟨dest, bound, access⟩ ← destination? s env x kind
  let source ← intrinsic? (HostPromise.intrinsics ps) s env e
  if primitive : (source.value matches .obj _) = false then
    return ⟨dest, source, bound, access, by
      intro a h
      rw [h] at primitive
      contradiction⟩
  else none

private theorem memberDescriptor {s : State World.probe} {env : Env} {entries : List StableIntrinsic} {base key : Expr}
    (source : Intrinsic entries s env (.get base key)) :
    ∃ d ∈ entries, Expr.get base key = d.readExpr := by
  obtain ⟨_, _, _, _, derivation⟩ := source
  cases derivation with
  | literal hit => cases hit
  | member p => exact (p.receiver rfl).elim fun _ bad => bad.elim
  | missing _ _ bad => exact bad.elim
  | direct mem _ => exact ⟨_, mem, rfl⟩

theorem noCapture_after_write (ps : List HostPromise) {written : List HostRef} {binding : String}
    (hit : HostRef.binding binding ∈ written)
    {s : State World.probe} {env : Env} {x : Name} {key : JSString} {kind : DeclKind}
    (found : Capture (HostPromise.withoutReads written ps).1 s env x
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
    (hit : HostRef.binding binding ∈ written) (s : State World.probe) (env : Env)
    (x : Name) (key : JSString) (kind : DeclKind) :
    capture? (HostPromise.withoutReads written ps).1 s env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind = none := by
  cases capture? (HostPromise.withoutReads written ps).1 s env x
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
    {s : State World.probe} {env : Env} {x : Name} {kind : DeclKind}
    (found : Capture (HostPromise.withoutReads written ps).1 s env x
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
    (s : State World.probe) (env : Env) (x : Name) (kind : DeclKind) :
    capture? (HostPromise.withoutReads written ps).1 s env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind = none := by
  cases capture? (HostPromise.withoutReads written ps).1 s env x
      (.get (.prim (.globalRef binding) []) (.str key)) kind with
  | none => rfl
  | some found => exact (noCapture_after_member_write ps hw receiver observed hit found).elim

end Debundle.Checker.MachineIntrinsicBudget

end
