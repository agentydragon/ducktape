module

public import Operations.RecursiveSource
public import Operations.SourceAllocation
public import EsmSplit.CoreJS.MoveLocal

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceReadFrame

open CoreJS LiveClosureSource SourceAllocation

variable {W : World} {s t : State W} {n : Nat} {xs : List LinkedUnit}

/-- Only a declaration whose destination belongs to its own running region.
Reads may refer to other regions, including the reader's binding. -/
def independent (protectedRows : List Nat) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ x e =>
    decide (u.id + 1 ∉ protectedRows) && e.allocOnly &&
      (u.env.vars.lookup x).any (fun a => a.region == u.id + 1)
  | _ => false

/-- Source replay substitutes a dispatcher at root calls, which cannot
occur in this fragment. No assumption on the dispatcher's effects. -/
theorem step_local (call : Nat → Call W) (n : Nat) (env : Env) (kind : DeclKind)
    (x : Name) (e : Expr) (r : Nat) (only : e.allocOnly = true)
    (own : ∀ a, env.vars.lookup x = some a → a.region = r) :
    Local r (fun _ => True) (step call n env (.decl kind x e)) := by
  have eq : step call n env (.decl kind x e) = execStmt n env (.decl kind x e) := by
    cases n with
    | zero => rfl
    | succ m =>
      have same : rhs call m env e = evalExpr m env e := by
        cases m with
        | zero => rfl
        | succ k => cases e <;> first | rfl | cases only
      cases kind <;> first | rfl | simp only [step, same, execStmt]
  rw [eq]
  exact decl_local only n env kind x (fun _ _ _ _ => Or.inl trivial) own

structure Kept (rows : List Nat) (s t : State W) : Prop where
  cell : ∀ a : Addr, a.region ∈ rows → t.cellAt a = s.cellAt a
  obj : ∀ a : Addr, a.region ∈ rows → t.objAt a = s.objAt a
  display : t.display = s.display

variable {rows : List Nat}

theorem single (call : Nat → Call W) {id stmt env flow}
    (ok : independent rows (id, stmt, env))
    (ran : inRegion id (step call n env stmt) s = .ok flow t) : Kept rows s t := by
  cases stmt <;> simp only [independent, LinkedUnit.env, LinkedUnit.id,
    Bool.and_eq_true, decide_eq_true_eq] at ok <;> try contradiction
  case decl kind x e =>
    obtain ⟨⟨away, only⟩, dest⟩ := ok
    have own (a : Addr) (ha : env.vars.lookup x = some a) : a.region = id + 1 := by
      simpa [ha] using dest
    have frame := step_local call n env kind x e (id + 1) only own
    obtain ⟨u, exec, rfl⟩ := inRegion_ok_state ran
    obtain ⟨H, C, rfl, _⟩ := frame _ _ _ _ (Sees.refl rfl) exec
    have outside (a : Addr) (mem : a.region ∈ rows) : a.region ≠ id + 1 :=
      fun eq => away (eq ▸ mem)
    constructor
    · intro a mem
      exact (State.cellAt_put { s with region := id + 1 } (id + 1) H C a).trans
        (ite_eq_right (outside a mem))
    · intro a mem
      exact (State.objAt_put { s with region := id + 1 } (id + 1) H C a).trans
        (ite_eq_right (outside a mem))
    · rfl

/-- Every successful execution of the checked prefix preserves the selected
rows. The check inspects only linked syntax, scopes and region numbers. -/
theorem preserves (call : Nat → Call W) (ok : xs.all (independent rows))
    (ran : units call n xs s = .ok () t) : Kept rows s t := by
  induction xs generalizing s with
  | nil => cases ran; exact ⟨fun _ _ => rfl, fun _ _ => rfl, rfl⟩
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.all_cons, Bool.and_eq_true] at ok
    rw [units] at ran
    obtain ⟨flow, mid, head, tail⟩ := bind_ok ran
    have first := single call ok.1 head
    have rest := ih ok.2 tail
    exact ⟨fun a m => (rest.cell a m).trans (first.cell a m),
      fun a m => (rest.obj a m).trans (first.obj a m), rest.display.trans first.display⟩

/-- The exact code and environment live at the address stored in the
reader's binding. The captured parameter is a separate mutable cell. -/
structure ReaderAt (d : Shape) (env : Env) (binding addr param : Addr) (arg : Val)
    (s : State W) : Prop where
  bound : s.cellAt binding = some ⟨some (.obj addr), false⟩
  live : Live s addr env d.child
  capture : (captured env d.child).vars.lookup d.param = some param
  value : s.cellAt param = some ⟨some arg, true⟩

def footprint (binding addr param : Addr) : List Nat :=
  [binding.region, addr.region, param.region, functionToString.region]

variable {d : Shape} {env : Env} {binding addr param : Addr} {arg : Val}

theorem ReaderAt.carry (before : ReaderAt d env binding addr param arg s)
    (frame : Kept (footprint binding addr param) s t) :
    ReaderAt d env binding addr param arg t := by
  obtain ⟨o, found, plain, code⟩ := before.live
  exact ⟨(frame.cell binding (by simp [footprint])).trans before.bound,
    ⟨o, (frame.obj addr (by simp [footprint])).trans found, plain, code⟩, before.capture,
    (frame.cell param (by simp [footprint])).trans before.value⟩

/-- A zero-argument reader of a simple variable has no implicit frame
when the body mentions neither arguments nor new.target. -/
theorem ReaderAt.call (atRead : ReaderAt d env binding addr param arg s)
    (args : (freeStmts d.child.body).contains "arguments" = false)
    (target : (freeStmts d.child.body).contains newTargetName = false) (n : Nat) :
    Machine.call (n + 7) (.obj addr) .undef [] s = .ok arg s := by
  refine Live.call (display := d.inner) (x := d.param) (key := d.key)
    atRead.live ?_ atRead.capture atRead.value n
  change enterFunction d.child (captured env d.child) .undef [] .undef s = _
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, target,
    Bool.and_false, Bool.false_eq_true, ↓reduceIte, pure_bind]
  rfl

end EsmSplit.Approaches.Operations.SourceReadFrame

end
