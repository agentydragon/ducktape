module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.Request.Allocation

@[expose] public section

namespace CoreJS.AsyncPrefix

variable {W : World}

theorem allocate_fresh {prototype addr : Addr} {s t : State W}
    (step : allocate prototype s = .ok addr t) :
    s.objAt addr = none ∧ t.objAt addr = some (pendingObject prototype) ∧ Extends s t := by
  refine ⟨(alloc_ok step).1, ?_, (alloc_ok step).2⟩
  unfold allocate alloc at step
  split at step
  · rename_i _ found
    cases step
    simp only [objAt_push found, ite_true]
  · cases step

theorem allocate_reachFrame {r R cells A} (prototype : Addr) (root : A (.obj prototype))
    (outside : ∀ addr : Addr, Runs G r addr.region → A (.obj addr)) :
    ReachFrame G r R cells A (fun addr => A (.obj addr)) (allocate prototype : M W Addr) := by
  apply reachFrame_alloc _ _ outside
  intro node h
  simp [pendingObject, Obj.nodes, Obj.promise, PromiseSlot.nodes] at h
  subst node
  exact root

/-- Settlement only replaces the one internal slot and enqueues the reaction jobs. It keeps all other objects,
the bindings, the current allocation region, and the world and output of the body. -/
theorem settle_frame {s t : State W} {promise : Addr} {reject : Bool} {value v : Val}
    (done : settle promise reject value s = .ok v t) :
    v = .obj promise ∧
      (∀ a, a ≠ promise → t.objAt a = s.objAt a) ∧
      t.cells = s.cells ∧ t.region = s.region ∧ t.world = s.world ∧ t.out = s.out := by
  cases found : s.objAt promise with
  | none => simp [settle, getNonProxyObj, found, M.bind_apply] at done
  | some obj =>
    cases ordinary : obj.proxy with
    | some _ => simp [settle, getNonProxyObj, found, M.bind_apply, ordinary, unknown] at done
    | none =>
      cases slot : obj.promise with
      | none => simp [settle, getNonProxyObj, found, M.bind_apply, ordinary, slot, unknown] at done
      | some current =>
        cases current <;>
          simp [settle, settlePending, modifyObj, getNonProxyObj, found, M.bind_apply, ordinary, slot,
            unknown] at done
        rcases done with ⟨rfl, rfl⟩
        exact ⟨rfl, fun a ha => objAt_modify s promise _ a ha, rfl, rfl, rfl, rfl⟩

/-- The jobs inherit their capabilities and selected handlers from the
pending slot we actually read. Only the argument comes from the caller. -/
theorem settlePending_roots {s : State W} {cells A promise obj reactions value}
    (roots : CheckpointRoots A s) (access : Access cells A s) (hp : A (.obj promise))
    (found : s.objAt promise = some obj) (slot : obj.promise = some (.pending reactions))
    (safe : SafeVal A value) (reject : Bool) :
    (settlePending promise reactions reject value s).StateOutcome (CheckpointRoots A) := by
  let kind : ReactionType := if reject then .reject else .fulfill
  refine ⟨?_, roots.errors⟩
  intro job mem
  have member : job ∈ s.jobs ∨ job ∈ reactions.map (·.job kind value) := by
    change job ∈ s.jobs ++ (reactions.map (·.job kind value)).toArray at mem
    simpa using mem
  rcases member with old | added
  · exact roots.queued job old
  obtain ⟨reaction, saved, rfl⟩ := List.mem_map.mp added
  intro node edge
  simp only [PromiseReaction.job, Job.nodes, List.mem_append] at edge
  rcases edge with retained | argument
  · refine access.closed _ _ hp (.obj found (Obj.promise_nodes slot ?_))
    refine List.mem_flatMap.mpr ⟨reaction, saved, ?_⟩
    simp only [PromiseReaction.nodes, List.mem_append]
    cases reject
    · exact Or.inl retained
    · exact Or.imp Or.inl id retained
  · exact safe node argument

/-- Failed reads and nonpending slots leave the checkpoint alone. -/
theorem settle_roots {s : State W} {cells A promise value}
    (roots : CheckpointRoots A s) (access : Access cells A s) (hp : A (.obj promise))
    (safe : SafeVal A value) (reject : Bool) :
    (settle promise reject value s).StateOutcome (CheckpointRoots A) := by
  cases found : s.objAt promise with
  | none => simp [settle, getNonProxyObj, found, M.bind_apply, Res.StateOutcome, roots]
  | some obj =>
    cases ordinary : obj.proxy with
    | some _ => simp [settle, getNonProxyObj, found, ordinary, M.bind_apply, unknown, Res.StateOutcome, roots]
    | none =>
      simp only [settle, getNonProxyObj, found, ordinary, M.bind_apply, Option.isSome_none, Bool.false_eq_true,
        ↓reduceIte]
      cases slot : obj.promise with
      | none => exact roots
      | some current =>
        cases current with
        | pending reactions => exact settlePending_roots roots access hp found slot safe reject
        | fulfilled | rejected => exact roots

/-- A rejection reason can itself be an object; the promise's internal edge
keeps that object in the same reachability envelope as the caller. -/
theorem settlement_edges {A : HeapNode → Prop} {obj : Obj} {value : Val} (safe : SafeVal A value)
    (reject : Bool) :
    ∀ node ∈ (obj.mapPromise fun _ => if reject then .rejected value else .fulfilled value).nodes,
      node ∈ obj.nodes ∨ A node := by
  intro node h
  rcases Obj.mapPromise_nodes h with old | ⟨_, _, payload⟩
  · exact Or.inl old
  · cases reject <;> exact Or.inr (safe _ (by simpa [PromiseSlot.nodes] using payload))

/-- Settling a pending promise keeps the caller's envelope: the result is safe, and the reactions become jobs. -/
theorem settlePending_reachFrame {r R cells A} (away : Away r R A) {promise : Addr} (hp : A (.obj promise))
    (reactions : List PromiseReaction) (reject : Bool) {value : Val} (safe : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (settlePending promise reactions reject value : M W Unit) :=
  (reachFrame_modifyObj away promise hp _ (fun o => settlement_edges (obj := o) safe reject)
    (fun _ o => by simp [Obj.propertySnapshot]) (fun _ o => by simp)).bind fun _ _ => reachFrame_enqueueJobs _

theorem settle_reachFrame {r R cells A} (away : Away r R A) {promise : Addr}
    (hp : A (.obj promise)) {value : Val} (safe : SafeVal A value) (reject : Bool) :
    ReachFrame G r R cells A (SafeVal A) (settle promise reject value : M W Val) := by
  unfold settle
  apply (reachFrame_getNonProxyObj away hp).bind
  intro obj _
  split
  · exact (settlePending_reachFrame away hp _ reject safe).bind fun _ _ =>
      reachFrame_pure r R cells A (P := SafeVal A) (Val.obj promise) (safeVal_obj.2 hp)
  · exact reachFrame_unknown r R cells A _ _

/-- The getter and the settlement request run inside the same reachability
envelope as the async body, at the caller's smaller fuel. -/
def ObjectFramed (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (cells : List (Option Addr))
    (A : HeapNode → Prop) (call : Call W) : Prop :=
  ∀ promise source, A (.obj promise) → A (.obj source) →
    ReachFrame G r R cells A (SafeVal A) (resolveObject call promise source)

theorem complete_reachFrame {r R cells A} (away : Away r R A) {call : Call W}
    (framed : ObjectFramed G r R cells A call) (promise : Addr) (hp : A (.obj promise)) (result : Except Val Val)
    (safe :
      match result with
      | .ok value => SafeVal A value
      | .error value => SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (complete call promise result : M W Val) := by
  cases result with
  | error v => exact settle_reachFrame away hp safe true
  | ok v =>
    cases v <;>
      first
      | exact framed _ _ hp (safeVal_obj.1 safe)
      | exact settle_reachFrame away hp safe false
      | exact reachFrame_unknown r R cells A _ _

theorem invokeBody_reachFrame {r R cells A} (away : Away r R A) (prototype : Addr)
    (root : A (.obj prototype)) (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    {call : Call W} (framed : ObjectFramed G r R cells A call)
    {body : Addr → M W (Option Val)}
    (run : ∀ promise, A (.obj promise) →
      ReachFrame G r R cells A (fun result => ∀ value, result = some value → SafeVal A value) (body promise)) :
    ReachFrame G r R cells A (SafeVal A) (invokeBody call prototype body) := by
  unfold invokeBody
  apply (allocate_reachFrame prototype root outside).bind
  intro promise hp
  apply (run promise hp).attempt.bind
  intro outcome safe
  cases outcome with
  | error reason => exact complete_reachFrame (cells := cells) away framed promise hp (.error reason) safe
  | ok result =>
    cases result with
    | none => exact reachFrame_pure r R cells A (P := SafeVal A) (Val.obj promise) (safeVal_obj.2 hp)
    | some value => exact complete_reachFrame (cells := cells) away framed promise hp (.ok value) (safe value rfl)

end CoreJS.AsyncPrefix

end
