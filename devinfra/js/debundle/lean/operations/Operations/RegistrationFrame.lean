module

public import EsmSplit.CoreJS.KeptPivot
public import EsmSplit.CoreJS.MoveLocal
public import EsmSplit.CoreJS.PrivateFrame
public import EsmSplit.CoreJS.Schedule

@[expose] public section

namespace EsmSplit.Approaches.Operations.RegistrationFrame

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

/-- A registration that exits early can strand the private write. In
particular the throw carries exactly the original error and all effects,
including callback writes, except for this single cell. -/
def Matched (a : Addr) (v : Val) (early late : Res w Unit) : Prop :=
  early = late ∨ (∀ t, late ≠ .ok () t) ∧ early = PrivateFrame.replay a v late

theorem Matched.normal {a v} {early late : Res w Unit} (h : Matched a v early late) (t : State w) :
    early = .ok () t ↔ late = .ok () t := by
  rcases h with same | ⟨no, replay⟩
  · rw [same]
  · rw [replay]
    cases late <;> simp_all [PrivateFrame.replay]

private theorem reset {s t : State w} {us : List LinkedUnit} {n}
    (root : s.region = 0) (h : runUnits n us s = .ok () t) : t.region = 0 := by
  induction us generalizing s with
  | nil => cases h; exact root
  | cons u us ih =>
    obtain ⟨i, st, env⟩ := u
    obtain ⟨_, _, step, rest⟩ := bind_ok h
    apply ih _ rest
    simpa using congrArg State.region (runUnit_region_zero step)

private theorem literal {env : Env} {x : Name} {a : Addr} (link : env.vars.lookup x = some a)
    (b : Bool) (id n : Nat) (s : State w) (root : s.region = 0) :
    runUnits (n + 2) [(id, .decl .const x (.bool b), env)] s = .ok () (s.assign a (.bool b)) := by
  have val : evalExpr (W := w) (n+1) env (.bool b) = pure (.bool b) := rfl
  simp only [runUnits, runUnit, CoreJS.inRegion, execStmt, val, pure_bind, initVar, link]
  cases s
  simp only at root
  subst_vars
  rfl

/-- The call may reenter and write arbitrary reachable cells. The suffix
can even read the new literal: it starts in exactly the same state. -/
theorem cross {a : Addr} {env : Env} {x : Name} {roots : List (Option Addr)}
    {s : State w} {pre : List LinkedUnit} {call : LinkedUnit}
    (link : env.vars.lookup x = some a) (nz : a.region ≠ 0)
    (root : s.region = 0) (access : Access roots (PrivateFrame.Visible a.region) s)
    (prefixSafe : pre.all (PrivateFrame.permits a.region))
    (safe : PrivateFrame.permits a.region call)
    (id : Nat) (b : Bool) (tail : List LinkedUnit) (n : Nat) :
    let literal : LinkedUnit := (id, .decl .const x (.bool b), env)
    Matched a (.bool b)
      (runUnits (n+2) (pre ++ [literal] ++ [call] ++ tail) s)
      (runUnits (n+2) (pre ++ [call] ++ [literal] ++ tail) s) := by
  dsimp only
  have visible := (PrivateFrame.suffix nz access pre prefixSafe (.bool b) (n+2)).2.1
  simp only [List.append_assoc, runUnits_append, M.bind_apply]
  cases hp : runUnits (n+2) pre s with
  | ok u t =>
    have root' := reset root hp
    rw [hp] at visible
    have replay := (PrivateFrame.suffix nz visible.2 [call] (by simpa using safe) (.bool b) (n+2)).1
    dsimp only
    rw [literal link b id n t root']
    dsimp only
    rw [replay]
    cases hr : runUnits (n+2) [call] t with
    | ok u r =>
      dsimp only [PrivateFrame.replay]
      rw [literal link b id n r (reset root' hr)]
      exact Or.inl rfl
    | throw | unknown => exact Or.inr ⟨by intro t; simp [M.bind_apply], rfl⟩
    | fuel | violated => exact Or.inl rfl
  | throw | unknown | fuel | violated => exact Or.inl rfl

end EsmSplit.Approaches.Operations.RegistrationFrame

end
