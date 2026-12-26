module

public import CoreJS.Preserve.Evaluator
public import CoreJS.Machine.Basic

public section

/-!
# `Keeps` for the machine

`Keeps V (run n c) (run m c)` for `n ≤ m`, and the same for the calls, constructions and conversations the machine runs
on machines of their own.
-/

namespace CoreJS.Machine

variable {W : World} {V : Nat → Prop}

/-- The hooks of a step at two bounds. -/
structure Hooks.Keeps (V : Nat → Prop) (h h' : Hooks W) : Prop where
  call : h.call.Keeps V h'.call
  construct : Call.Keeps V h.construct h'.construct
  converse : ∀ code cells, Visible V cells → ∀ told,
    CoreJS.Keeps V (h.converse code cells told) (h'.converse code cells told)
  expr : ∀ env, Visible V env → ∀ e, CoreJS.Keeps V (h.expr env e) (h'.expr env e)
  fuel : h.fuel ≤ h'.fuel

keeps_rule mismatch
keeps_rule Ret.val?
keeps_rule Ret.vals?
keeps_rule Ret.ref?
keeps_rule Ret.unit?
keeps_rule Ret.flow?
keeps_rule Ret.keys?
keeps_rule guarded
keeps_rule give
keeps_rule loopAdvance
keeps_rule defineMethod

attribute [local grind =] regexpObject Next.over

@[grind ←] private theorem visible_opaqueCells {env : Env} {decls : List (Name × DeclKind)} {funs : List OpaqueHoist}
    {free : List Name} (h : Visible V env) : Visible V (opaqueCells env decls funs free) :=
  .map fun _ _ => h.vars.lookup

theorem enter.keeps {h h' : Hooks W} (zero : V 0) (hooks : h.Keeps V h') {c : Control} (hc : Visible V c) :
    Keeps V (enter h c) (enter h' c) := by
  obtain ⟨call, construct, converse, expr, fuel⟩ := hooks
  unfold enter
  keeps

theorem resume.keeps {h h' : Hooks W} (zero : V 0) (hooks : h.Keeps V h') {r : Ret} {f : Frame} (hr : Visible V r)
    (hf : Visible V f) : Keeps V (resume h r f) (resume h' r f) := by
  obtain ⟨call, construct, converse, expr, fuel⟩ := hooks
  unfold resume
  keeps

theorem unwind.keeps {h h' : Hooks W} (zero : V 0) (hooks : h.Keeps V h') {v : Val} {f : Frame} (hv : Visible V v)
    (hf : Visible V f) : Keeps V (unwind h v f) (unwind h' v f) := by
  obtain ⟨call, construct, converse, expr, fuel⟩ := hooks
  unfold unwind
  keeps

theorem step.keeps {h h' : Hooks W} (zero : V 0) (hooks : h.Keeps V h') {c : Config} (hc : Visible V c) :
    Keeps V (step h c) (step h' c) := by
  obtain ⟨c, k⟩ := c
  unfold step
  keeps

theorem continuation?.keeps {callee : Val} (hc : Visible V callee) :
    Keeps (W := W) V (continuation? callee) (continuation? callee) := by
  unfold continuation?
  split
  · rename_i a
    refine getState.keeps.bind fun s inv => ?_
    have code : Visible V ((s.objAt a).bind (·.code)) := .optionBind fun _ found => (inv.objs a (by simpa using hc) _ found).code
    split
    · rename_i found
      rw [found] at code
      exact .pure (by simpa using code)
    · keeps
  · keeps

theorem asyncActivation.keeps {call call' : Call W} {run run' : Config → M W Ret} {promise : Addr} {c : Config}
    (zero : V 0) (hc : Call.Keeps V call call') (hr : ∀ c, Visible V c → Keeps V (run c) (run' c))
    (hp : Visible V promise) (h : Visible V c) :
    Keeps V (asyncActivation call run promise c) (asyncActivation call' run' promise c) := by
  unfold asyncActivation
  keeps

keeps_rule suspendingLocalCall

theorem _root_.CoreJS.dispatchCallWithDeferred.keeps {localBody localBody' : Func → Env → Val → List Val → M W Val}
    {deferred deferred' : Func → Env → Val → List Val → String → M W Val}
    {opaqueBody opaqueBody' : Nat → List (Option Addr) → Told → M W Val} {callee this : Val} {args : List Val} (zero : V 0)
    (hl : ∀ f env this args, Visible V env → Visible V this → Visible V args →
      Keeps V (localBody f env this args) (localBody' f env this args))
    (hd : ∀ f env this args why, Keeps V (deferred f env this args why) (deferred' f env this args why))
    (ho : ∀ code cells told, Visible V cells →
      Keeps V (opaqueBody code cells told) (opaqueBody' code cells told))
    (hc : Visible V callee) (ht : Visible V this) (ha : Visible V args) :
    Keeps V (dispatchCallWithDeferred (fun run => run) localBody deferred opaqueBody callee this args)
      (dispatchCallWithDeferred (fun run => run) localBody' deferred' opaqueBody' callee this args) := by
  unfold dispatchCallWithDeferred
  keeps

keeps_rule dispatch

theorem stop?.keeps {c : Config} {m : M W Ret} (zero : V 0) (hc : Visible V c) (stops : c.stop? = some m) : Keeps V m m := by
  obtain ⟨c, k⟩ := c
  unfold Config.stop? at stops
  split at stops
  · rename_i finished
    cases stops
    unfold Config.finished? at finished
    split at finished <;> cases finished <;> keeps
  · split at stops
    · rename_i read rest paused
      cases stops
      unfold Config.pause? at paused
      split at paused <;> cases paused
      all_goals (try split) <;> keeps
    · cases stops

/-- The machine at two bounds. -/
private structure Bounds (W : World) (V : Nat → Prop) (n m : Nat) : Prop where
  call : Call.Keeps (W := W) V (call n) (call m)
  construct : Call.Keeps (W := W) V (construct n) (construct m)
  converse : ∀ code cells, Visible V cells → ∀ told,
    Keeps (W := W) V (converse n code cells told) (converse m code cells told)
  run : ∀ c, Visible V c → Keeps (W := W) V (run n c) (run m c)

private theorem Bounds.of_le (zero : V 0) {n m : Nat} (le : n ≤ m) : Bounds W V n m := by
  induction n generalizing m with
  | zero =>
    exact ⟨fun _ _ _ _ _ _ => outOfFuel.keeps, fun _ _ _ _ _ _ => outOfFuel.keeps, fun _ _ _ _ => outOfFuel.keeps,
      fun _ _ => outOfFuel.keeps⟩
  | succ n ih =>
    obtain ⟨m, rfl⟩ := Nat.exists_eq_add_of_lt le
    obtain ⟨hcall, hconstruct, hconverse, hrun⟩ := @ih (n + m) (by omega)
    constructor
    · intro f hf this ht args ha
      unfold Machine.call
      split
      all_goals (try cases ‹n + 1 = _›) <;> keeps
    · intro f hf this ht args ha
      unfold Machine.construct
      keeps
    · intro code cells hc told
      unfold Machine.converse
      keeps
    · intro c hc
      unfold Machine.run
      split
      · exact stop?.keeps zero hc ‹_›
      · refine (step.keeps zero ⟨hcall, hconstruct, hconverse, ?_, by simp⟩ hc).bind hrun
        intro env he e
        exact (hrun (.expr env e, []) (by simp [he])).bind fun _ seen => Ret.val?.keeps zero _ seen

variable {n m : Nat}

theorem call.keeps (zero : V 0) (le : n ≤ m) : Call.Keeps (W := W) V (call n) (call m) := (Bounds.of_le zero le).call
theorem construct.keeps (zero : V 0) (le : n ≤ m) : Call.Keeps (W := W) V (construct n) (construct m) :=
  (Bounds.of_le zero le).construct
theorem run.keeps {c : Config} (zero : V 0) (le : n ≤ m) (h : Visible V c) : Keeps (W := W) V (run n c) (run m c) :=
  (Bounds.of_le zero le).run c h

theorem execStmt.keeps {env : Env} {s : Stmt} (zero : V 0) (le : n ≤ m) (he : Visible V env) :
    Keeps (W := W) V (execStmt n env s) (execStmt m env s) :=
  (run.keeps zero le (by simp [he])).bind fun _ seen => Ret.flow?.keeps zero _ seen

end CoreJS.Machine

end
