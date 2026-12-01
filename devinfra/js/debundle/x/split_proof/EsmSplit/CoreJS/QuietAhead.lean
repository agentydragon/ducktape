import EsmSplit.CoreJS.ReadyInitializer

/-! Statements that cannot throw from any state, so running one ahead of the
units it follows in the source cannot suppress their effects. The operations
CLI checks this shape before it reorders an executable unit. -/

namespace CoreJS

variable {W : World}

theorem neverThrows_makeOpaque (code part : Nat) (cells : List (Option Addr)) (name : String)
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
