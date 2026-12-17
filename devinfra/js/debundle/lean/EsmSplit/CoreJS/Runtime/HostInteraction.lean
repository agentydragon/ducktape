module

public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

namespace CoreJS

variable {W : World}

/-- What a request of the world does, given what a call and `new` do. -/
def perform (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (cells : List (Option Addr)) : Request → M W Told
  | .readVar i => do
    pure (.value (← toW (← readCell (← opaqueCell cells i))))
  | .writeVar i v => do
    writeCell (← opaqueCell cells i) (← fromW v)
    pure (.value (.prim .undef))
  | .initVar i v => do
    setCell (← opaqueCell cells i) (← fromW v)
    pure (.value (.prim .undef))
  | .enqueueMicrotask callback => do
    enqueueJobs [.microtask (← fromW callback)]
    pure (.value (.prim .undef))
  | .get o k => requestGet (fun run => run) (getProp call) o k
  | .set o k v => do
    setProp call (← fromW o) (← fromW k) (← fromW v)
    pure (.value (.prim .undef))
  | .delete o k => do
    pure (.value (← toW (← deleteProp (← fromW o) (← fromW k))))
  | .has k o => do
    pure (.value (← toW (← hasProp (← fromW k) (← fromW o))))
  | .keys o => do
    let keys ← ownKeys (← fromW o)
    let some names :=
      keys.mapM PropertyKey.string? | unknown "symbol property keys cross the opaque host boundary"
    pure (.keys names)
  | .stringKeys o => do
    let keys ← ownKeys (← fromW o)
    pure (.keys (keys.filterMap PropertyKey.string?))
  | .numericArray o => do
    pure (.numbers (← readNumericArray (← fromW o)))
  | .setEntry receiver index => do
    let entries ← readSet (← fromW receiver)
    match entries[index]? with
    | some key => pure (.setEntry (some (← toW key.val)))
    | none => pure (.setEntry none)
  | .call f this args => requestCall (fun run => run) call f this args
  | .construct f args => do
    pure (.value (← toW (← construct (← fromW f) (← args.mapM fromW))))
  | .newObject proto => do
    let parent ←
      match proto with
      | none =>
        pure (some objectProto)
      | some p =>
        some <$> requireObj "object prototype" (← fromW p)
    pure (.value (← toW (.obj (← alloc { proto := parent, props := [] }))))
  | .newError kind message => do
    let addr ← Error.allocate kind message
    pure (.value (← toW (.obj addr)))
  | .newIntegerView name backing length target => do
    let some kind := IntegerViewKind.ofName? name
      | unknown "unknown typed array constructor"
    if (← fromW target) != .obj (integerViewConstructor kind) then
      unknown "unsupported typed array new target"
    let addr ← alloc {
      proto := some (integerViewProto kind), props := [],
      kind := .integerView { backing, length, kind } }
    pure (.value (← toW (.obj addr)))
  | .newFunction part name length constructor => do
    pure (.value (← toW (← makeOpaque code part cells (.fixed name) length constructor)))
  | .prim (.privateSlot _) _ => unknown "private element operations require lexical access"
  | .prim .globalObject _ => unknown "global object record requires identifier resolution"
  | .prim p args => do
    pure (.value (← toW (← prim call p (← args.mapM fromW))))
  | .done _ | .throw _ | .unknown _ => unknown "model: an ending is not a request"

/-- How the world is told what a request ended with. -/
def toldOf : Except Val Told → M W Told
  | .ok told => pure told
  | .error v => do
    pure (.threw (← toW v))

/-- A request continuation sees normal replies and caught throws. Unknown,
fuel, and sealed-write results bypass it unchanged. -/
theorem M.attempt_bind_apply (m : M W α) (resume : Except Val α → M W β) (state : State W) :
    ((attempt m) >>= resume) state =
      match m state with
      | .ok value next => resume (.ok value) next
      | .throw value next => resume (.error value) next
      | .unknown why next => .unknown why next
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  rw [M.bind_apply]
  cases h : m state <;> simp [attempt, h]

/-- One modeled conversation step. A language exception is reported to the
world; a model refusal or exhausted fuel is handled by the effect itself. -/
abbrev conversationStep {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (attemptRequest : m Told → m (Except Val Told)) (request : Request → m Told)
    (next : Told → m Val) (told : Told) : m Val := do
  match ← sync (talk told) with
  | .done v =>
    sync (fromW v)
  | .throw v =>
    do
      sync (throwVal (← sync (fromW v)))
  | .unknown why =>
    sync (worldUnknown why)
  | req =>
    let answer ← attemptRequest (request req)
    next (← sync (toldOf answer))

end CoreJS

end
