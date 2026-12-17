module

public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.Request.Allocation
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

/-! Frame opaque closure allocation and entering opaque module statements. -/

namespace CoreJS

variable {W : World}

private theorem reachFrame_makeOpaque {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (code part : Nat) (captures : List (Option Addr))
    (roots : ∀ a, some a ∈ captures → A (.cell a)) (name : DisplayName) (length : Nat)
    (constructor : Bool) :
    ReachFrame G r R cells A (SafeVal A)
      (makeOpaque code part captures name length constructor : M W Val) := by
  unfold makeOpaque
  apply (reachFrame_alloc _ ?_ objects).bind
  · intro a ha
    have prototypeFrame :
      ReachFrame G r R cells A (fun _ => True)
        (if constructor then addPrototype a else pure () : M W Unit) := by
      cases constructor
      · exact reachFrame_pure r R cells A () trivial
      · exact
          reachFrame_addPrototype (kind := .normal) away objectRoot
            (fun o hs => reachFrame_alloc o hs objects) a ha
    exact prototypeFrame.bind fun _ _ => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  · intro n hn
    cases name <;> simp [Obj.nodes, DisplayName.property, Property.nodes, Code.nodes, Val.nodes] at hn
    all_goals
      rcases hn with rfl | member
      · exact functionRoot
      · obtain ⟨a, ha, b, eq, rfl⟩ := member
        exact roots b (eq ▸ ha)

private theorem reachFrame_initClosures {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (code : Nat) (captures : List (Option Addr))
    (roots : ∀ a, some a ∈ captures → A (.cell a)) (env : Env) (safe : Env.Safe A env)
    (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat) :
    ReachFrame G r R cells A (fun _ => True)
      (initClosures code captures env decls fns part : M W Unit) := by
  induction decls generalizing fns part with
  | nil =>
    cases fns
    · exact reachFrame_pure r R cells A () trivial
    · exact reachFrame_unknown r R cells A _ _
  | cons decl rest ih =>
    cases fns with
    | nil => exact reachFrame_unknown r R cells A _ _
    | cons f restFns =>
      obtain ⟨x, kind⟩ := decl
      obtain ⟨name, length, ctor⟩ := f
      simp only [initClosures]
      apply
        (reachFrame_makeOpaque away objects objectRoot functionRoot code part captures roots (.fixed name)
            length ctor).bind
      intro v hv
      have write :
        ReachFrame G r R cells A (fun _ => True)
          (if kind == .var then writeVar env x v else initVar env x v : M W Unit) := by
        split
        · exact reachFrame_writeVar away env x v safe hv
        · exact reachFrame_initVar away env x v safe hv
      exact write.bind fun _ _ => ih restFns (part + 1)

private theorem opaqueCells_nodes {A : HeapNode → Prop} {env : Env}
    (safe : Env.Safe A env) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) : ∀ a, some a ∈ opaqueCells env decls funs free → A (.cell a) := by
  intro a ha
  obtain ⟨name, _, h⟩ := List.mem_map.mp ha
  exact safe.lookup h

/-- A world request and closure initialization both finish with the caller's
normal result. All captured cells must belong to the same heap envelope. -/
theorem opaque_reachFrame {r R cells A} {α : Type} {P : α → Prop}
    {respond : Nat → List (Option Addr) → Told → M W Val} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (conversation : ConversationFramed G r R A respond)
    (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (action : OpaqueRun) (safe : Env.Safe A env)
    (done : α) (normal : P done) :
    ReachFrame G r R cells A P (match action with
      | .world => do
        let _ ← respond code (opaqueCells env decls funs free)
          (.run code 0 (.prim .undef) (← toW env.this) [] false)
        pure done
      | .closures fns => do
        initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
        pure done) := by
  have roots := opaqueCells_nodes safe decls funs free
  have finish := reachFrame_pure (W := W) (G := G) r R cells A done normal
  cases action with
  | world =>
    apply (reachFrame_toW r R cells A env.this safe.this).bind
    intro this _
    apply
      ((conversation code _ (.run code 0 (.prim .undef) this [] false) roots).withCells roots).bind
    intro _ _
    exact finish
  | closures fns =>
    exact
      (reachFrame_initClosures away objects objectRoot functionRoot code _ roots env safe decls fns
            (funs.length + 1)).bind
        fun _ _ => finish

end CoreJS

end
