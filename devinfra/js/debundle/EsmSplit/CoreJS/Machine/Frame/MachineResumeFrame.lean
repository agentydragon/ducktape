module

import EsmSplit.CoreJS.Machine.Frame.MachineLoopFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineInvocationFrame
import EsmSplit.CoreJS.Machine.Frame.MachineFrameRules
import EsmSplit.CoreJS.ExpressionFrame
import EsmSplit.CoreJS.ObjectFrame
import EsmSplit.CoreJS.Request.Property

@[expose] public section

namespace CoreJS.Machine

/-- Close a root or saved-state goal from the context. Simplify only the goal: simplifying every hypothesis
of `resume_frame` for each side goal dominated this module's compile time. -/
local macro "solve_resume_side" : tactic =>
  `(tactic| first
    | assumption
    | solve | simp [ControlSafe, ResultSafe, SavedRoots, CoreJS.Frame.nodes, IteratorCursor.Safe, FlowSafe,
        List.forall_mem_append, List.forall_mem_cons, refNodes_safe, optionalCursorNodes_safe, cursorNodes_safe,
        flowNodes_safe, valuesNodes_safe, envNodes_safe, valNodes_safe, safeVal_obj, Env.Safe.this, *])

set_option maxHeartbeats 10000000 in
/-- Resuming any saved production frame preserves the protected heap and returns a safe successor.
The smaller fuel hypothesis supplies exactly the calls and evaluation hooks used by resume. -/
theorem resume_frame {W : World} {G r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (outside : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (k : Nat) (prev : MachineFramed W G r R A k)
    (roots : ∀ a, some a ∈ cells → A (.cell a))
    (out : Ret) (f : Frame) (safe : ResultSafe A out) (saved : ∀ node ∈ CoreJS.Frame.nodes f, A node) :
    ReachFrame G r R cells A (ConfigSafe A) (resume (hooks W k) out f) := by
  have calls := prev.calls cells roots
  have undef : SafeVal A .undef := by simp [SafeVal, Val.nodes]
  have number (x : Float) : SafeVal A (.num x) := by simp [SafeVal, Val.nodes]
  have err : NativeErrorsFramed W G r R cells A := nativeErrorsFramed (W := W) (cells := cells) objects intrinsic
  have mk (env : Env) (he : Env.Safe A env) (fn : Func) (name : DisplayName) :=
    reachFrame_makeFunc (W := W) (cells := cells) away outside
      (fun kind => by cases kind <;> exact intrinsic _)
      (fun f => by
        unfold Func.intrinsicProto
        repeat' split
        all_goals exact intrinsic _)
      (fun o ho => reachFrame_alloc o ho objects) env he fn name
  have method (env : Env) (he : Env.Safe A env) (target home : Addr) (ht : A (.obj target))
      (hh : A (.obj home)) (key : PropertyKey) (en : Bool) (kind : MethodKind) (f : Func) :=
    defineMethod_frame away env target home ht key en kind f
      (fun affix => reachFrame_makeClassMethod mk env he home hh key affix f)
  have static (env : Env) (he : Env.Safe A env) (c : Addr) (hc : A (.obj c)) (plan : List (Option PropertyKey × Expr)) :=
    reachFrame_staticInitializers away _ (fun e => hooksExpr_frame (prev.execute cells roots) {env with this := .obj c, home := some c} e
      (he.setThis (safeVal_obj.2 hc) |>.setHome _ (by simpa using hc))) c hc plan
  cases f <;> first
    | exact resumeLoop_frame away outside intrinsic calls safe saved (by trivial)
    | simp only [resume, give]
  case' memberKey env proto c member ms =>
    cases member <;> (try rename_i flag key fn; cases flag)
  case unaryOperand op =>
    apply safe.val_frame.bind
    intro v hv
    simpa only [bind_assoc] using
      (reachFrame_unop (W := W) (cells := cells) away op v hv).bind
        (Q := ConfigSafe A) (fun y hy => pureNext_frame (control := .ret (.val y)) (stack := []) hy savedRoots_nil)
  all_goals
    simp only [CoreJS.Frame.nodes, List.forall_mem_append, List.forall_mem_cons, refNodes_safe, optionalCursorNodes_safe,
      valuesNodes_safe, envNodes_safe, valNodes_safe] at saved
    -- Follow the binds in the production continuation. Each primitive supplies the roots
    -- used by the next bind or by the new control and stack.
    repeat' first
      | apply safe.val_frame.bind; intro v hv
      | apply safe.vals_frame.bind; intro vs hvs
      | apply safe.flow_frame.bind; intro flow hf
      | apply safe.safeRef_frame.bind; intro ref hr
      | apply safe.unit_frame.bind; intro _ _
      | apply safe.keys_frame.bind; intro keys _
      | apply (reachFrame_getProp away _ calls (intrinsic _) (intrinsic _) intrinsic _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_getSuperProp away _ calls _ (by solve_resume_side) _).bind; intro value hvalue
      | apply (reachFrame_getRef away err _ calls (intrinsic _) (intrinsic _) intrinsic _ (by solve_resume_side) _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_putRef away _ calls _ (by solve_resume_side) _ (by solve_resume_side) _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_applyBinary away calls _ _ _ (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_toKey r R cells A _).bind; intro value hvalue
      | apply (reachFrame_hasProp away (intrinsic _) _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_deleteProp away _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_prim away _ calls objects (intrinsic _) (intrinsic _) (intrinsic _) intrinsic _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (calls _ _ _ (by solve_resume_side) (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (prev.constructorFrame cells roots _ _ _ (by solve_resume_side) (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_createData away (by solve_resume_side) _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_copySpread away _ calls (by solve_resume_side) _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (method _ (by solve_resume_side) _ _ (by solve_resume_side) (by solve_resume_side) _ _ _ _).bind; intro value hvalue
      | apply (reachFrame_shortCircuits _ _).bind; intro value hvalue
      | apply (reachFrame_makeSuperRef away (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_alloc _ (literalArray_nodes (intrinsic _) _ (by solve_resume_side)) objects).bind; intro value hvalue
      | apply (iteratorValues_reachFrame away _ calls (intrinsic _) (intrinsic _) intrinsic (intrinsic _) _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_classParents away _ calls (intrinsic _) (intrinsic _) intrinsic (intrinsic _) _ (by solve_resume_side)).bind; intro value hvalue
      | apply (derivedClassStart_frame away objects _ (by solve_resume_side) _ _ _ (by solve_resume_side)).bind; intro value hvalue
      | apply (baseClassFinish_frame away _ _ (by solve_resume_side) _ _ _ _ _ (by solve_resume_side) _ (by solve_resume_side) _ (static _ (by solve_resume_side) _ (by solve_resume_side) _)).bind; intro value hvalue
      | apply (derivedClassFinish_frame away _ (by solve_resume_side) _ _ _ _ _ (by solve_resume_side) _ (by solve_resume_side) _ _ (static _ (by solve_resume_side) _ (by solve_resume_side) _)).bind; intro value hvalue
      | apply (reachFrame_writeVar away _ _ _ (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_initVar away _ _ _ (by solve_resume_side) (by solve_resume_side)).bind; intro value hvalue
      | apply (reachFrame_directProto away (by solve_resume_side) _ (by simp_all [SafeVal, Val.nodes])).bind; intro _ _
      | apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind; intro value hvalue
      | solve | machine_next_safe
      | solve | apply pureNext_frame <;> solve_resume_side
      | solve | apply reachFrame_errorValue <;> solve_resume_side
      | solve | exact reachFrame_unknown _ _ _ _ _ _
      | split

end CoreJS.Machine

end
