module

public import EsmSplit.CoreJS.Observation.JobObservation
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Request.Allocation

@[expose] public section

namespace CoreJS.AwaitQueue

variable {w : World}

/-- The rows of the running region exist, so allocation succeeds. The region is not 0,
which holds the intrinsics a world may seal (`World.sealed`), so writes to objects
allocated here complete. -/
def Sized (s : State W) : Prop :=
  (s.heap[s.region]?).isSome ∧ (s.cells[s.region]?).isSome ∧ s.region ≠ 0

private theorem isSome_set! {α : Type} (xs : Array (Array α)) (i j : Nat) (v : Array α)
    (h : (xs[j]?).isSome) : ((xs.set! i v)[j]?).isSome := by
  have hj : j < xs.size := by
    obtain ⟨x, hx⟩ := Option.isSome_iff_exists.mp h
    exact (Array.getElem?_eq_some_iff.mp hx).1
  rw [Array.getElem?_eq_getElem (by simpa [Array.set!, Array.size_setIfInBounds] using hj)]
  rfl

private theorem total_alloc (o : Obj) (s : State w) (h : Sized s) :
    ∃ a t, alloc o s = .ok a t ∧ Sized t := by
  obtain ⟨heap, cells, region⟩ := h
  obtain ⟨objs, hobjs⟩ := Option.isSome_iff_exists.mp heap
  refine ⟨⟨s.region, objs.size⟩, { s with heap := s.heap.set! s.region (objs.push o) },
    by simp [alloc, hobjs], ⟨?_, cells, region⟩⟩
  exact isSome_set! s.heap s.region s.region _ heap

def handler (frames : List Machine.Frame) (outer : Addr) (rejected : Bool) : Obj :=
  { proto := some functionProto, props := [], code := some (.awaitContinuation frames outer rejected) }

/-- The exact allocations performed after PromiseResolve, before installing
the reaction. The rejection handler is allocated even on fulfillment. -/
structure Handlers (s : State w) (frames : List Machine.Frame) (outer : Addr) where
  yes : Addr
  no : Addr
  middle : State w
  last : State w
  first : alloc (handler frames outer false) s = .ok yes middle
  second : alloc (handler frames outer true) middle = .ok no last

theorem exists_handlers {s : State w} (sized : Sized s) (frames : List Machine.Frame) (outer : Addr) :
    Nonempty (Handlers s frames outer) := by
  obtain ⟨yes, t, first, sized'⟩ := total_alloc (handler frames outer false) s sized
  obtain ⟨no, u, second, _⟩ := total_alloc (handler frames outer true) t sized'
  exact ⟨⟨yes, no, t, u, first, second⟩⟩

variable {s t u : State w} {frames : List Machine.Frame} {outer awaited : Addr}

def Handlers.job (h : Handlers u frames outer) (v : Val) : Job :=
  .reaction .fulfill none (some (.obj h.yes)) v

def Handlers.finish (h : Handlers u frames outer) (v : Val) : State w :=
  { h.last with jobs := h.last.jobs ++ #[h.job v] }

private theorem alloc_jobs {o : Obj} {a : Addr} (made : alloc o s = .ok a t) : t.jobs = s.jobs := by
  unfold alloc at made
  split at made <;> cases made
  rfl

theorem Handlers.fifo (h : Handlers u frames outer) (v : Val) :
    (h.finish v).jobs.toList = u.jobs.toList ++ [h.job v] := by
  simp [finish, alloc_jobs h.second, alloc_jobs h.first]

/-- A fulfilled promise appends one reaction to the queue left by
PromiseResolve. Its constructor getter may already have changed that queue. -/
theorem activate {run : Machine.Config → M w Machine.Ret} {call : Call w} {cfg : Machine.Config}
    {v arg : Val} {o : Obj}
    (pause : run cfg s = .ok (.paused v frames) t)
    (resolved : awaitedPromise call v t = .ok awaited u)
    (found : u.objAt awaited = some o) (plain : o.proxy = none)
    (fulfilled : o.promise = some (.fulfilled arg)) (h : Handlers u frames outer) :
    Machine.asyncActivation call run outer cfg s = .ok (.obj outer) (h.finish arg) := by
  have obj := (alloc_ok h.second).2.objs _ _ ((alloc_ok h.first).2.objs _ _ found)
  have first := h.first
  have second := h.second
  unfold handler at first second
  simp only [Machine.asyncActivation, M.bind_apply, attempt, pause, resolved,
    first, second, performPromiseThen, getNonProxyObj, obj, plain, fulfilled, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  rfl

open LinkedBehavior.JobObservation in
theorem Handlers.retains (h : Handlers u frames outer) {frame : Machine.Frame} {cell : Addr} {binding : Binding}
    (paused : frame ∈ frames) (capture : HeapNode.cell cell ∈ Frame.nodes frame)
    (bound : u.cellAt cell = some binding) (arg stop : Val) :
    (snapshot (h.finish arg) stop).retained (.cell cell) = some (.inr binding) := by
  apply snapshot_pendingCell (kind := .fulfill) (handler := h.yes) (arg := arg)
    (obj := handler frames outer false) (frames := frames) (promise := outer) (rejected := false)
    (capability := none) (frame := frame)
  · change h.job arg ∈ h.last.jobs ++ #[h.job arg]
    simp
  · exact (alloc_ok h.second).2.objs _ _ (alloc_objAt h.first)
  · rfl
  · exact paused
  · exact capture
  · exact (alloc_ok h.second).2.cells _ _ ((alloc_ok h.first).2.cells _ _ bound)

/-- Replacing a foreign row leaves the issued handler addresses, saved
frames and FIFO untouched. It replaces exactly that row in the final store. -/
def Handlers.put (h : Handlers u frames outer) {q : Nat} (away : u.region ≠ q)
    (heap : Array Obj) (cells : Array Binding) : Handlers (u.put q heap cells) frames outer := by
  refine ⟨h.yes, h.no, h.middle.put q heap cells, h.last.put q heap cells, ?_, ?_⟩
  · rw [(frames_alloc q (fun _ => False) _).replace _ _ _ away, h.first]
    rfl
  · rw [(frames_alloc q (fun _ => False) _).replace _ _ _ (show h.middle.region ≠ q by
      rw [(alloc_ok h.first).2.region]; exact away), h.second]
    rfl

theorem Handlers.finish_put (h : Handlers u frames outer) {q : Nat} (away : u.region ≠ q)
    (heap : Array Obj) (cells : Array Binding) (v : Val) :
    ((h.put away heap cells).finish v) = (h.finish v).put q heap cells := rfl

/-- A numeric operand pauses with the actual stack. No promise lookup
can reenter here: resolve allocates a fulfilled wrapper in the active row.
Compare both activations and the ordered jobs without draining either. -/
theorem number {q : Nat} (away : s.region ≠ q) (sized : Sized s)
    (heap : Array Obj) (cells : Array Binding) (env : Env) (x : Float)
    (outer : Addr) (frames : List Machine.Frame) (n : Nat) :
    let cfg : Machine.Config := (.expr env (.prim .awaitValue [.num x]), frames)
    let activation := Machine.asyncActivation (Machine.call (W := w) (n+7)) (Machine.run (n+7)) outer cfg
    ∃ final yes, activation s = .ok (.obj outer) final ∧
      activation (s.put q heap cells) = .ok (.obj outer) (final.put q heap cells) ∧
      final.jobs.toList = s.jobs.toList ++ [.reaction .fulfill none (some (.obj yes)) (.num x)] ∧
      (final.objAt yes).bind Obj.code = some (.awaitContinuation frames outer false) := by
  dsimp only
  let o : Obj := { proto := some promiseProto, props := [], kind := .promise (.fulfilled (.num x)) }
  obtain ⟨a, t, made, ready⟩ := total_alloc o s sized
  obtain ⟨h⟩ := exists_handlers ready frames outer
  have outside : t.region ≠ q := by rw [(alloc_ok made).2.region]; exact away
  have foreign : a.region ≠ q := by rw [alloc_region made]; exact away
  have peer := (frames_alloc q (fun _ => False) o).replace s heap cells away
  rw [made] at peer
  have lookup : (t.put q heap cells).objAt a = some o := by
    rw [State.objAt_put, ite_eq_right foreign, alloc_objAt made]
  have paused (start : State w) :
      Machine.run (n+7) (.expr env (.prim .awaitValue [.num x]), frames) start =
        .ok (.paused (.num x) frames) start := rfl
  refine ⟨h.finish (.num x), h.yes, activate (paused s) made (alloc_objAt made) rfl rfl h, ?_, ?_, ?_⟩
  · exact activate (paused _) peer lookup rfl rfl (h.put outside heap cells)
  · rw [h.fifo, alloc_jobs made]
    rfl
  · have found := (alloc_ok h.second).2.objs _ _ (alloc_objAt h.first)
    change (h.last.objAt h.yes).bind Obj.code = _
    rw [found]
    rfl

end CoreJS.AwaitQueue

end
