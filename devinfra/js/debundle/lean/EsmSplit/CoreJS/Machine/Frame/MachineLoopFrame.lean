module

public import EsmSplit.CoreJS.Machine.Frame.MachineUnwindFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {inner : List (Option Addr)} {A : HeapNode → Prop}

/-- The loop and completion cases of the single-frame resume rule. -/
def LoopFrame : Frame → Prop
  | .loopInit .. | .loopTest .. | .loopBody .. | .loopPostTest .. | .loopUpdate ..
  | .forOfSource .. | .forOfBound .. | .forOfTurn .. | .breakScope
  | .labelScope .. | .labelContinue .. | .throwStmt | .catch .. | .finally ..
  | .afterFinally .. | .stmtsRest .. => True
  | _ => False

private theorem advance_frame (away : Away r R A)
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
    (ok : Env.Safe A env) :
    ReachFrame G r R inner A (ConfigSafe A)
      (loopAdvance (W := W) env fresh test update body postTest) := by
  apply (reachFrame_copyBindings away cell env fresh ok).bind
  intro next safe
  exact pureNext_frame safe (savedRoots_cons.mpr ⟨safe, savedRoots_nil⟩)

/-- Normal completion and local continue keep the cursor live; jumps
close it. Use the exact turn result to retain returned object roots. -/
private theorem turn_frame {h : Hooks W} {out : Ret} (away : Away r R A)
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (calls : CallFramed G r R inner A h.call)
    (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
    (cursor : IteratorCursor) (safe : ResultSafe A out)
    (roots : ∀ n ∈ CoreJS.Frame.nodes (.forOfTurn env kind pattern body cursor), A n) :
    ReachFrame G r R inner A (ConfigSafe A)
      (resume h out (.forOfTurn env kind pattern body cursor)) := by
  simp only [CoreJS.Frame.nodes, List.forall_mem_append] at roots
  have it := cursorSafe_of_nodes cursor roots.2
  cases out <;> try exact reachFrame_unknown r R inner A _ _
  case flow f =>
    apply weakenFrame (resumeForOfTurn_reachFrame away h calls (intrinsic _) (intrinsic _) intrinsic
      (intrinsic _) env kind pattern body cursor it f)
    rintro _ rfl
    cases f <;> first
      | exact ⟨⟨roots.1, it⟩, savedRoots_nil⟩
      | exact ⟨FlowSafe.normal A, savedRoots_nil⟩
      | exact ⟨safe, savedRoots_nil⟩

/-- A loop or completion frame can be resumed with any safe result.
The projections also account for stops on mismatched result kinds. -/
theorem resumeLoop_frame {h : Hooks W} {out : Ret} {f : Frame} (away : Away r R A)
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (calls : CallFramed G r R inner A h.call)
    (safe : ResultSafe A out) (roots : ∀ n ∈ CoreJS.Frame.nodes f, A n) (which : LoopFrame f) :
    ReachFrame G r R inner A (ConfigSafe A) (resume h out f) := by
  have testValue (v : Val) : ReachFrame G r R inner A (fun _ => True)
      (lift (toBoolean v W.hostObject) : M W Bool) :=
    reachFrame_lift _ fun _ _ => trivial
  cases f <;> simp only [LoopFrame] at which <;> try contradiction
  case forOfTurn => exact turn_frame away intrinsic calls _ _ _ _ _ safe roots
  all_goals simp only [resume]
  case forOfBound => exact safe.unit_frame.bind fun _ _ => pureNext_frame roots savedRoots_nil
  case throwStmt => exact safe.val_frame.bind fun v hv => reachFrame_errorValue v hv
  case forOfSource =>
    apply safe.val_frame.bind
    intro v hv
    apply (getIterator_reachFrame away h.call calls (intrinsic _) (intrinsic _) intrinsic (intrinsic _) v hv).bind
    intro it hi
    exact pureNext_frame ⟨roots, hi⟩ savedRoots_nil
  case loopUpdate => exact safe.val_frame.bind fun _ _ => pureNext_frame roots savedRoots_nil
  case loopInit =>
    apply safe.flow_frame.bind
    intro _ _
    apply (reachFrame_copyBindings away cell _ _ roots).bind
    intro _ he
    exact pureNext_frame he savedRoots_nil
  case loopTest | loopPostTest =>
    apply safe.val_frame.bind
    intro v _
    apply (testValue v).bind
    intro b _
    split
    · first
      | exact advance_frame away cell _ _ _ _ _ _ roots
      | exact pureNext_frame roots (savedRoots_cons.mpr ⟨roots, savedRoots_nil⟩)
    · exact pureNext_frame (FlowSafe.normal A) savedRoots_nil
  all_goals
    apply safe.flow_frame.bind
    intro jump ok
  case «catch» => exact pureNext_frame ok savedRoots_nil
  case «finally» =>
    exact pureNext_frame roots ((afterFinally_roots (.ok jump) []).mpr ⟨ok, savedRoots_nil⟩)
  case afterFinally body =>
    have saved := ((afterFinally_roots body []).mp (savedRoots_cons.mpr ⟨roots, savedRoots_nil⟩)).1
    cases jump <;> try exact pureNext_frame ok savedRoots_nil
    cases body with
    | ok => exact pureNext_frame saved savedRoots_nil
    | error v => exact reachFrame_errorValue v saved
  case loopBody =>
    cases jump <;> dsimp only <;> first
      | exact pureNext_frame ok savedRoots_nil
      | exact pureNext_frame (FlowSafe.normal A) savedRoots_nil
      | (split
         · exact pureNext_frame roots (savedRoots_cons.mpr ⟨roots, savedRoots_nil⟩)
         · exact advance_frame away cell _ _ _ _ _ _ roots)
  all_goals
    cases jump <;> dsimp only <;> first
      | exact pureNext_frame ok savedRoots_nil
      | exact pureNext_frame roots savedRoots_nil
      | exact pureNext_frame (FlowSafe.normal A) savedRoots_nil
      | exact pureNext_frame (by simp [ControlSafe, ResultSafe, FlowSafe]; split <;> simp) savedRoots_nil

end CoreJS.Machine

end
