module

public import Operations.RecursiveSource
public import EsmSplit.CoreJS.HoistedFunctionLink

public section

namespace EsmSplit.Approaches.Operations.SourceReplayWorld

open CoreJS CoreJS.LinkedBehavior ModuleFiles LiveClosureSource

variable {W : World} (call : Nat → Call W)

/-- Open only the final dispatch. The receiver, key and arguments
still use the same free cells, including when their evaluation stops. -/
private theorem rhs_same (n : Nat) (e : Expr) {a b : Env} (h : Agree e.free a b) :
    rhs call n a e = rhs call n b e := by
  cases n with
  | zero => rfl
  | succ n =>
    have stock := (same (W := W) (n+1)).expr a b e h
    cases e <;> simp only [rhs, callSite] <;> try exact stock
    case call f args =>
      simp only [Expr.free] at h
      rw [(same n).expr a b f (h.mono fun _ mem => by simp [mem]),
          (same n).args a b args (h.mono fun _ mem => by simp [mem])]
    case callMethod o k args =>
      simp only [Expr.free] at h
      rw [(same n).expr a b o (h.mono fun _ mem => by simp [mem]),
          (same n).expr a b k (h.mono fun _ mem => by simp [mem]),
          (same n).args a b args (h.mono fun _ mem => by simp [mem])]

private theorem step_same (n : Nat) (s : CoreJS.Stmt) {a b : Env} (h : Agree s.free a b) :
    step call n a s = step call n b s := by
  unfold step
  split
  next n x e =>
    simp only [CoreJS.Stmt.free] at h
    rw [rhs_same call n e (h.mono fun _ mem => by simp [mem])]
    exact M.bind_congr rfl fun v => by rw [initVar_agree (h.vars x (by simp)) v]
  next => exact (same _).stmt _ _ _ h

private theorem units_same (n : Nat) {xs ys : List LinkedUnit} (h : SameUnits xs ys) :
    units call n xs = units call n ys := by
  induction h with
  | nil => rfl
  | @cons u v _ _ matchUnit _ ih =>
    obtain ⟨id, stmt, env⟩ := u
    obtain ⟨id', stmt', env'⟩ := v
    obtain ⟨ids, stmts, agree⟩ := matchUnit
    dsimp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at ids stmts agree
    subst id'
    subst stmt'
    rw [units, units, step_same call n stmt agree, ih]

private theorem active (n : Nat) (xs : List LinkedUnit) (s : State W) (root : s.region = 0) :
    units call (n+1) xs s = units call (n+1) (xs.filter fun u => !u.stmt.inert) s := by
  induction xs generalizing s with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    cases inert : stmt.inert with
    | true =>
      have idle : step call (n+1) env stmt = execStmt (n+1) env stmt := by
        unfold step
        split
        · cases inert
        · rfl
      have skip : inRegion id (step call (n+1) env stmt) s = .ok .normal s := by
        rw [idle]
        simp only [CoreJS.inRegion, M.bind_apply, modifyState, execStmt_inert inert, pure]
        cases s
        simp_all
        rfl
      simpa only [units, M.bind_apply, skip, List.filter_cons, LinkedUnit.stmt, inert,
        Bool.not_true, Bool.false_eq_true, ↓reduceIte] using ih s root
    | false =>
      simp only [List.filter_cons, LinkedUnit.stmt, inert, Bool.not_false, ↓reduceIte, units, M.bind_apply]
      cases h : inRegion id (step call (n+1) env stmt) s with
      | ok flow next =>
        obtain ⟨_, _, rfl⟩ := inRegion_ok_state h
        exact ih _ rfl
      | _ => rfl

/-- Dispatch can consult or change any part of the machine. Both sides
supply the same calls in the same state, including after abrupt effects. -/
theorem ordered {source candidate : Program}
    (links : HoistedFunctionLink.OrderedLinks source candidate) (d : Display) (fuel : Nat) :
    run call d fuel source = run call d fuel candidate := by
  obtain ⟨pair, ready, root, empty, schedule, _⟩ := links
  simp only [run, M.bind_apply, link_from_probe pair.before W d, link_from_probe pair.after W d]
  rw [← ready]
  cases fuel with
  | zero =>
    have zero (xs : List LinkedUnit) (s : State W) : units call 0 xs s =
        if xs.isEmpty then .ok () s else .fuel := by
      cases xs <;> rfl
    rw [zero, zero, empty]
  | succ n =>
    rw [active call n (unitsOf pair.before.linked) _ root,
        active call n (unitsOf pair.after.linked) _ root, units_same call _ schedule]

/-- A structural certificate. The checked view binds the complete input
projection to the physical files; the links constrain the active schedule. -/
structure Certified (p : CallableReceiver.Plan) (tree : Readback) where
  view : View p tree
  candidate : Program
  decoded : (GraphRealization.decode p.input p.final tree >>=
    (LinkedInput.installTemplates · p.final.templates)) = .ok candidate
  links : HoistedFunctionLink.OrderedLinks p.initial.installed candidate

def check (p : CallableReceiver.Plan) (tree : Readback) : Except String (Certified p tree) := do
  let view ← LiveClosureSource.check p tree
  if tag : (p.final.layout.proof matches .ordered _) = true then
    match decoded : GraphRealization.decode p.input p.final tree >>=
        (LinkedInput.installTemplates · p.final.templates) with
    | .error why => throw why
    | .ok candidate =>
      have installed := Except.ok.inj (decoded.symm.trans view.gate.physical.installed)
      return ⟨view, candidate, decoded, by
        rw [installed]
        exact GraphState.applyAll_orderedLinks p.moved (by
          cases h : p.final.layout.proof <;> simp [h] at tag ⊢)⟩
  else throw "source replay requires ordered links"

/-- Both executions use the final display and the same authenticated view.
This covers refusal and exhaustion as well as normal startup. -/
theorem Certified.preserves {p : CallableReceiver.Plan} {tree : Readback} (c : Certified p tree) :
    InputSlices.required p p.final.startupDisplay = some c.view.input.entries ∧
    SameExports p.initial.installed c.candidate ∧
    ∀ (world : World) (fuel : Nat),
      let start := run (RecursiveSource.call (W := world) (some c.view)) p.final.startupDisplay fuel
      start p.initial.installed = start c.candidate :=
  ⟨c.view.gate.whole, c.links.sameExports, fun _ _ => ordered _ c.links _ _⟩

end EsmSplit.Approaches.Operations.SourceReplayWorld

end
