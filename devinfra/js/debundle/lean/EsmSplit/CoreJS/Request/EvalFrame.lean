module

public import EsmSplit.CoreJS.OpaqueFrame
public import EsmSplit.CoreJS.Request.Frame
public import EsmSplit.CoreJS.Schedule

@[expose] public section

/-! Apply request frames to recursive conversations and scheduled units. -/

namespace CoreJS

variable {W : World}

/-- A successful crossed unit preserves the condition needed at the next swap. -/
theorem ReachFrame.runUnit_access {r R cells A Q n j env st}
    (hf : ReachFrame G r R cells A Q (execStmt n env st : M W Flow)) (hj : Runs G r (j + 1)) {s t : State W}
    {f : Flow} (hs : Access cells A s) (run : runUnit n env j st s = .ok f t) :
    Access cells A t := by
  obtain ⟨u, hu, rfl⟩ := runUnit_ok run
  have hp := hf.accessible _ (hs.withRegion _) hj
  rw [hu] at hp
  exact hp.2.withRegion 0

/-- Both orders have the same successful outcomes from states with the required capability envelope. -/
theorem ReachFrame.local_commuteOn {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} {R cells A Q}
    (hf : ReachFrame G (i + 1) R cells A Q (execStmt n e2 st2 : M W Flow)) (hij : i ≠ j)
    (hg : G (j + 1)) (hl : Local (i + 1) R (execStmt n e1 st1 : M W Flow)) :
    CommuteOn (Access cells A) (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) ∧
      CommuteOn (Access cells A) (runUnit n e2 j st2 : M W Flow) (runUnit n e1 i st1) := by
  have hj : Runs G (i + 1) (j + 1) := ⟨by omega, hg⟩
  have frame (s : State W) (hs : Access cells A s) :
    FramesAt (i + 1) R (execStmt n e2 st2) { s with region := j + 1 } :=
    hf.framesAt _ (hs.withRegion _) hj
  exact ⟨local_frame_units_commuteOn hl frame, frame_local_units_commuteOn hl frame⟩

/-- Move a local unit across a block with one closed heap envelope. Each crossed
unit may receive different binding cells, all of which must lie inside the envelope. -/
theorem runUnits_reachFrame_pivot (n i : Nat) (env : Env) (st : Stmt) (R : Addr → Prop)
    (A : HeapNode → Prop) (pre crossed suffix : List LinkedUnit) (s s' : State W)
    (localUnit : Local (i + 1) R (execStmt n env st : M W Flow))
    (hprefix : ∀ t, runUnits n pre s = .ok () t → Access [] A t)
    (framed :
      ∀ u ∈ crossed,
        i ≠ u.1 ∧ G (u.1 + 1) ∧
          ∃ cells,
            (∀ a, some a ∈ cells → A (.cell a)) ∧
              ReachFrame G (i + 1) R cells A (fun _ => True) (execStmt n u.2.2 u.2.1 : M W Flow)) :
    runUnits n (pre ++ [(i, st, env)] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [(i, st, env)] ++ suffix) s = .ok () s' := by
  apply runUnits_pivot n pre crossed suffix (i, st, env) (Access [] A) s s' hprefix
  · intro u hu t t' f ht run
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    have next :=
      hf.runUnit_access ⟨show u.1 + 1 ≠ i + 1 by omega, hg⟩ (s := t) (ht.withCells roots) run
    exact next.withCells (by simp)
  · intro u hu
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    obtain ⟨forward, backward⟩ := hf.local_commuteOn hij hg localUnit
    exact
      ⟨fun t ht => forward t (ht.withCells roots), fun t ht =>
        backward t (ht.withCells roots)⟩

private theorem reachFrame_talk (r R cells A) (told : Told) :
    ReachFrame G r R cells A (fun req => ∃ state, (W.talk told state).1 = req)
      (talk told : M W Request) := by
  apply ReachFrame.of_frames (frames_talk r R told)
  intro s hs hr
  exact ⟨⟨s.world.state, rfl⟩, hs.world _ hs.handed⟩

private theorem reachFrame_toldOf (r R cells A) (result : Except Val Told)
    (safe :
      match result with
      | .ok _ => True
      | .error v => SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (toldOf result : M W Told) := by
  cases result with
  | ok t => exact reachFrame_pure r R cells A t trivial
  | error v =>
    exact
      (reachFrame_toW r R cells A v safe).bind fun w _ =>
        reachFrame_pure r R cells A (Told.threw w) trivial

/-- A whole opaque conversation frames the protected region when the requests this world can issue
preserve the same closed envelope. Returned and thrown object handles resolve inside that envelope.
Exceptions from individual requests can be reported to the world and the conversation can continue. -/
theorem converse_reachFrame (r R cells A) (code n : Nat)
    (requests :
      ∀ k < n,
        ∀ req,
          (∃ msg state, (W.talk msg state).1 = req) →
            ReachFrame G r R cells A (fun _ => True)
              (perform (callFn k) (construct k) code cells req : M W Told))
    (told : Told) : ReachFrame G r R cells A (SafeVal A) (converse n code cells told : M W Val) := by
  induction n generalizing told with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) fun _ _ _ => trivial
  | succ n ih =>
    unfold converse
    apply (reachFrame_talk r R cells A told).bind
    intro req ⟨state, issued⟩
    cases req with
    | done v => exact reachFrame_fromW r R cells A v
    | throw v =>
      exact
        (reachFrame_fromW r R cells A v).bind fun value safe =>
          ReachFrame.of_frames (frames_throwVal r R value) fun _ hs _ => ⟨safe, hs⟩
    | unknown why => exact ReachFrame.of_frames (frames_worldUnknown r R why) fun _ hs _ => hs
    | _ =>
      apply ReachFrame.request (requests n (by omega) _ ⟨told, state, issued⟩)
      intro result safe
      exact
        (reachFrame_toldOf r R cells A result (by cases result <;> exact safe)).bind fun next _ =>
          ih (fun k hk req possible => requests k (by omega) req possible) next

/-- Execute a world-backed statement, including publishing its receiver and handing the conversation
its actual declaration and capture cells. -/
theorem opaque_world_reachFrame (r R A) (n : Nat) (env : Env) (code : Nat)
    (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name)
    (receiver : SafeVal A env.this)
    (requests :
      ∀ k < n,
        ∀ req,
          (∃ msg state, (W.talk msg state).1 = req) →
            ReachFrame G r R (opaqueCells env decls funs free) A (fun _ => True)
              (perform (callFn k) (construct k) code (opaqueCells env decls funs free) req :
                M W Told)) :
    ReachFrame G r R (opaqueCells env decls funs free) A (fun _ => True)
      (execStmt n env (.opaque code decls funs free .world) : M W Flow) := by
  cases n with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) fun _ _ _ => trivial
  | succ n =>
    unfold execStmt
    apply (reachFrame_toW r R _ A env.this receiver).bind
    intro this _
    apply
      (converse_reachFrame r R _ A code n (fun k hk req hp => requests k (by omega) req hp)
          (.run code 0 (.prim .undef) this [] false)).bind
    exact fun _ _ => reachFrame_pure r R _ A Flow.normal trivial

end CoreJS

end
