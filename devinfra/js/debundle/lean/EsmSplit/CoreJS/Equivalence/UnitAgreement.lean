module

public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

/-! Structural agreement of linked schedules. Each free name resolves to the
same cell (or is absent in both scopes), even when other bindings differ.
Execution laws for these environments live in Scope and Schedule. -/

namespace CoreJS

variable {α β : Type}

theorem filterMap_congr {f g : α → Option β} :
    ∀ (l : List α), (∀ a ∈ l, f a = g a) → l.filterMap f = l.filterMap g
  | [], _ => rfl
  | a :: l, h => by
    rw [List.filterMap_cons, List.filterMap_cons, h a (List.mem_cons_self ..),
      filterMap_congr l fun b hb => h b (List.mem_cons_of_mem _ hb)]

/-! ## Scopes that agree on some names -/

/-- The environments share a receiver and home object and resolve each name of `N` to the same binding. -/
structure Agree (N : List Name) (env env' : Env) : Prop where
  this : env.this = env'.this
  home : env.home = env'.home
  vars : ∀ x ∈ N, env.vars.lookup x = env'.vars.lookup x

theorem Agree.refl (N : List Name) (env : Env) : Agree N env env :=
  ⟨rfl, rfl, fun _ _ => rfl⟩

theorem Agree.mono {N N' : List Name} {env env' : Env} (h : Agree N env env')
    (sub : ∀ x ∈ N', x ∈ N) : Agree N' env env' :=
  ⟨h.this, h.home, fun x hx => h.vars x (sub x hx)⟩

/-- A new innermost frame, the same in both scopes: they then also agree on the names of the frame. -/
theorem Agree.push {N N' : List Name} {env env' : Env} (h : Agree N env env')
    (frame : List (Name × Addr)) (sub : ∀ x ∈ N', x ∈ N ∨ x ∈ frame.map (·.1)) :
    Agree N' { env with vars := frame ++ env.vars } { env' with vars := frame ++ env'.vars } := by
  refine ⟨h.this, h.home, fun x hx => ?_⟩
  simp only [List.lookup_append]
  cases hf : frame.lookup x with
  | some a => rfl
  | none =>
    rcases sub x hx with hN | hframe
    · simp [h.vars x hN]
    · obtain ⟨p, hp, rfl⟩ := List.mem_map.1 hframe
      have := List.lookup_eq_none_iff.1 hf p hp
      simp at this

theorem Agree.withThis {N : List Name} {env env' : Env} (h : Agree N env env') (v : Val) :
    Agree N { env with this := v } { env' with this := v } :=
  ⟨rfl, h.home, h.vars⟩

theorem Agree.withHome {N : List Name} {env env' : Env} (h : Agree N env env')
    (home : Option Addr) : Agree N { env with home } { env' with home } :=
  ⟨h.this, rfl, h.vars⟩

theorem capture_agree {N : List Name} {env env' : Env} (h : Agree N env env') :
    env.capture N = env'.capture N := by
  unfold Env.capture
  rw [h.this, h.home, filterMap_congr _ fun x hx => by rw [h.vars x (List.mem_eraseDups.1 hx)]]

theorem lookup_filterMap (f : Name → Option Addr) (x : Name) :
    ∀ (l : List Name),
      (l.filterMap fun y => (f y).map (y, ·)).lookup x = if x ∈ l then f x else none
  | [] => rfl
  | y :: l => by
    have ih := lookup_filterMap f x l
    by_cases hxy : x = y
    · subst hxy
      cases hf : f x with
      | none =>
        simp only [List.filterMap_cons, hf, Option.map_none, List.mem_cons, true_or, ite_true]
        rw [ih]
        split <;> simp [hf]
      | some a => simp [hf]
    · have hne : (x == y) = false := by simpa using hxy
      cases hf : f y with
      | none => simp [hf, ih, hxy]
      | some a => simp [hf, List.lookup_cons, hne, ih, hxy]

theorem Agree.capture (env : Env) (N : List Name) : Agree N (env.capture N) env := by
  refine ⟨rfl, rfl, fun x hx => ?_⟩
  simp only [Env.capture, lookup_filterMap, List.mem_eraseDups, hx, ite_true]

/-- The same statement under the same identity, in two scopes that agree on the names it mentions. -/
def SameUnit (u u' : LinkedUnit) : Prop :=
  u.id = u'.id ∧ u.stmt = u'.stmt ∧ Agree u.stmt.free u.env u'.env

/-- Two lists of statements with their scopes that are the same place by place. -/
inductive SameUnits : List LinkedUnit → List LinkedUnit → Prop
  | nil : SameUnits [] []
  |
  cons {u u' : LinkedUnit} {us us' : List LinkedUnit} :
    SameUnit u u' → SameUnits us us' → SameUnits (u :: us) (u' :: us')

theorem sameUnit_ids {us us' : List LinkedUnit} (h : SameUnits us us') :
    us.map (·.1) = us'.map (·.1) := by
  induction h with
  | nil => rfl
  | cons hu _ ih => simp [hu.1, ih]

namespace LinkedBehavior

/-- Keep the unit identity, complete statement, receiver and bindings the statement uses. -/
def captureUnits (us : List LinkedUnit) : List LinkedUnit :=
  us.map fun (id, stmt, env) => (id, stmt, env.capture stmt.free)

end LinkedBehavior

namespace OrderedRegion

open LinkedBehavior

/-- Matching unit identities, statements and bindings imply identical captured
schedules. This includes the receiver and home object as well as free cells. -/
theorem sameUnits_capture {left right : List LinkedUnit} (same : SameUnits left right) :
    captureUnits left = captureUnits right := by
  induction same with
  | nil => rfl
  | @cons u v us vs hu _ ih =>
    obtain ⟨id, stmt, env⟩ := u
    obtain ⟨id', stmt', env'⟩ := v
    obtain ⟨ids, stmts, bindings⟩ := hu
    dsimp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at ids stmts bindings
    subst id'
    subst stmt'
    simp only [captureUnits, List.map_cons] at ih ⊢
    rw [capture_agree bindings, ih]

end OrderedRegion

end CoreJS

end
