module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Reachability

@[expose] public section

namespace EsmSplit.Approaches.Operations.PublicIdentity

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {p q : Program} {d : Display}

/-- Check every entry slot, including names still in the TDZ. Address
equality of object values preserves both aliasing and distinctness. -/
def sameCell (s t : State w) (a : Addr) : Bool :=
  match s.cellAt a with
  | none => false
  | some b =>
    t.cellAt a == some b &&
      match b.value with
      | some (.obj o) => (s.objAt o).isSome && (t.objAt o).isSome
      | _ => true

/-- The slot is the one from the actual register request. Check both
directions: looking up the handle and handing the object back again. -/
def retained (s : State w) (slot : Nat) (obj : Addr) : Bool :=
  s.world.handed[slot]? == some obj &&
    s.world.handed.findIdx? (· == obj) == some slot && isCallable s (.obj obj)

structure Checked (left : CheckedLink p w d) (right : CheckedLink q w d)
    (callback live : Name) (slot : Nat) (s t : State w) where
  original : EntryExports.Bindings
  installed : EntryExports.Bindings
  callbackCell : Addr
  liveCell : Addr
  obj : Addr
  current : Val
  callbackMutable : Bool
  source : EntryExports.resolve p.entry left.linked = .ok original
  candidate : EntryExports.resolve q.entry right.linked = .ok installed
  unique : (original.map Prod.fst).Nodup
  names : original.Perm installed
  cells : ∀ x ∈ original, sameCell s t x.2 = true
  sent : original.lookup callback = some callbackCell
  received : installed.lookup callback = some callbackCell
  exported : original.lookup live = some liveCell
  imported : installed.lookup live = some liveCell
  distinct : callbackCell ≠ liveCell
  callbackLeft : s.cellAt callbackCell = some ⟨some (.obj obj), callbackMutable⟩
  callbackRight : t.cellAt callbackCell = some ⟨some (.obj obj), callbackMutable⟩
  liveLeft : s.cellAt liveCell = some ⟨some current, true⟩
  liveRight : t.cellAt liveCell = some ⟨some current, true⟩
  displayLeft : s.display = d
  displayRight : t.display = d
  handles : s.world.handed = t.world.handed
  retainedLeft : retained s slot obj = true
  retainedRight : retained t slot obj = true

def requireFact (P : Prop) [Decidable P] (msg : String) : Except String (PLift P) :=
  if h : P then .ok ⟨h⟩ else .error msg

def exportsOf (res : Except String EntryExports.Bindings) :
    Except String (Σ xs, PLift (res = .ok xs)) :=
  match res with
  | .ok xs => .ok ⟨xs, ⟨rfl⟩⟩
  | .error why => .error why

def need (x : Option α) (msg : String) : Except String (Σ v, PLift (x = some v)) :=
  match x with
  | none => .error msg
  | some v => .ok ⟨v, ⟨rfl⟩⟩

/-- Resolve both entry namespaces from the links that justified these
programs. Auxiliary exports can be uninitialized at registration. -/
def check (left : CheckedLink p w d) (right : CheckedLink q w d)
    (callback live : Name) (slot : Nat) (s t : State w) :
    Except String (Checked left right callback live slot s t) := do
  let ⟨xs, ⟨hx⟩⟩ ← exportsOf (EntryExports.resolve p.entry left.linked)
  let ⟨ys, ⟨hy⟩⟩ ← exportsOf (EntryExports.resolve q.entry right.linked)
  let ⟨unique⟩ ← requireFact (xs.map Prod.fst).Nodup "duplicate entry name"
  let ⟨names⟩ ← requireFact (xs.Perm ys) (EntryExports.mismatch xs ys)
  let ⟨cells⟩ ← requireFact ((xs.all fun x => sameCell s t x.2) = true) "different public binding"
  let ⟨a, ⟨ha⟩⟩ ← need (xs.lookup callback) "missing callback export"
  let ⟨b, ⟨hb⟩⟩ ← need (xs.lookup live) "missing live export"
  let ⟨ca⟩ ← requireFact (ys.lookup callback = some a) "different callback cell"
  let ⟨cb⟩ ← requireFact (ys.lookup live = some b) "different live cell"
  let ⟨ne⟩ ← requireFact (a ≠ b) "live binding aliases the callback cell"
  let ⟨⟨some (.obj obj), writable⟩, ⟨hs⟩⟩ ← need (s.cellAt a) "missing callback binding" | throw "missing exported callback"
  let ⟨⟨some v, true⟩, ⟨hv⟩⟩ ← need (s.cellAt b) "missing live binding" | throw "expected an initialized mutable live export"
  let ⟨ht⟩ ← requireFact (t.cellAt a = some ⟨some (.obj obj), writable⟩) "different callback binding"
  let ⟨hw⟩ ← requireFact (t.cellAt b = some ⟨some v, true⟩) "different live binding"
  let ⟨ds⟩ ← requireFact (s.display = d) "different source display"
  let ⟨dt⟩ ← requireFact (t.display = d) "different installed display"
  let ⟨handles⟩ ← requireFact (s.world.handed = t.world.handed) "different host handle table"
  let ⟨ls⟩ ← requireFact (retained s slot obj = true) "source handle does not retain exported callback"
  let ⟨lt⟩ ← requireFact (retained t slot obj = true) "installed handle does not retain exported callback"
  return ⟨xs, ys, a, b, obj, v, writable, hx, hy, unique, names, List.all_eq_true.mp cells,
    ha, ca, hb, cb, ne, hs, ht, hv, hw, ds, dt, handles, ls, lt⟩

variable {left : CheckedLink p w d} {right : CheckedLink q w d} {callback live : Name}
  {slot : Nat} {s t : State w}

theorem Checked.binding (h : Checked left right callback live slot s t) {name : Name} {a : Addr}
    (mem : (name, a) ∈ h.original) :
    (name, a) ∈ h.installed ∧ ∃ b, s.cellAt a = some b ∧ t.cellAt a = some b := by
  refine ⟨h.names.mem_iff.mp mem, ?_⟩
  have same : sameCell s t a := h.cells _ mem
  unfold sameCell at same
  split at same
  · contradiction
  · rename_i b found
    simp only [Bool.and_eq_true, beq_iff_eq] at same
    exact ⟨b, found, same.1⟩

def Held (s : State w) (slot : Nat) (obj : Addr) : Prop :=
  fromW (.handle slot) s = .ok (.obj obj) s ∧
  toW (.obj obj) s = .ok (.handle slot) s ∧ isCallable s (.obj obj) = true

theorem retained_held {obj : Addr} (ok : retained s slot obj = true) : Held s slot obj := by
  simp only [retained, Bool.and_eq_true, beq_iff_eq] at ok
  exact ⟨by simp [fromW, ok.1.1], by simp [toW, ok.1.2], ok.2⟩

theorem Checked.handlesAgree (h : Checked left right callback live slot s t) :
    Held s slot h.obj ∧ Held t slot h.obj :=
  ⟨retained_held h.retainedLeft, retained_held h.retainedRight⟩

/-- A caller can write the shared live binding without rebinding the
exported callback. The statement is about the real cell operations. -/
theorem Checked.write (h : Checked left right callback live slot s t) (value : Val) :
    writeCell h.liveCell value s = .ok () (s.assign h.liveCell value) ∧
    writeCell h.liveCell value t = .ok () (t.assign h.liveCell value) ∧
    readCell h.liveCell (s.assign h.liveCell value) = .ok value (s.assign h.liveCell value) ∧
    readCell h.liveCell (t.assign h.liveCell value) = .ok value (t.assign h.liveCell value) ∧
    (s.assign h.liveCell value).cellAt h.callbackCell = s.cellAt h.callbackCell ∧
    (t.assign h.liveCell value).cellAt h.callbackCell = t.cellAt h.callbackCell := by
  refine ⟨?_, ?_, ?_, ?_, State.cellAt_assign_other _ _ _ _ h.distinct,
    State.cellAt_assign_other _ _ _ _ h.distinct⟩
  · simp [writeCell, M.bind_apply, getState, h.liveLeft, setCell, State.assign]
  · simp [writeCell, M.bind_apply, getState, h.liveRight, setCell, State.assign]
  · simp [readCell, M.bind_apply, getState, State.cellAt_assign_self, h.liveLeft, pure]
  · simp [readCell, M.bind_apply, getState, State.cellAt_assign_self, h.liveRight, pure]

/-- Registration is after handing the argument to the host. The last
boundary can be an abrupt exit with jobs still pending. No step here
executes or drains a job. -/
structure Boundaries (w : World) where
  registration : State w
  decision : State w
  exit : State w

structure Through (left : CheckedLink p w d) (right : CheckedLink q w d)
    (callback live : Name) (slot : Nat) (a b : Boundaries w) where
  first : Checked left right callback live slot a.registration b.registration
  middle : Checked left right callback live slot a.decision b.decision
  last : Checked left right callback live slot a.exit b.exit
  atDecision : middle.obj = first.obj
  atExit : last.obj = first.obj

def checkThrough (left : CheckedLink p w d) (right : CheckedLink q w d)
    (callback live : Name) (slot : Nat) (a b : Boundaries w) :
    Except String (Through left right callback live slot a b) := do
  let first ← check left right callback live slot a.registration b.registration
  let middle ← check left right callback live slot a.decision b.decision
  let last ← check left right callback live slot a.exit b.exit
  let ⟨m⟩ ← requireFact (middle.obj = first.obj) "callback replaced before decision"
  let ⟨l⟩ ← requireFact (last.obj = first.obj) "callback replaced before exit"
  return ⟨first, middle, last, m, l⟩

theorem Through.continuity {a b : Boundaries w}
    (h : Through left right callback live slot a b) :
    ∀ s ∈ [a.registration, b.registration, a.decision, b.decision, a.exit, b.exit],
      Held s slot h.first.obj := by
  have middle := h.middle.handlesAgree
  have last := h.last.handlesAgree
  rw [h.atDecision] at middle
  rw [h.atExit] at last
  simp only [List.forall_mem_cons, List.not_mem_nil, false_implies, implies_true, and_true]
  exact ⟨h.first.handlesAgree.1, h.first.handlesAgree.2, middle.1, middle.2, last⟩

end EsmSplit.Approaches.Operations.PublicIdentity

end
