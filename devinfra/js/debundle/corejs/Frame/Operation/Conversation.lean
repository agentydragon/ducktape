module

public import CoreJS.Frame.Operation.BindingRequest

@[expose] public section

namespace CoreJS

variable {W : World}

private theorem reachFrame_talk (r R cells A) (told : Told) :
    ReachFrame G r R cells A (fun req => ∃ state, (W.talk told state).1 = req)
      (talk told : M W Request) := by
  apply ReachFrame.of_frames (frames_talk r R told)
  · exact fun _ _ _ roots => ⟨roots.queued,roots.errors⟩
  intro s hs hr
  exact ⟨⟨s.world.state, rfl⟩, hs.world _ hs.handed⟩

theorem reachFrame_toldOf (r R cells A) (result : Except Val Told)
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

/-- A terminal world throw leaves the conversation, while a request
exception is published and sent back to the next round. The request
premise only covers replies that this message can actually elicit. -/
theorem conversationStep_reachFrame {r R cells A} (issue : Request → M W Told)
    (next : Told → M W Val) (told : Told)
    (requests : ∀ req, (∃ state, (W.talk told state).1 = req) →
      ReachFrame G r R cells A (fun _ => True) (issue req))
    (resume : ∀ msg, ReachFrame G r R cells A (SafeVal A) (next msg)) :
    ReachFrame G r R cells A (SafeVal A)
      (conversationStep (fun run => run) attempt issue next told) := by
  unfold conversationStep
  apply (reachFrame_talk r R cells A told).bind
  intro req ⟨state, issued⟩
  cases req with
  | done v => exact reachFrame_fromW r R cells A v
  | throw v =>
    exact
      (reachFrame_fromW r R cells A v).bind fun value safe =>
        ReachFrame.of_frames (frames_throwVal r R value) (fun _ _ _ roots => roots) fun _ hs _ => ⟨safe, hs⟩
  | unknown why => exact ReachFrame.of_frames (frames_worldUnknown r R why) (fun _ _ _ roots => ⟨roots.queued,roots.errors⟩) fun _ hs _ => hs
  | _ =>
    apply ReachFrame.request (requests _ ⟨state, issued⟩)
    intro result safe
    exact
      (reachFrame_toldOf r R cells A result (by cases result <;> exact safe)).bind fun next _ =>
        resume next

end CoreJS

end
