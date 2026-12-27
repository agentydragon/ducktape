module

public import Init.Data.Queue
public import CoreJS.State.RealmLayout
public import CoreJS.State.World

@[expose] public section

/-! Execution state, results, and heap and binding-cell operations.

An address is a region and an index. Top-level statement `i` allocates in
region `i + 1`. Independent allocating statements can therefore commute
without renaming addresses. -/

namespace CoreJS

/-- The world's side of the state: its own state, and the objects it was handed, in the order it got them. -/
structure Host (W : World) where
  state : W.σ
  handed : Array Addr

/-- The kind of a PromiseReaction Record (ECMA-262 § 27.2.1.2). -/
inductive ReactionType where
  | fulfill
  | reject
  deriving DecidableEq

/-- The microtask queue interleaves host callbacks with ECMAScript jobs (§ 27.2.2).
An `await` continuation is a `reaction` whose handler resumes the async function,
as in Await (§ 27.7.5.3). -/
inductive Job where
  /-- NewPromiseReactionJob (§ 27.2.2.1). `handler` is `none` for an empty handler, which passes `argument`
  through. Without a capability the job only calls the handler. -/
  | reaction (type : ReactionType) (capability : Option PromiseCapability) (handler : Option Val) (argument : Val)
  /-- NewPromiseResolveThenableJob (§ 27.2.2.2): call `then_` on `thenable` with resolving functions for the
  promise `promise`. -/
  | resolveThenable (promise : Addr) (thenable then_ : Val)
  | microtask (callback : Val)
  deriving DecidableEq

/-- Keep the next job visible to the machine and its proofs. The remaining
jobs use the standard amortized FIFO; its internal split is not observable. -/
inductive JobQueue where
  | empty
  | next (job : Job) (later : Std.Queue Job)

namespace JobQueue

def enqueue (q : JobQueue) (job : Job) : JobQueue :=
  match q with
  | .empty => .next job ∅
  | .next first later => .next first (later.enqueue job)

def enqueueAll (q : JobQueue) (jobs : List Job) : JobQueue := jobs.foldl enqueue q

def advance (later : Std.Queue Job) : JobQueue :=
  match later.dequeue? with
  | none => .empty
  | some (job, rest) => .next job rest

def isEmpty : JobQueue → Bool
  | .empty => true
  | .next .. => false

theorem isEmpty_iff {q : JobQueue} : q.isEmpty = true ↔ q = .empty := by cases q <;> simp [isEmpty]

def toList : JobQueue → List Job
  | .empty => []
  | .next job later => job :: later.toArray.toList

def size (q : JobQueue) := q.toList.length

instance : BEq JobQueue := ⟨fun a b => a.toList == b.toList⟩

end JobQueue

structure State (W : World) where
  heap : Array (Array Obj)
  cells : Array (Array Binding)
  /-- Where allocations go. -/
  region : Nat
  /-- One entry for each `console.log`. -/
  out : Array String
  /-- The realm's job queue, oldest first. A synchronous run only enqueues: nothing here runs a job. -/
  jobs : JobQueue := .empty
  /-- Uncaught host callback exceptions, in report order. -/
  microtaskErrors : Array Val := #[]
  /-- The state of the world. -/
  world : Host W
  /-- How binding-derived names read, fixed when the run starts (`initialState`). Nothing writes it. -/
  display : Display

def UnknownReason.message : UnknownReason → String
  | .resource bound =>
    let size := bound.requested.map (s!" (requested {·})")
    s!"{bound.operation.label} exceeded the evaluation limit of {bound.limit}{size.getD ""}"
  | .model message | .world message => message
  | .unansweredHostRef ref =>
    let name := match ref with
      | .binding name => name
      | .property receiver key => s!"{receiver}.{key}"
      | .importMeta key => s!"import.meta.{key}"
    s!"unsupported host reference {name}"
  | .unansweredTypeof name => s!"typeof {name}"

instance : ToString UnknownReason := ⟨UnknownReason.message⟩

/-- How a computation ends. `unknown`: it reached code the model does not define. `fuel`: the bound ran out.
`violated`: it modified an object the world seals (`World.sealed`), breaking the promise `promise`; like
`fuel`, such a run is outside what is modeled and constrains nothing. -/
inductive Res (W : World) (α : Type) where
  | ok (a : α) (s : State W)
  | throw (v : Val) (s : State W)
  | unknown (why : UnknownReason) (s : State W)
  | fuel
  | violated (promise : String)

def M (W : World) (α : Type) : Type :=
  State W → Res W α

variable {W : World}

instance : Monad (M W) where
  pure a := fun s => .ok a s
  bind m f := fun s =>
    match m s with
    | .ok a s' => f a s'
    | .throw v s' => .throw v s'
    | .unknown why s' => .unknown why s'
    | .fuel => .fuel
    | .violated promise => .violated promise

theorem M.bind_apply {α β : Type} (m : M W α) (f : α → M W β) (s : State W) :
    (m >>= f) s =
      match m s with
      | .ok a s' => f a s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise :=
  rfl

/-- What a sequence ended well with, step by step. -/
theorem bind_ok {α β : Type} {m : M W α} {f : α → M W β} {s s' : State W} {b : β}
    (h : (m >>= f) s = .ok b s') : ∃ a t, m s = .ok a t ∧ f a t = .ok b s' := by
  rw [M.bind_apply] at h
  cases run : m s with
  | ok a t => rw [run] at h; exact ⟨a, t, rfl, h⟩
  | _ => rw [run] at h; cases h

instance : LawfulMonad (M W) := LawfulMonad.mk' (M W)
  (id_map := by
    intro α m
    change (m >>= fun a => pure a) = m
    funext s
    simp only [M.bind_apply]
    cases m s <;> rfl)
  (pure_bind := by intros; rfl)
  (bind_assoc := by
    intros α β γ m f g
    funext s
    simp only [M.bind_apply]
    cases m s <;> rfl)

def getState : M W (State W) := fun s => .ok s s

def modifyState (f : State W → State W) : M W Unit := fun s => .ok () (f s)

def throwVal {α : Type} (v : Val) : M W α := fun s => .throw v s

/-- HostEnqueuePromiseJob (§ 9.5.5): the job runs after every earlier one. -/
def enqueueJob (job : Job) : M W Unit := fun s => .ok () { s with jobs := s.jobs.enqueue job }

/-- HostEnqueuePromiseJob for each of `jobs`, in order. -/
def enqueueJobs (jobs : List Job) : M W Unit := fun s => .ok () { s with jobs := s.jobs.enqueueAll jobs }

/-- The NewPromiseReactionJob (§ 27.2.2.1) for the `type` side of `reaction`. -/
def PromiseReaction.job (reaction : PromiseReaction) (type : ReactionType) (argument : Val) : Job :=
  .reaction type reaction.capability
    (match type with
      | .fulfill => reaction.onFulfilled
      | .reject => reaction.onRejected)
    argument

def throwErr {α : Type} (kind : ErrorKind) (msg : String) : M W α :=
  throwVal (.error kind msg)

def unknown {α : Type} (why : String) : M W α := fun s => .unknown (.model why) s

def resourceLimit {α : Type} (bound : ResourceLimit) : M W α := fun s => .unknown (.resource bound) s

def worldUnknown {α : Type} (why : String) : M W α := fun s => .unknown (.world why) s

def outOfFuel {α : Type} : M W α := fun _ => .fuel

def violate {α : Type} (promise : String) : M W α := fun _ => .violated promise

/-- Why an operation on values does not give a value. -/
inductive Abort where
  | resource (bound : ResourceLimit)
  | error (kind : ErrorKind) (msg : String)
  | unknown (why : String)

/-- An operation on values that reads no state. -/
def lift {α : Type} : Except Abort α → M W α
  | .ok a => pure a
  | .error (.error kind msg) => throwErr kind msg
  | .error (.unknown why) => unknown why
  | .error (.resource bound) => resourceLimit bound

/-! ## The heap and the bindings -/

def State.objAt (s : State W) (a : Addr) : Option Obj :=
  (s.heap[a.region]?).bind (·[a.index]?)

/-- Ordinary property lookup for this key stops at the root with no own descriptor. -/
def State.RootOwnAbsent (s : State W) (key : PropertyKey) : Prop :=
  ∃ root, s.objAt objectProto = some root ∧ root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup key = none

def State.rootWriteViolation (s : State W) (a : Addr) (f : Obj → Obj) : Option String :=
  if a = objectProto then
    (s.objAt a).bind fun o =>
      let next := f o
      (W.absentRootKeys.find? fun slot => next.proto.isSome || next.integerView.isSome || next.proxy.isSome || (next.props.lookup slot.1).isSome).map Prod.snd
  else none

theorem State.rootWriteViolation_of_region {s : State W} {a : Addr} (h : a.region ≠ 0) (f : Obj → Obj) :
    s.rootWriteViolation a f = none := by
  have different : a ≠ objectProto := fun eq => h (congrArg Addr.region eq)
  simp [rootWriteViolation, different]

theorem State.rootWriteViolation_sound {s : State W} {o : Obj} {f : Obj → Obj} {key : PropertyKey}
    {promise : String} (found : s.objAt objectProto = some o) (offered : (key, promise) ∈ W.absentRootKeys)
    (allows : s.rootWriteViolation objectProto f = none) :
    (f o).proto = none ∧ (f o).integerView = none ∧ (f o).proxy = none ∧ (f o).props.lookup key = none := by
  simp only [rootWriteViolation, ↓reduceIte, found, Option.bind_some, Option.map_eq_none_iff,
    List.find?_eq_none] at allows
  have valid := allows _ offered
  cases proto : (f o).proto <;> cases view : (f o).integerView <;> cases proxy : (f o).proxy <;> cases property : (f o).props.lookup key <;>
    simp [proto, view, proxy, property] at valid ⊢

def State.cellAt (s : State W) (a : Addr) : Option Binding :=
  (s.cells[a.region]?).bind (·[a.index]?)

def State.proxyOf (s : State W) (v : Val) : Option ProxySlots :=
  match v with
  | .obj a => (s.objAt a).bind (·.proxy)
  | _ => none

def inspectProxy (value : Val) : M W (Option ProxySlots) :=
  fun s => .ok (s.proxyOf value) s

/-- Read the object for an operation that cannot dispatch Proxy internal methods. -/
def getNonProxyObj (a : Addr) : M W Obj := fun s =>
  match s.objAt a with
  | some o =>
    if o.proxy.isSome then unknown "unsupported Proxy internal method" s else .ok o s
  | none => .unknown (.model "model: no object at the address") s

def alloc (o : Obj) : M W Addr := fun s =>
  match s.heap[s.region]? with
  | some objs => .ok ⟨s.region, objs.size⟩ { s with heap := s.heap.set! s.region (objs.push o) }
  | none => .unknown (.model "model: no such region") s

theorem alloc_objAt {s t : State W} {o : Obj} {a : Addr} (h : alloc o s = .ok a t) :
    t.objAt a = some o := by
  unfold alloc at h
  split at h
  · rename_i objs hobjs
    cases h
    have inside : s.region < s.heap.size := by
      rcases Nat.lt_or_ge s.region s.heap.size with lt | ge
      · exact lt
      · rw [Array.getElem?_eq_none ge] at hobjs; cases hobjs
    simp [State.objAt, inside]
  · cases h

namespace Error

/-- Resolve the same live prototype that the selected constructor exposes.
Without a snapshot only the default Error prototype is available. -/
def prototype? : Option ErrorRealmSnapshot → Option NativeErrorKind → Option Addr
  | none, none => some errorProto
  | none, some _ => none
  | some .chromium, none => some chromiumErrorProto
  | some .chromium, some k => some (nativeErrorProto k)
  | some .node, kind => some (errorFamilyProto true kind)
  | some .standard, kind => some (errorFamilyProto false kind)

/-- CreateNonEnumerableDataPropertyOrThrow on a fresh object cannot call
user code. Keep the original UTF-16 units. An omitted message is inherited.
A stack observation requires host evidence even for an empty Error. -/
def object (proto : Addr) (message : Option JSString) : Obj :=
  { proto := some proto, props := ("stack", .unobserved) ::
      message.toList.map fun text => ("message", .data (.str text) true false true) }

theorem prototype_region {snapshot kind proto} (found : prototype? snapshot kind = some proto) :
    proto.region = 0 := by
  cases snapshot with
  | none => cases kind <;> cases found <;> rfl
  | some realm => cases realm <;> cases kind <;> cases found <;> rfl

/-- An internal diagnostic need not be the engine's actual message. In that
case an own read must stop, not fall through to the inherited empty string. -/
inductive NativeMessage where
  | known (text : String)
  | unobserved (diagnostic : String)

instance : Coe String NativeMessage := ⟨.known⟩

def NativeMessage.diagnostic : NativeMessage → String
  | .known text | .unobserved text => text

def failureObject (proto : Addr) : NativeMessage → Obj
  | .known message => object proto (some (.text message))
  | .unobserved _ =>
    let err := object proto none
    { err with props := ("message", .unobserved) :: err.props }

/-- Engine failures use the realm's intrinsic prototype, independent of
the current lexical or global binding. A world without native prototypes
retains the opaque value. Failed allocation propagates a model stop. -/
def raiseNative {α : Type} (kind : NativeErrorKind) (message : NativeMessage) : M W α :=
  match prototype? W.errorRealm (some kind) with
  | none => throwErr kind.opaqueKind message.diagnostic
  | some proto => do
    let address ← alloc (failureObject proto message)
    throwVal (.obj address)

abbrev raiseType {α : Type} (message : String) : M W α :=
  raiseNative .type message

abbrev raiseTypeUnobserved {α : Type} (diagnostic : String) : M W α :=
  raiseNative .type (.unobserved diagnostic)

abbrev nullishToObject {α : Type} : M W α :=
  raiseTypeUnobserved "cannot convert undefined or null to object"

@[simp] theorem raiseNative_ne_ok {α : Type} (kind : NativeErrorKind) (message : NativeMessage)
    (s t : State W) (v : α) : raiseNative kind message s ≠ .ok v t := by
  cases hp : prototype? W.errorRealm (some kind) <;> cases row : s.heap[s.region]? <;>
    simp [raiseNative, hp, throwErr, throwVal, M.bind_apply, alloc, row]

theorem raiseNative_bind {α β : Type} (kind : NativeErrorKind) (message : NativeMessage)
    (f : α → M W β) : (raiseNative kind message >>= f) = raiseNative kind message := by
  funext s
  cases hp : prototype? W.errorRealm (some kind) <;> cases row : s.heap[s.region]? <;>
    simp [raiseNative, hp, throwErr, throwVal, M.bind_apply, alloc, row]

end Error

def modifyObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  .ok () { s with heap := s.heap.modify a.region (·.modify a.index f) }

/-- Install data on a newly allocated object. This internal setup can only
update the current allocation region. -/
def initializeObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  if a.region = s.region then modifyObj a f s else .ok () s

/-- Modify an object that existed before the current operation. Every such modification
(`defineOwn`, property deletion, `[[SetPrototypeOf]]`) goes through here; `modifyObj` alone only
initializes objects the same operation allocated. -/
def writeObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  match W.sealedBy a with
  | some promise => violate promise s
  | none =>
    match s.rootWriteViolation a f with
    | some key => unknown s!"unsupported inherited global lookup after Object.prototype write: {key}" s
    | none => modifyObj a (Obj.withWrite f) s

theorem writeObj_ok {a : Addr} {f : Obj → Obj} {s t : State W} {x : Unit}
    (h : (writeObj a f : M W Unit) s = .ok x t) : W.sealedBy a = none ∧ modifyObj a (Obj.withWrite f) s = .ok x t := by
  cases hs : W.sealedBy a with
  | some p => simp [writeObj, hs, violate] at h
  | none =>
    cases allowed : s.rootWriteViolation a f with
    | some p => simp [writeObj, hs, allowed, unknown] at h
    | none => exact ⟨rfl, by simpa [writeObj, hs, allowed] using h⟩

theorem writeObj_of_region {a : Addr} (h : a.region ≠ 0) (f : Obj → Obj) :
    (writeObj a f : M W Unit) = modifyObj a (Obj.withWrite f) := by
  funext s
  simp [writeObj, World.sealedBy_of_region h, State.rootWriteViolation_of_region h]

def newCell (b : Binding) : M W Addr := fun s =>
  match s.cells[s.region]? with
  | some bs => .ok ⟨s.region, bs.size⟩ { s with cells := s.cells.set! s.region (bs.push b) }
  | none => .unknown (.model "model: no such region") s

private theorem modify_push {α : Type} (rows : Array (Array α)) (r : Nat) (h : r < rows.size)
    (x : α) : rows.modify r (·.push x) = rows.set! r (rows[r].push x) := by
  refine Array.ext_getElem? fun j => ?_
  rw [Array.getElem?_modify, Array.set!_eq_setIfInBounds, Array.getElem?_setIfInBounds]
  by_cases hrj : r = j
  · subst hrj; simp [h]
  · simp [hrj]

/-- `alloc`, pushing onto the region's row in place. Reading the row out of the
heap first shares it, so each allocation would copy the whole row. -/
def allocInPlace (o : Obj) : M W Addr := fun s =>
  if h : s.region < s.heap.size then
    let index := s.heap[s.region].size
    .ok ⟨s.region, index⟩ { s with heap := s.heap.modify s.region (·.push o) }
  else
    .unknown (.model "model: no such region") s

@[csimp] theorem alloc_eq_inPlace : @alloc = @allocInPlace := by
  funext W o s
  unfold alloc allocInPlace
  by_cases h : s.region < s.heap.size
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_getElem h, modify_push _ _ h]
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_none (by omega)]

/-- `newCell`, pushing onto the region's row in place (`allocInPlace`). -/
def newCellInPlace (b : Binding) : M W Addr := fun s =>
  if h : s.region < s.cells.size then
    let index := s.cells[s.region].size
    .ok ⟨s.region, index⟩ { s with cells := s.cells.modify s.region (·.push b) }
  else
    .unknown (.model "model: no such region") s

@[csimp] theorem newCell_eq_inPlace : @newCell = @newCellInPlace := by
  funext W b s
  unfold newCell newCellInPlace
  by_cases h : s.region < s.cells.size
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_getElem h, modify_push _ _ h]
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_none (by omega)]

def setCell (a : Addr) (v : Val) : M W Unit := fun s =>
  .ok ()
    { s with
      cells := s.cells.modify a.region (·.modify a.index fun b => { b with value := some v }) }

/-- New bindings, in order: each name with where its binding is. -/
def newCells : List (Name × Binding) → M W (List (Name × Addr))
  | [] => pure []
  | (x, b) :: rest => do
    let a ← newCell b
    let frame ← newCells rest
    pure ((x, a) :: frame)

/-- A new innermost frame. -/
def declare (env : Env) (bs : List (Name × Binding)) : M W Env := do
  let frame ← newCells bs
  pure { env with vars := frame ++ env.vars }

def readVar (env : Env) (x : Name) : M W Val := do
  match env.vars.lookup x with
  | none =>
    throwErr .reference s!"{bindingSpelling x} is not defined"
  | some a =>
    match (← getState).cellAt a with
    | some { value := some v, .. } =>
      pure v
    | some { value := none, .. } =>
      Error.raiseNative .reference s!"cannot access '{bindingSpelling x}' before initialization"
    | none =>
      -- A dangling address is not a TDZ. Preserve the old diagnostic in opaque worlds.
      match W.errorRealm with
      | none => throwErr .reference s!"cannot access '{bindingSpelling x}' before initialization"
      | some _ => unknown "model: missing binding cell"

/-- An assignment to a name. In strict code one that does not resolve throws. -/
def writeVar (env : Env) (x : Name) (v : Val) : M W Unit := do
  match env.vars.lookup x with
  | none =>
    throwErr .reference s!"{bindingSpelling x} is not defined"
  | some a =>
    match (← getState).cellAt a with
    | some { value := some _, mutable := true } =>
      setCell a v
    | some { value := some _, mutable := false } =>
      throwErr .type "assignment to constant variable"
    | _ =>
      throwErr .reference s!"cannot access '{bindingSpelling x}' before initialization"

/-- The declaration of a name gives it its first value. -/
def initVar (env : Env) (x : Name) (v : Val) : M W Unit :=
  match env.vars.lookup x with
  | some a => setCell a v
  | none => unknown "model: a declaration outside its scope"

def readCell (a : Addr) : M W Val := do
  match (← getState).cellAt a with
  | some { value := some v, .. } =>
    pure v
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

def writeCell (a : Addr) (v : Val) : M W Unit := do
  match (← getState).cellAt a with
  | some { value := some _, mutable := true } =>
    setCell a v
  | some { value := some _, mutable := false } =>
    throwErr .type "assignment to constant variable"
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

/-- Run `m` and give back whether it threw. -/
def attempt {α : Type} (m : M W α) : M W (Except Val α) := fun s =>
  match m s with
  | .ok a s' => .ok (.ok a) s'
  | .throw v s' => .ok (.error v) s'
  | .unknown why s' => .unknown why s'
  | .fuel => .fuel
  | .violated promise => .violated promise

end CoreJS

end
