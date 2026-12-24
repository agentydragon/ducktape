module

public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace CoreJS.VisibleFrame

open SyntaxMatch (MatchEq scalarEq optionEq)

variable {W : World} {A : HeapNode → Prop} {s t : State W}

/-- A binding address is a shared public identity. Its slot must exist
even in the TDZ. The global object is always a root. -/
structure Checked (A : HeapNode → Prop) (bindings : List Addr) (roots : List Val)
    (s t : State W) : Prop extends VisibleFrame A s t where
  display : s.display = t.display
  global : A (.obj globalObject)
  globalPresent : (s.objAt globalObject).isSome
  publicCells : ∀ a ∈ bindings, A (.cell a) ∧ (s.cellAt a).isSome
  values : ∀ v ∈ roots, SafeVal A v

variable {bindings : List Addr} {roots : List Val}

/-- Public binding equality includes mutability, initialization state and
object identity. Follow the common live value to its reachable heap. -/
theorem Checked.binding (h : Checked A bindings roots s t) {a : Addr} (ha : a ∈ bindings) :
    ∃ b, s.cellAt a = some b ∧ t.cellAt a = some b ∧
      ∀ v, b.value = some v → Interaction.Visible (v :: .obj globalObject :: roots) s t := by
  obtain ⟨safe, present⟩ := h.publicCells a ha
  obtain ⟨b, found⟩ := Option.isSome_iff_exists.mp present
  refine ⟨b, found, (h.cells a safe).symm.trans found, fun v val => h.toVisibleFrame.visible ?_⟩
  simp only [List.forall_mem_cons]
  exact ⟨h.access.value safe found val, safeVal_obj.mpr h.global, h.values⟩

theorem Checked.observations (h : Checked A bindings roots s t) :
    Interaction.Visible (.obj globalObject :: roots) s t :=
  h.toVisibleFrame.visible (List.forall_mem_cons.mpr ⟨safeVal_obj.mpr h.global, h.values⟩)

/-- A successful write to an initialized, mutable public binding in both
continuations preserves the checked envelope and exposes the new value. -/
theorem Checked.writeCell (h : Checked A bindings roots s t) {a : Addr} (ha : a ∈ bindings)
    {old v : Val} (writable : s.cellAt a = some ⟨some old, true⟩) (safe : SafeVal A v) :
    CoreJS.writeCell a v s = .ok () (s.assign a v) ∧
    CoreJS.writeCell a v t = .ok () (t.assign a v) ∧
    Checked A bindings (v :: roots) (s.assign a v) (t.assign a v) := by
  have same := h.cells a (h.publicCells a ha).1
  refine ⟨?_, ?_, h.toVisibleFrame.assign a safe, h.display, h.global, h.globalPresent, ?_,
    List.forall_mem_cons.mpr ⟨safe, h.values⟩⟩
  · simp [CoreJS.writeCell, M.bind_apply, getState, writable, setCell, State.assign]
  · simp [CoreJS.writeCell, M.bind_apply, getState, ← same, writable, setCell, State.assign]
  · intro c hc
    refine ⟨(h.publicCells c hc).1, ?_⟩
    by_cases eq : c = a
    · subst c
      simp [State.cellAt_assign_self, writable]
    · rw [State.cellAt_assign_other _ _ _ _ eq]
      exact (h.publicCells c hc).2

def atAddr (rows : Array (Array α)) (a : Addr) :=
  (rows[a.region]?).bind (·[a.index]?)

def includes (eq : MatchEq α) (allow : Addr → Bool) (left right : Array (Array α)) : Bool :=
  rowsCheck left fun a x => !allow a || (optionEq eq (some x) (atAddr right a)).isSome

theorem includes_sound {eq : MatchEq α} {allow} {left right : Array (Array α)}
    (ok : includes eq allow left right) {a : Addr} (ha : allow a) {x}
    (found : atAddr left a = some x) : atAddr right a = some x := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  have entry := Array.all_eq_true_iff_forall_mem.mp ok (row, a.region)
    (Array.mem_zipIdx_iff_getElem?.2 hr)
  have result := Array.all_eq_true_iff_forall_mem.mp entry (x, a.index)
    (Array.mem_zipIdx_iff_getElem?.2 hi)
  change (!allow a || (optionEq eq (some x) (atAddr right a)).isSome) = true at result
  simp only [ha, Bool.not_true, Bool.false_or] at result
  obtain ⟨proof, _⟩ := Option.isSome_iff_exists.mp result
  exact proof.down.symm

def rowsAgree (eq : MatchEq α) (allow : Addr → Bool) (left right : Array (Array α)) :=
  includes eq allow left right && includes eq allow right left

theorem rowsAgree_sound {eq : MatchEq α} {allow} {left right : Array (Array α)}
    (ok : rowsAgree eq allow left right) (a : Addr) (ha : allow a) :
    atAddr left a = atAddr right a := by
  simp only [rowsAgree, Bool.and_eq_true] at ok
  obtain ⟨forward, backward⟩ := ok
  cases h : atAddr left a with
  | some x => exact (includes_sound forward ha h).symm
  | none =>
    cases e : atAddr right a with
    | none => rfl
    | some x => exact h.symm.trans (includes_sound backward ha e)

def requireTrue (b : Bool) (msg : String) : Except String (PLift (b = true)) :=
  if h : b then .ok ⟨h⟩ else .error msg

theorem hostEq {x y : Host W} (state : x.state = y.state) (handles : x.handed = y.handed) :
    x = y := by
  cases x
  cases y
  simp_all

/-- Validate the envelope on this pair of heaps. The caller picks a set of
permitted addresses, never a summary of stored edges or reachable values. The
set must contain the realm. -/
def check [DecidableEq W.σ] (allowed : HeapNode → Bool)
    (realm : ∀ node : HeapNode, node.addr.region = 0 → allowed node = true) (bindings : List Addr)
    (roots : List Val) (s t : State W) :
    Except String (PLift (Checked (fun n => allowed n) bindings roots s t)) := do
  let some ⟨world⟩ := scalarEq s.world.state t.world.state | throw "different host state"
  let some ⟨handed⟩ := scalarEq s.world.handed t.world.handed | throw "different host handles"
  let some ⟨out⟩ := scalarEq s.out t.out | throw "different output"
  let some ⟨jobs⟩ := scalarEq s.jobs t.jobs | throw "different job queue"
  let some ⟨errors⟩ := scalarEq s.microtaskErrors t.microtaskErrors | throw "different callback errors"
  let some ⟨display⟩ := scalarEq s.display t.display | throw "different display"
  let ⟨hg⟩ ← requireTrue (allowed (.obj globalObject) && (s.objAt globalObject).isSome)
    "missing or private global object"
  let ⟨hp⟩ ← requireTrue (bindings.all fun a => allowed (.cell a) && (s.cellAt a).isSome)
    "missing or private public binding"
  let ⟨hv⟩ ← requireTrue (roots.all fun v => v.nodes.all allowed) "request exposes private state"
  let ⟨pending⟩ ← CheckpointRoots.check allowed s
  let ⟨hac⟩ ← requireTrue (accessOk s [] allowed) "unclosed heap or private host handle"
  let ⟨ho⟩ ← requireTrue (rowsAgree StateMatch.objMatch (fun a => allowed (.obj a)) s.heap t.heap)
    "different visible objects"
  let ⟨hc⟩ ← requireTrue (rowsAgree scalarEq (fun a => allowed (.cell a)) s.cells t.cells)
    "different visible cells"
  return ⟨by
    simp only [List.all_eq_true, Bool.and_eq_true] at hg hp hv
    have access := accessOk_sound hac
    exact ⟨⟨hostEq world handed, out, jobs, errors, realm, access.handed, pending.queued, pending.errors,
      access.closed, rowsAgree_sound ho, rowsAgree_sound hc⟩, display, hg.1, hg.2, hp, hv⟩⟩

/-- Adapter for checking an interaction boundary. -/
def checkVisible [DecidableEq W.σ] (allowed : HeapNode → Bool)
    (realm : ∀ node : HeapNode, node.addr.region = 0 → allowed node = true) (bindings : List Addr)
    (roots : List Val) (s t : State W) : Except String (PLift (Interaction.Visible roots s t)) := do
  let ⟨frame⟩ ← check allowed realm bindings roots s t
  return ⟨frame.toVisibleFrame.visible frame.values⟩

end CoreJS.VisibleFrame

end
