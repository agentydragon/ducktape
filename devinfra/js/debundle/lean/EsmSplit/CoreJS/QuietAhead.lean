import EsmSplit.CoreJS.ReadyInitializer

/-! Statements that cannot throw from any state, so running one ahead of the
units it follows in the source cannot suppress their effects. The operations
CLI checks this shape before it reorders an executable unit. -/

namespace CoreJS

variable {W : World}

theorem neverThrows_makeOpaque (code part : Nat) (cells : List (Option Addr)) (name : DisplayName)
    (length : Nat) (constructor : Bool) (proto : Addr) :
    NeverThrows (makeOpaque code part cells name length constructor proto : M W Val) := by
  unfold makeOpaque
  refine (neverThrows_alloc _).bind fun _ => NeverThrows.bind ?_ fun _ => neverThrows_pure _
  split
  · exact neverThrows_addPrototype _ _
  · exact neverThrows_pure _

/-- Lexical opaque closures initialize their bindings without reading them. -/
theorem neverThrows_initClosures (code : Nat) (cells : List (Option Addr)) (env : Env) :
    ∀ (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat),
      decls.all (·.2 != .var) = true →
        NeverThrows (initClosures code cells env decls fns part : M W Unit)
  | [], [], _, _ => by unfold initClosures; exact neverThrows_pure _
  | (x, kind) :: decls, (name, length, constructor) :: fns, part, h => by
    simp only [List.all_cons, Bool.and_eq_true, bne_iff_ne, ne_eq] at h
    unfold initClosures
    refine (neverThrows_makeOpaque _ _ _ _ _ _ _).bind fun v => NeverThrows.bind ?_ fun _ =>
      neverThrows_initClosures code cells env decls fns (part + 1) h.2
    have hk : (kind == .var) = false := by simpa using h.1
    simp only [hk, Bool.false_eq_true, ↓reduceIte]
    exact neverThrows_initVar _ _ _
  | [], _ :: _, _, _ | _ :: _, [], _, _ => by
    unfold initClosures
    intro s
    trivial

/-- An initialized, mutable binding: a `var` write to it succeeds. -/
def Writable (s : State W) (a : Addr) : Prop :=
  ∃ old, s.cellAt a = some { value := some old, mutable := true }

theorem setCell_writable {s t : State W} {a c : Addr} {v : Val} (h : Writable s a)
    (run : setCell c v s = .ok () t) : Writable t a := by
  obtain ⟨old, hc⟩ := h
  by_cases same : a = c
  · subst same
    exact ⟨v, setCell_self hc run⟩
  · cases run
    exact ⟨old, (cellAt_modify s c _ a same).trans hc⟩

theorem makeOpaque_cells {code part : Nat} {cells : List (Option Addr)} {name : DisplayName}
    {length : Nat} {constructor : Bool} {proto : Addr} {s t : State W} {v : Val}
    (run : makeOpaque code part cells name length constructor proto s = .ok v t) :
    ∀ a b, s.cellAt a = some b → t.cellAt a = some b := by
  unfold makeOpaque at run
  obtain ⟨obj, s1, h1, run⟩ := bind_ok run
  obtain ⟨_, s2, h2, run⟩ := bind_ok run
  cases run
  intro a b hb
  have k1 := (alloc_ok h1).2.cells a b hb
  split at h2
  · unfold addPrototype at h2
    obtain ⟨p, s3, h3, h4⟩ := bind_ok h2
    unfold initializeObj at h4
    split at h4 <;> cases h4 <;> exact (alloc_ok h3).2.cells a b k1
  · cases h2
    exact k1

/-- Opaque closures whose `var` bindings are writable do not throw. -/
theorem initClosures_noThrow (code : Nat) (cells : List (Option Addr)) (env : Env) :
    ∀ (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat)
      (s : State W),
      (∀ x, (x, DeclKind.var) ∈ decls → ∃ a, env.vars.lookup x = some a ∧ Writable s a) →
        (initClosures code cells env decls fns part s).NoThrow
  | [], [], _, _, _ => by unfold initClosures; trivial
  | (x, kind) :: decls, (name, length, constructor) :: fns, part, s, writable => by
    unfold initClosures
    refine noThrow_bind (neverThrows_makeOpaque _ _ _ _ _ _ _ s) fun v s1 h1 => ?_
    have writable1 : ∀ y, (y, DeclKind.var) ∈ (x, kind) :: decls →
        ∃ a, env.vars.lookup y = some a ∧ Writable s1 a := by
      intro y hy
      obtain ⟨a, hl, old, hc⟩ := writable y hy
      exact ⟨a, hl, old, makeOpaque_cells h1 a _ hc⟩
    have step : ((if kind == .var then writeVar env x v else initVar env x v : M W Unit) s1).NoThrow ∧
        ∀ s2, (if kind == .var then writeVar env x v else initVar env x v : M W Unit) s1 = .ok () s2 →
          ∀ a, Writable s1 a → Writable s2 a := by
      cases hk : kind == .var
      · simp only [Bool.false_eq_true, ↓reduceIte]
        refine ⟨neverThrows_initVar _ _ _ s1, fun s2 h2 a ha => ?_⟩
        unfold initVar at h2
        cases hl : env.vars.lookup x with
        | none => simp [hl, unknown] at h2
        | some c => simp only [hl] at h2; exact setCell_writable ha h2
      · simp only [↓reduceIte]
        have isVar : kind = .var := by simpa using hk
        subst isVar
        obtain ⟨a, hl, wa⟩ := writable1 x List.mem_cons_self
        refine ⟨writeVar_noThrow hl wa, fun s2 h2 b hb => ?_⟩
        obtain ⟨old, hc⟩ := wa
        unfold writeVar at h2
        simp only [hl, M.bind_apply, getState, hc] at h2
        exact setCell_writable hb h2
    refine noThrow_bind step.1 fun _ s2 h2 => ?_
    refine initClosures_noThrow code cells env decls fns (part + 1) s2 fun y hy => ?_
    obtain ⟨a, hl, wa⟩ := writable1 y (List.mem_cons_of_mem _ hy)
    exact ⟨a, hl, step.2 s2 h2 a wa⟩
  | [], _ :: _, _, _, _ | _ :: _, [], _, _, _ => by
    unfold initClosures
    trivial

/-- An inert statement, a lexical declaration of a ready initializer that
reads no binding, or an opaque statement that only makes lexical closures. -/
def Stmt.quietAhead : Stmt → Bool
  | .decl kind _ e => kind != .var && e.ready && e.allocOnly && e.readsNow.isEmpty
  | .opaque _ decls _ _ (.closures _) => decls.all (·.2 != .var)
  | st => st.inert

theorem quietAhead_noThrow {st : Stmt} (h : st.quietAhead = true) (n : Nat) (env : Env)
    (s : State W) : (execStmt n env st s).NoThrow := by
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    cases st <;> simp only [Stmt.quietAhead, Stmt.inert, Bool.false_eq_true] at h
    case decl kind x e =>
      simp only [Bool.and_eq_true, bne_iff_ne, ne_eq, List.isEmpty_iff] at h
      exact decl_noThrow h.1.1.1 h.1.1.2 h.1.2 (n + 1) env s (by simp [Initialized, h.2])
    case varDecl | funDecl => unfold execStmt; trivial
    case «opaque» code decls funs free action =>
      cases action with
      | world => simp at h
      | closures fns =>
        unfold execStmt
        exact noThrow_bind (neverThrows_initClosures _ _ _ _ _ _ h s) fun _ _ _ => noThrow_pure _ _

end CoreJS
