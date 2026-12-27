module

public import Checker.Footprint.Objects

public section

/-! Array patterns, spread and for-of share native array, string and local iterator
cursors. Acquisition caches next; closing looks up return in the current state. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.Machine HostFree

variable {s : Probe}

private def invoke? (n : Nat) (call : Invoke n) (f receiver : Val) :
    Search (Run s (fun w => (Machine.call n f receiver [] : M w Val))) :=
  match f with
  | .obj a => do return (← call s (.obj a) receiver []).run
  | _ => failure

private def requireObject? (msg : String) (value : Val) :
    Search (Run s (fun w => (requireIteratorObject msg value : M w Addr))) := by
  cases value <;> first | exact pure (.ret _) | exact failure

private def localIterator? (n : Nat) (call : Invoke n) (a : Addr) :
    Search (Run s (fun w => (getIterator (Machine.call n) (.obj a) : M w IteratorCursor))) := by
  unfold getIterator
  refine compose (readProperty? n call a _) (fun method {_} => ?_)
  cases method with
  | obj f =>
    refine compose (invoke? n call (.obj f) (.obj a)) (fun result {_} => ?_)
    refine compose (requireObject? _ result) (fun receiver {_} => ?_)
    exact do (← readProperty? n call receiver (.str "next")).then_ fun _ _ => blind_pure _
  | _ => exact failure

private def nativeMethod? (proto : Addr) (key : PropertyKey) (expected : Addr) (why : String) :
    Search (Run s (fun w => (checkOwnDataMethod proto key expected why : M w Unit))) := do
  match found : s.objAt proto with
  | some o =>
    match own : o.props.lookup key with
    | some (.data (.obj addr) ..) =>
      if ok : o.proxy = none ∧ (addr == expected) = true then
        return ⟨[.object proto], [], .ok (), fun w t _ agree => ⟨trivial, fun _ => by
          have here := agree.object (a := proto) (by simp)
          rw [s.state_objAt, found] at here
          simp only [checkOwnDataMethod, M.bind_apply, getNonProxyObj, here, ok.1, own, ok.2,
            Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
          rfl⟩⟩
      else failure
    | _ => failure
  | none => failure

private def stringIterator? (n : Nat) (text : JSString) :
    Search (Run s (fun w => (getIterator (Machine.call n) (.str text) : M w IteratorCursor))) := by
  unfold getIterator
  let builtin := Val.obj (SpecRealm.addrFixed IntrinsicId.«%String.prototype[%Symbol.iterator%]%»)
  refine compose ?_ (fun method {_} => ?_)
  · exact do
      let path ← lookup? s SpecRealm.stringPrototype (.symbol (.wellKnown .iterator))
      match found : path.descriptor with
      | some (.data value ..) =>
        return ⟨path.reads, [], .ok value, fun w t _ agree => ⟨trivial, fun _ => by
          obtain ⟨proxy, prop⟩ := path.correct t agree
          change (getFrom _ SpecRealm.stringPrototype (.str text) (.symbol (.wellKnown .iterator)) >>=
            fun v => pure v) t = _
          rw [M.bind_apply, getFrom_of_noProxy _ _ proxy]
          simp only [getOrdinaryFromWith, M.bind_apply, prop, found]
          rfl⟩⟩
      | _ => failure
  · cases method with
    | obj addr =>
      if ok : (Val.obj addr == builtin) = true then
        simp only [builtin] at ok
        simp only [ok, ↓reduceIte, readStringIterator, bind_assoc, pure_bind]
        refine compose (nativeMethod? _ _ _ _) (fun _ {_} => ?_)
        exact do (← nativeMethod? _ _ _ _).then_ fun _ _ => blind_pure _
      else exact failure
    | _ => exact failure

def acquire? (n : Nat) (call : Invoke n) (source : Val) :
    Search (Run s (fun w => (getIterator (Machine.call n) source : M w IteratorCursor))) := do
  match src : source with
  | .str text => return (← stringIterator? n text).cast fun _ _ _ _ => by rw [src]
  | .obj a =>
    let path ← lookup? s a (.symbol (.wellKnown .iterator))
    match method : path.descriptor, next : s.objAt arrayIteratorProto with
    | some (.data (.host (.intrinsic .«%Array.prototype.values%»)) ..), some o =>
      match own : o.props.lookup (.str "next") with
      | some (.data (.obj addr) ..) =>
        if ok : o.proxy = none ∧ (addr == arrayIteratorNextAddr) = true then
          return ⟨.object arrayIteratorProto :: path.reads, [], .ok (.array a 0), fun w t _ agree =>
            ⟨trivial, fun _ => by
              have here := agree.object (a := arrayIteratorProto) (by simp)
              rw [s.state_objAt, next] at here
              obtain ⟨proxy, prop⟩ := path.correct t (agree.mono fun _ h => List.mem_cons_of_mem _ h)
              have get : getProp (Machine.call n) (.obj a) (.symbol (.wellKnown .iterator)) t =
                  .ok (.host (.intrinsic .«%Array.prototype.values%»)) t := by
                change getFrom _ a _ (.symbol (.wellKnown .iterator)) t = _
                rw [getFrom_of_noProxy _ _ proxy]
                simp only [getOrdinaryFromWith, M.bind_apply, prop, method]
                rfl
              have check : (checkArrayIteratorNext : M w Unit) t = .ok () t := by
                simp only [checkArrayIteratorNext, checkOwnDataMethod, M.bind_apply, getNonProxyObj, here,
                  ok.1, own, ok.2, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
                rfl
              simp only [src, getIterator, M.bind_apply, get, arrayValuesSource, pure_bind, check]
              rfl⟩⟩
        else failure
      | _ => failure
    | _, _ => do return (← localIterator? n call a).cast fun _ _ _ _ => by rw [src]
  | _ => failure

def iteratorStep? (n : Nat) (call : Invoke n) (cursor : IteratorCursor) (readValue : Bool) :
    Search (Run s (fun w => (iteratorStep (Machine.call n) cursor readValue :
      M w (Option (Val × IteratorCursor))))) :=
  match cursor with
  | .string xs => do
    tick
    show Search _ from by cases xs <;> exact pure (.ret _)
  | .object receiver next => do
    tick
    -- The step uses the cached method. Read done before touching value.
    show Search _ from by
      simp only [iteratorStep]
      refine compose (invoke? n call next (.obj receiver)) (fun value {_} => ?_)
      refine compose (requireObject? _ value) (fun result {_} => ?_)
      refine compose (readProperty? n call result (.str "done")) (fun done {_} => ?_)
      refine compose ?_ (fun finished {_} => ?_)
      · exact if plain : Val.isHost done = false then
          Run.ofBlind fun w => by rw [toBoolean_local plain w.hostObject World.probe.hostObject]; exact blind_lift _
        else failure
      · cases finished
        · cases readValue
          · exact pure (.ret _)
          · exact do (← readProperty? n call result (.str "value")).then_ fun _ _ => blind_pure _
        · exact pure (.ret none)
  | .array a index => do
    tick
    (← readProperty? n call a (.str "length")).bind fun
      | .num _ => do
        Run.branch (fun _ => return .ret none) fun _ => do
          (← readProperty? n call a (.str (toString index))).then_ fun _ _ => blind_pure _
      | _ => failure

/-- A drained cursor returns the list. Running out of collection fuel still
fails the search; each attempted step spends its tick in `iteratorStep?`. -/
private def collect? (n : Nat) (call : Invoke n) : (fuel : Nat) → (cursor : IteratorCursor) → (s : Probe) →
    Search (Run s (fun w => (collectIterator (Machine.call n) fuel cursor : M w (List Val))))
  | 0, _, _ => failure
  | fuel+1, cursor, _ => by
    simp only [collectIterator, map_eq_pure_bind]
    refine compose (iteratorStep? n call cursor true) (fun step {_} => ?_)
    cases step with
    | none => exact pure (.ret _)
    | some pair =>
      rcases pair with ⟨_, next⟩
      exact do (← collect? n call fuel next _).then_ fun _ _ => blind_pure _

def spread? (n : Nat) (call : Invoke n) (env : Env) (es : List Expr) (v : Val) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.val v) (.argHead env true es))) := do
  let values : Run s (fun w => (iteratorValues n (Machine.call n) v : M w (List Val))) ←
    compose (acquire? n call v) fun cursor => collect? n call n cursor _
  values.then_ fun _ _ => blind_pure _

/-- Attempt catches a throw without discarding the edits before it. -/
private def attempted {α : Type} {m : ∀ w, M w α} (run : Run s m) :
    Run s (fun w => CoreJS.attempt (m w)) :=
  ⟨run.reads, run.edits, (match run.outcome with
    | .ok x => .ok (.ok x) | .throw v => .ok (.error v) | .fuel => .fuel), fun w t region agree =>
      ⟨(run.runs w t region agree).1, fun host => by
        rw [CoreJS.attempt, (run.runs w t region agree).2 host]
        cases run.outcome <;> rfl⟩⟩

private def iteratorReturn? (n : Nat) (call : Invoke n) (receiver : Addr) (next : Val) :
    Search (Run s (fun w => (callIteratorReturn (Machine.call n) (.object receiver next) : M w (Option Val)))) := by
  simp only [callIteratorReturn, map_eq_pure_bind]
  refine compose (readProperty? n call receiver (.str "return")) (fun method {_} => ?_)
  refine Run.branch (fun _ => pure (.ret none)) (fun _ => ?_)
  exact do (← invoke? n call method (.obj receiver)).then_ fun _ _ => blind_pure _

/-- On a throw, cleanup effects survive but the original exception wins. -/
private def objectClose? {α : Type} (n : Nat) (call : Invoke n) (receiver : Addr) (next : Val)
    (completion : Except Val α) :
    Search (Run s (fun w => (iteratorClose (Machine.call n) (.object receiver next) completion : M w α))) := by
  unfold iteratorClose
  refine compose (do return attempted (← iteratorReturn? n call receiver next)) (fun result {_} => ?_)
  cases completion with
  | error => exact Run.ofBlind fun _ => blind_throw _
  | ok x =>
    exact match result with
    | .error _ => Run.ofBlind fun _ => blind_throw _
    | .ok none | .ok (some (.obj _)) | .ok (some (.error ..)) => pure (.ret x)
    | .ok (some (.host _)) => failure
    | .ok (some v) => by cases v <;> first | exact Run.ofBlind fun _ => blind_throw _ | exact failure

private def nativeClose? {α : Type} (n : Nat) (cursor : IteratorCursor) (proto : Addr)
    (same : ∀ w, (callIteratorReturn (Machine.call n) cursor : M w (Option Val)) = nativeIteratorReturn proto)
    (completion : Except Val α) :
    Search (Run s (fun w => (iteratorClose (Machine.call n) cursor completion : M w α))) := do
    let path ← lookup? s proto (.str "return")
    if absent : (path.descriptor matches none | some (.data .undef ..) | some (.data .null ..)) then
      return ⟨path.reads, [], (match completion with | .ok v => .ok v | .error v => .throw v),
        fun w t _ agree => ⟨trivial, fun _ => by
          have ret : callIteratorReturn (Machine.call n) cursor t = .ok none t := by
            simp only [same w, nativeIteratorReturn, M.bind_apply, (path.correct t agree).2]
            generalize path.descriptor = result at absent ⊢
            cases result with
            | none => rfl
            | some desc =>
              cases desc with
              | data v _ _ _ => cases v <;> first | rfl | cases absent
              | _ => cases absent
          simp only [iteratorClose, M.bind_apply, CoreJS.attempt, ret]
          cases completion <;> rfl⟩⟩
    else failure

/-- A customized native return is unknown to the runtime. -/
def close? {α : Type} (n : Nat) (call : Invoke n) (cursor : IteratorCursor) (completion : Except Val α) :
    Search (Run s (fun w => (iteratorClose (Machine.call n) cursor completion : M w α))) :=
  match cursor with
  | .object receiver next => objectClose? n call receiver next completion
  | .array a i => nativeClose? n (.array a i) arrayIteratorProto (fun _ => rfl) completion
  | .string xs => nativeClose? n (.string xs) SpecRealm.stringIteratorPrototype (fun _ => rfl) completion

def arrayBind? (n : Nat) (call : Invoke n) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (rest : Option BindingPattern) (v : Val) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bind env kind (.array elems rest) v))) := do
  (← acquire? n call v).then_ fun _ _ => blind_pure _

private def onCursor? {α : Type} (cursor : Option IteratorCursor) (done : α)
    {f : ∀ w, IteratorCursor → M w α} (active : ∀ c, Search (Run s (fun w => f w c))) :
    Search (Run s (fun w => cursor.elim (pure done) (f w))) :=
  match cursor with
  | none => return .ret done
  | some c => active c

private def stepCursor? (n : Nat) (call : Invoke n) (cursor : Option IteratorCursor) (readValue : Bool) :
    Search (Run s (fun w => (cursor.elim (pure none) (fun c => iteratorStep (Machine.call n) c readValue) :
      M w (Option (Val × IteratorCursor))))) :=
  onCursor? cursor none fun c => iteratorStep? n call c readValue

/-- Array assignment acquires the same iterator as a binding but saves the original RHS. -/
def assignSource? (n : Nat) (call : Invoke n) (env : Env) (targets : List (Option Target)) (v : Val) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.val v) (.assignSource env targets))) := do
  (← acquire? n call v).then_ fun _ _ => blind_pure _

def assignElems? (n : Nat) (call : Invoke n) (env : Env) (targets : List (Option Target)) (source : Val)
    (cursor : Option IteratorCursor) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.assignElems env targets source cursor))) :=
  match targets, cursor with
  | [], none => return .ret ((.ret (.val source), []) : Next)
  | [], some c => do (← close? n call c (.ok source)).then_ fun _ _ => blind_pure _
  | none :: _, c => do (← stepCursor? n call c false).then_ fun _ _ => blind_pure _
  | some _ :: _, _ => Run.ofBlind fun _ => blind_pure _

def assignStep? (n : Nat) (call : Invoke n) (env : Env) (rest : List (Option Target)) (source : Val)
    (cursor : Option IteratorCursor) (ref : Ref) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.ref ref) (.assignStep env rest source cursor))) := do
  (← stepCursor? n call cursor true).then_ fun _ _ => blind_pure _

def bindElems? (n : Nat) (call : Invoke n) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (cursor : Option IteratorCursor) (rest : Option BindingPattern) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bindElems env kind elems cursor rest))) :=
  match elems with
  | [] => return .ret ((.bindRest env kind cursor rest, []) : Next)
  | pattern :: tail => do
    let step ← stepCursor? (s := s) n call cursor pattern.isSome
    step.then_ fun _ _ => by cases pattern <;> exact blind_pure _

def bindRest? (n : Nat) (call : Invoke n) (env : Env) (kind : DeclKind)
    (cursor : Option IteratorCursor) (rest : Option BindingPattern) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bindRest env kind cursor rest))) :=
  match cursor, rest with
  | none, none => return .ret ((.ret .unit, []) : Next)
  | some c, none => do (← close? n call c (.ok ())).then_ fun _ _ => blind_pure _
  | next, some _ => by
    cases next <;> refine compose (onCursor? _ [] (fun c => collect? n call n c _)) (fun vs {_} => ?_)
    all_goals exact do (← alloc? (arrayObject vs)).then_ fun _ _ => blind_pure _

def unwindElem? (n : Nat) (call : Invoke n) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (cursor : IteratorCursor) (rest : Option BindingPattern) (v : Val) :
    Search (Run s (fun w => unwind (Machine.hooks w n) v (.bindElemGuard env kind elems (some cursor) rest))) := do
  (← close? (α := Option IteratorCursor) n call cursor (.error v)).then_ fun _ _ => blind_pure _

end Debundle.Checker.Footprint
end
