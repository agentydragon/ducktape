module

public import Checker.Footprint.Prototype

public section

/-! Array binding and spread use the live native iterator. Its method,
cached next and early return all depend on mutable objects in the realm. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.Machine HostFree

variable {s : Probe}

private def readData? (n : Nat) (a : Addr) (key : String) :
    Search (Run s (fun w => (getProp (Machine.call n) (.obj a) (.str key) : M w Val))) := do
  let path ← lookup? s a (.str key)
  match found : path.descriptor with
  | some (.data v ..) =>
    return ⟨path.reads, [], .ok v, fun w t _ agree => ⟨trivial, fun _ => by
      obtain ⟨proxy, prop⟩ := path.correct t agree
      change getFrom (Machine.call n) a (.obj a) (.str key) t = _
      rw [getFrom_of_noProxy _ _ proxy]
      simp only [getOrdinaryFromWith, M.bind_apply, prop, found]
      rfl⟩⟩
  | none =>
    return ⟨path.reads, [], .ok .undef, fun w t _ agree => ⟨trivial, fun _ => by
      obtain ⟨proxy, prop⟩ := path.correct t agree
      change getFrom (Machine.call n) a (.obj a) (.str key) t = _
      rw [getFrom_of_noProxy _ _ proxy]
      simp only [getOrdinaryFromWith, M.bind_apply, prop, found]
      rfl⟩⟩
  | _ => failure

private def acquire? (n : Nat) (source : Val) :
    Search (Run s (fun w => (getIterator (Machine.call n) source : M w IteratorCursor))) := do
  match src : source with
  | .obj a =>
    let path ← lookup? s a (.symbol (.wellKnown .iterator))
    match method : path.descriptor, next : s.objAt arrayIteratorProto with
    | some (.data (.host "%Array.prototype.values%") ..), some o =>
      match own : o.props.lookup (.str "next") with
      | some (.data (.obj addr) ..) =>
        if ok : o.proxy = none ∧ (addr == arrayIteratorNextAddr) = true then
          return ⟨.object arrayIteratorProto :: path.reads, [], .ok (.array a 0), fun w t _ agree =>
            ⟨trivial, fun _ => by
              have here := agree.object (a := arrayIteratorProto) (by simp)
              rw [s.state_objAt, next] at here
              obtain ⟨proxy, prop⟩ := path.correct t (agree.mono fun _ h => List.mem_cons_of_mem _ h)
              have get : getProp (Machine.call n) (.obj a) (.symbol (.wellKnown .iterator)) t =
                  .ok (.host "%Array.prototype.values%") t := by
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
    | _, _ => failure
  | _ => failure

private def advance? (n : Nat) (cursor : IteratorCursor) (readValue : Bool) :
    Search (Run s (fun w => (iteratorStep (Machine.call n) cursor readValue :
      M w (Option (Val × IteratorCursor))))) :=
  match cursor with
  | .object .. => failure
  | .array a index => do
    tick
    (← readData? n a "length").bind fun
      | .num _ => do
        Run.branch (fun _ => return .ret none) fun _ => do
          (← readData? n a (toString index)).then_ fun _ _ => blind_pure _
      | _ => failure

private def collect? (n : Nat) : (fuel : Nat) → (cursor : IteratorCursor) → (s : Probe) →
    Search (Run s (fun w => (collectIterator (Machine.call n) fuel cursor : M w (List Val))))
  | 0, _, _ => failure
  | fuel+1, cursor, _ => do
    (← advance? n cursor true).bind fun
      | none => return .ret []
      | some (v, next) => do
        return (← (← collect? n fuel next _).then_
          (g := fun w vs => (pure (v :: vs) : M w (List Val))) fun _ _ => blind_pure _).cast
            fun _ _ _ _ => by simp only [map_eq_pure_bind]

def spread? (n : Nat) (env : Env) (es : List Expr) (v : Val) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.val v) (.argHead env true es))) := do
  let values ← (← acquire? (s := s) n v).bind
    (g := fun w cursor => (collectIterator (Machine.call n) n cursor : M w (List Val))) fun cursor =>
      collect? n n cursor _
  return (← values.then_ (g := fun w vs => (pure (.args env es, [.argTail vs]) : M w Next))
    fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl

/-- Both a short pattern and an abrupt binding must close the iterator.
A modified return method is outside the native fast path, even on a throw. -/
def close? {α : Type} (n : Nat) (cursor : IteratorCursor) (completion : Except Val α) :
    Search (Run s (fun w => (iteratorClose (Machine.call n) cursor completion : M w α))) :=
  match cursor with
  | .object .. => failure
  | .array a i => do
    let path ← lookup? s arrayIteratorProto (.str "return")
    if absent : (path.descriptor matches none | some (.data .undef ..) | some (.data .null ..)) then
      return ⟨path.reads, [], (match completion with | .ok v => .ok v | .error v => .throw v),
        fun w t _ agree => ⟨trivial, fun _ => by
          have ret : callIteratorReturn (Machine.call n) (.array a i) t = .ok none t := by
            simp only [callIteratorReturn, M.bind_apply, (path.correct t agree).2]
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

def arrayBind? (n : Nat) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (rest : Option BindingPattern) (v : Val) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bind env kind (.array elems rest) v))) := do
  return (← (← acquire? n v).then_
    (g := fun w cursor => (pure (.bindElems env kind elems (some cursor) rest, []) : M w Next))
    fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl

private def onCursor? {α : Type} (cursor : Option IteratorCursor) (done : α)
    {f : ∀ w, IteratorCursor → M w α} (active : ∀ c, Search (Run s (fun w => f w c))) :
    Search (Run s (fun w => cursor.elim (pure done) (f w))) :=
  match cursor with
  | none => return .ret done
  | some c => active c

private def stepCursor? (n : Nat) (cursor : Option IteratorCursor) (readValue : Bool) :
    Search (Run s (fun w => (cursor.elim (pure none) (fun c => iteratorStep (Machine.call n) c readValue) :
      M w (Option (Val × IteratorCursor))))) :=
  onCursor? cursor none fun c => advance? n c readValue

/-- Array assignment acquires the same iterator as a binding but saves the original RHS. -/
def assignSource? (n : Nat) (env : Env) (targets : List (Option Target)) (v : Val) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.val v) (.assignSource env targets))) := do
  return (← (← acquire? n v).then_
    (g := fun w cursor => (pure (.assignElems env targets v (some cursor), []) : M w Next))
    fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl

def assignElems? (n : Nat) (env : Env) (targets : List (Option Target)) (source : Val)
    (cursor : Option IteratorCursor) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.assignElems env targets source cursor))) :=
  match targets, cursor with
  | [], none => return .ret ((.ret (.val source), []) : Next)
  | [], some c => do (← close? n c (.ok source)).then_ fun _ _ => blind_pure _
  | none :: _, c => do (← stepCursor? n c false).then_ fun _ _ => blind_pure _
  | some _ :: _, _ => Run.ofBlind fun _ => blind_pure _

def assignStep? (n : Nat) (env : Env) (rest : List (Option Target)) (source : Val)
    (cursor : Option IteratorCursor) (ref : Ref) :
    Search (Run s (fun w => resume (Machine.hooks w n) (.ref ref) (.assignStep env rest source cursor))) := do
  return (← (← stepCursor? n cursor true).then_ (g := fun w result => (pure
    (.ret (.val ((result.map Prod.fst).getD .undef)),
      [.assignPut env ref, .assignRest env rest source (result.map Prod.snd)]) : M w Next))
    fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl

def bindElems? (n : Nat) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (cursor : Option IteratorCursor) (rest : Option BindingPattern) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bindElems env kind elems cursor rest))) :=
  match elems with
  | [] => return .ret ((.bindRest env kind cursor rest, []) : Next)
  | pattern :: tail => do
    let step ← stepCursor? (s := s) n cursor pattern.isSome
    step.then_ fun _ _ => by cases pattern <;> exact blind_pure _

def bindRest? (n : Nat) (env : Env) (kind : DeclKind)
    (cursor : Option IteratorCursor) (rest : Option BindingPattern) :
    Search (Run s (fun w => enter (Machine.hooks w n) (.bindRest env kind cursor rest))) :=
  match cursor, rest with
  | none, none => return .ret ((.ret .unit, []) : Next)
  | some c, none => do (← close? n c (.ok ())).then_ fun _ _ => blind_pure _
  | next, some p => do
    let values ← onCursor? (s := s) next []
      (f := fun w => (collectIterator (Machine.call n) n : IteratorCursor → M w (List Val)))
      fun c => collect? n n c _
    return (← values.bind (g := fun w vs => (do
      pure (.bind env kind p (.obj (← alloc (arrayObject vs))), []) : M w Next)) fun vs => do
      (← alloc? (arrayObject vs)).then_ fun _ _ => blind_pure _).cast fun _ _ _ _ => by cases next <;> rfl

def unwindElem? (n : Nat) (env : Env) (kind : DeclKind) (elems : List (Option BindingPattern))
    (cursor : IteratorCursor) (rest : Option BindingPattern) (v : Val) :
    Search (Run s (fun w => unwind (Machine.hooks w n) v (.bindElemGuard env kind elems (some cursor) rest))) := do
  (← close? (α := Option IteratorCursor) n cursor (.error v)).then_ fun _ _ => blind_pure _

end Debundle.Checker.Footprint
end
