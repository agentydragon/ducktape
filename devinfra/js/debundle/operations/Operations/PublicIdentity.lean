module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Modules.CheckedLink
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.Runtime.Operators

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

/-- Public spellings need not be the local names in a closure. -/
structure Cells where
  send : Addr
  current : Addr
  deriving DecidableEq

def Cells.Exported (c : Cells) (xs : EntryExports.Bindings) (callback live : Name) : Prop :=
  xs.lookup callback = some c.send ∧ xs.lookup live = some c.current

def resolveCells (xs : EntryExports.Bindings) (callback live : Name) :
    Except String { c : Cells // c.Exported xs callback live } := do
  let ⟨a, ⟨ha⟩⟩ ← need (xs.lookup callback) "missing callback export"
  let ⟨b, ⟨hb⟩⟩ ← need (xs.lookup live) "missing live export"
  return ⟨⟨a, b⟩, ha, hb⟩

structure Writer (c : Cells) (slot : Nat) (obj : Addr) (value : Val) (s : State w) : Prop where
  distinct : c.send ≠ c.current
  callback : (s.cellAt c.send).bind Binding.value = some (.obj obj)
  live : s.cellAt c.current = some ⟨some value, true⟩
  keeps : retained s slot obj = true

def checkWriter (c : Cells) (slot : Nat) (s : State w) (failure : String) :
    Except String (Σ obj value, PLift (Writer c slot obj value s)) := do
  let ⟨ne⟩ ← requireFact (c.send ≠ c.current) "live binding aliases the callback cell"
  let ⟨⟨some (.obj obj), writable⟩, ⟨cb⟩⟩ ← need (s.cellAt c.send) "missing callback binding"
    | throw "missing exported callback"
  let ⟨⟨some value, true⟩, ⟨live⟩⟩ ← need (s.cellAt c.current) "missing live binding"
    | throw "expected an initialized mutable live export"
  let ⟨keeps⟩ ← requireFact (retained s slot obj = true) failure
  return ⟨obj, value, ⟨ne, by rw [cb]; rfl, live, keeps⟩⟩

def Captures (code : Option Code) (live : Addr) (expected : Option Name) (f : Func) : Prop :=
  ∃ closed self, code = some (.closure f closed self) ∧
    match expected with
    | some name => closed.vars.lookup name = some live
    | none => ∃ name, closed.vars.lookup name = some live

/-- At registration find a visible local alias. A paused observer instead
supplies the exact lexical name the writer must share. Use lookup, not list
membership: a shadowed entry is not a capture. -/
def checkCapture (code : Option Code) (live : Addr) (expected : Option Name) :
    Except String { f // Captures code live expected f } := do
  match writer : code with
  | some (.closure f closed self) =>
    match choice : expected with
    | some name =>
      let ⟨hit⟩ ← requireFact (closed.vars.lookup name = some live) "different writer cell"
      return ⟨f, closed, self, writer, by rw [choice]; exact hit⟩
    | none =>
      let some (name, _) := closed.vars.find? (fun e => e.2 == live && closed.vars.lookup e.1 == some live)
        | throw "different writer cell"
      let ⟨hit⟩ ← requireFact (closed.vars.lookup name = some live) "different writer cell"
      return ⟨f, closed, self, writer, by rw [choice]; exact ⟨name, hit⟩⟩
  | _ => throw "missing writer closure"

def Captured (s : State w) (obj live : Addr) (expected : Option Name) : Prop :=
  ∃ f, Captures ((s.objAt obj).bind Obj.code) live expected f

def capture (s : State w) (obj live : Addr) (expected : Option Name) :
    Except String (PLift (Captured s obj live expected)) := do
  let ⟨f, hit⟩ ← checkCapture ((s.objAt obj).bind Obj.code) live expected
  return ⟨f, hit⟩

structure Checked (left : CheckedLink p w d) (right : CheckedLink q w d)
    (callback live : Name) (slot : Nat) (s t : State w) where
  original : EntryExports.Bindings
  installed : EntryExports.Bindings
  pair : Cells
  obj : Addr
  current : Val
  source : EntryExports.resolve p.entry left.linked = .ok original
  candidate : EntryExports.resolve q.entry right.linked = .ok installed
  unique : (original.map Prod.fst).Nodup
  names : original.Perm installed
  cells : ∀ x ∈ original, sameCell s t x.2 = true
  sourceCells : pair.Exported original callback live
  installedCells : pair.Exported installed callback live
  sourceWriter : Writer pair slot obj current s
  installedWriter : Writer pair slot obj current t
  sourceCapture : Captured s obj pair.current none
  installedCapture : Captured t obj pair.current none
  displayLeft : s.display = d
  displayRight : t.display = d
  handles : s.world.handed = t.world.handed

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
  let ⟨pair, src⟩ ← resolveCells xs callback live
  let ⟨ca⟩ ← requireFact (ys.lookup callback = some pair.send) "different callback cell"
  let ⟨cb⟩ ← requireFact (ys.lookup live = some pair.current) "different live cell"
  let ⟨ds⟩ ← requireFact (s.display = d) "different source display"
  let ⟨dt⟩ ← requireFact (t.display = d) "different installed display"
  let ⟨handles⟩ ← requireFact (s.world.handed = t.world.handed) "different host handle table"
  let ⟨obj, v, ⟨ls⟩⟩ ← checkWriter pair slot s "source handle does not retain exported callback"
  let ⟨other, u, ⟨lt⟩⟩ ← checkWriter pair slot t "installed handle does not retain exported callback"
  let ⟨ho⟩ ← requireFact (other = obj) "different callback binding"
  let ⟨hv⟩ ← requireFact (u = v) "different live binding"
  let ⟨cx⟩ ← capture s obj pair.current none
  let ⟨cy⟩ ← capture t obj pair.current none
  return ⟨xs, ys, pair, obj, v, hx, hy, unique, names, List.all_eq_true.mp cells,
    src, ⟨ca, cb⟩, ls, ho ▸ hv ▸ lt, cx, cy, ds, dt, handles⟩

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

theorem Writer.readCallback {c : Cells} {obj : Addr} {v : Val} (h : Writer c slot obj v s) :
    readCell c.send s = .ok (.obj obj) s := by
  have stored := h.callback
  cases found : s.cellAt c.send with
  | none => simp [found] at stored
  | some b =>
    simp only [found, Option.bind_some] at stored
    obtain ⟨val, flag⟩ := b
    change val = some (.obj obj) at stored
    subst val
    simp only [readCell, M.bind_apply, getState, found]; rfl

theorem Writer.handed {c : Cells} {obj : Addr} {v : Val} (h : Writer c slot obj v s) :
    s.world.handed[slot]? = some obj := by
  have ok := h.keeps
  simp only [retained, Bool.and_eq_true, beq_iff_eq] at ok
  exact ok.1.1

theorem Checked.handlesAgree (h : Checked left right callback live slot s t) :
    Held s slot h.obj ∧ Held t slot h.obj :=
  ⟨retained_held h.sourceWriter.keeps, retained_held h.installedWriter.keeps⟩

/-- Writing the live binding preserves the callback binding and its
canonical host slot. The resulting writer can be used again. -/
theorem Writer.write {c : Cells} {obj : Addr} {old : Val} (h : Writer c slot obj old s) (value : Val) :
    writeCell c.current value s = .ok () (s.assign c.current value) ∧
    readCell c.current (s.assign c.current value) = .ok value (s.assign c.current value) ∧
    (s.assign c.current value).cellAt c.send = s.cellAt c.send ∧
    Writer c slot obj value (s.assign c.current value) := by
  have same : (s.assign c.current value).cellAt c.send = s.cellAt c.send :=
    cellAt_modify s c.current _ c.send h.distinct
  have live : (s.assign c.current value).cellAt c.current = some ⟨some value, true⟩ := by
    rw [State.cellAt_assign_self, h.live]
    rfl
  refine ⟨?_, ?_, same, h.distinct, ?_, live, h.keeps⟩
  · simp [writeCell, M.bind_apply, getState, h.live, setCell, State.assign]
  · simp [readCell, M.bind_apply, getState, live, pure]
  · rw [same, h.callback]

/-- A caller can write the shared live binding without rebinding the
exported callback. The statement is about the real cell operations. -/
theorem Checked.write (h : Checked left right callback live slot s t) (value : Val) :
    writeCell h.pair.current value s = .ok () (s.assign h.pair.current value) ∧
    writeCell h.pair.current value t = .ok () (t.assign h.pair.current value) ∧
    readCell h.pair.current (s.assign h.pair.current value) = .ok value (s.assign h.pair.current value) ∧
    readCell h.pair.current (t.assign h.pair.current value) = .ok value (t.assign h.pair.current value) ∧
    (s.assign h.pair.current value).cellAt h.pair.send = s.cellAt h.pair.send ∧
    (t.assign h.pair.current value).cellAt h.pair.send = t.cellAt h.pair.send := by
  obtain ⟨ls, lr, lc, _⟩ := h.sourceWriter.write value
  obtain ⟨rs, rr, rc, _⟩ := h.installedWriter.write value
  exact ⟨ls, rs, lr, rr, lc, rc⟩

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
