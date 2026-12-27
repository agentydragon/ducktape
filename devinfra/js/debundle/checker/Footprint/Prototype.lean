module

public import Checker.Footprint.Run

public section

/-! Footprints for prototype walks. The evaluator uses the size of the entire
heap as fuel. Two states that agree on a path need not have the same size,
but both contain at least as many objects as the path visits. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : Probe} {w : World} {α : Type}

private def addresses : List (Array Obj) → Nat → List Addr
  | [], _ => []
  | row :: rows, r => (List.range row.size).map (Addr.mk r) ++ addresses rows (r + 1)

private theorem addresses_length (rows : List (Array Obj)) (r : Nat) :
    (addresses rows r).length = (rows.map Array.size).sum := by
  induction rows generalizing r with
  | nil => rfl
  | cons row rows ih => simp [addresses, ih]

private theorem addresses_mem {rows : List (Array Obj)} {i j : Nat} {row : Array Obj}
    (found : rows[i]? = some row) (inside : j < row.size) (r : Nat) :
    Addr.mk (r + i) j ∈ addresses rows r := by
  induction rows generalizing i r with
  | nil => simp at found
  | cons head rows ih =>
    cases i with
    | zero =>
      simp at found
      subst head
      exact List.mem_append_left _ (List.mem_map_of_mem (List.mem_range.mpr inside))
    | succ i =>
      rw [addresses, Nat.add_succ, ← Nat.add_assoc, Nat.add_right_comm r i 1]
      exact List.mem_append_right _ (ih found _)

private theorem path_length {t : State w} {path : List Addr} (unique : path.Nodup)
    (present : ∀ a ∈ path, (t.objAt a).isSome = true) : path.length ≤ t.objectCount := by
  rw [State.objectCount, ← Array.foldl_toList, ← List.foldl_map (f := Array.size) (g := (· + ·)),
    ← List.sum_eq_foldl, ← addresses_length _ 0]
  apply unique.length_le_of_subset
  intro a member
  obtain ⟨o, here⟩ := Option.isSome_iff_exists.mp (present a member)
  obtain ⟨row, region, obj⟩ := Option.bind_eq_some_iff.mp here
  have found : t.heap.toList[a.region]? = some row := by simpa using region
  simpa using addresses_mem found (Array.getElem?_eq_some_iff.mp obj).1 0

private abbrev Test (α : Type) := ∀ {w : World}, State w → Addr → Obj → Option α

private structure Trace (s : Probe) (α : Type) where
  path : List Addr
  result : Option α
  unique : path.Nodup
  present : ∀ a ∈ path, (s.objAt a).isSome = true

private def finish (s : Probe) (result : Option α) : Option (Trace s α) :=
  some ⟨[], result, .nil, by simp⟩

/-- A missing object or a typed-array backing cannot certify a read. Keep
the path simple so its length also bounds the evaluator fuel needed. -/
private def record (s : Probe) (a : Addr) (k : Obj → Option (Trace s α)) : Option (Trace s α) :=
  match found : s.objAt a with
  | none => none
  | some o =>
    if o.integerView = none then
      match k o with
      | none => none
      | some tail =>
        if fresh : a ∉ tail.path then
          some ⟨a :: tail.path, tail.result, List.nodup_cons.mpr ⟨fresh, tail.unique⟩, by
            intro b member
            rcases List.mem_cons.mp member with rfl | mem
            · simp [found]
            · exact tail.present _ mem⟩
        else none
    else none

private def Correct (s : Probe) (test : Test α) (start : Option Addr) (trace : Trace s α) : Prop :=
  ∀ {w} (t : State w), Alike (trace.path.map Point.object) s.state t → ∀ n, trace.path.length ≤ n →
    start.bind (findOnPrototype t (test t) n) = trace.result

private theorem trace_correct (test : Test α)
    (same : ∀ {w} (t : State w) a (o : Obj), o.integerView = none → test t a o = test s.base a o)
    (fuel : Nat) (a : Addr) (trace : Trace s α)
    (observed : findOnPrototypeWith (record s) (test s.base) (finish s) none fuel a = some trace) :
    trace.path.length ≤ fuel ∧ Correct s test (some a) trace := by
  induction fuel generalizing a trace with
  | zero => simp [findOnPrototypeWith] at observed
  | succ fuel ih =>
    rw [findOnPrototypeWith, record] at observed
    split at observed
    · contradiction
    rename_i o found
    split at observed
    · rename_i plain
      split at observed
      · contradiction
      rename_i tail rest
      split at observed
      · cases observed
        have step : tail.path.length ≤ fuel ∧ ∀ {w} (t : State w), Alike (tail.path.map Point.object) s.state t →
            ∀ n, tail.path.length ≤ n → (match test t a o with
            | some v => some v
            | none => o.proto.bind (findOnPrototype t (test t) n)) = tail.result := by
          split at rest
          · rename_i v hit
            cases rest
            exact ⟨Nat.zero_le _, fun t _ _ _ => by rw [same t a o plain, hit]⟩
          · rename_i miss
            split at rest
            · rename_i stop
              cases rest
              exact ⟨Nat.zero_le _, fun t _ _ _ => by rw [same t a o plain, miss, stop]; rfl⟩
            · rename_i b next
              have more := ih b tail rest
              exact ⟨more.1, fun t agree n enough => by
                rw [same t a o plain, miss, next]
                exact more.2 t agree n enough⟩
        refine ⟨Nat.succ_le_succ step.1, fun t agree n enough => ?_⟩
        have here := (agree.object (a := a) (by simp)).trans ((s.state_objAt a).trans found)
        cases n with
        | zero => simp at enough
        | succ n =>
          simp only [Option.bind_some, findOnPrototype_succ, here]
          exact step.2 t (agree.mono fun _ mem => List.mem_cons_of_mem _ mem) n (Nat.le_of_succ_le_succ enough)
      · contradiction
    · contradiction

private structure Walk (s : Probe) (test : Test α) (start : Option Addr) extends Trace s α where
  correct : Correct s test start toTrace

private def walk? (s : Probe) (test : Test α)
    (same : ∀ {w} (t : State w) a (o : Obj), o.integerView = none → test t a o = test s.base a o)
    (start : Option Addr) : Search (Walk s test start) :=
  match start with
  | none => return ⟨⟨[], none, .nil, by simp⟩, fun _ _ _ _ => rfl⟩
  | some a => do
    let fuel ← get
    match observed : findOnPrototypeWith (record s) (test s.base) (finish s) none fuel a with
    | none => failure
    | some trace =>
      set (fuel - trace.path.length)
      return ⟨trace, (trace_correct test same fuel a trace observed).2⟩

private theorem Walk.eval {test : Test α} {start : Option Addr} (walk : Walk s test start)
    {t : State w} (agree : Alike (walk.path.map Point.object) s.state t) :
    start.bind (findOnPrototype t (test t) t.objectCount) = walk.result :=
  walk.correct t agree _ (path_length walk.unique fun a mem => by
    rw [agree.object (List.mem_map_of_mem mem), s.state_objAt]
    exact walk.present _ mem)

/-- After a numeric miss, OrdinarySet checks whether a typed array absorbed
the write. The walk refuses integer views and charges each visited object. -/
def composeMissingIndex (a : Addr) (k : PropertyKey) {g : ∀ w, Option Addr → M w α}
    (next : ∀ owner, Search (Run s (fun w => g w owner))) :
    Search (Run s (fun w => inspectMissingIntegerIndex a k >>= g w)) := do
  if canonical : (integerIndex k).isCanonical then
    let path ← walk? s (fun _ addr o => if o.integerView.isSome then some addr else none)
      (fun _ _ _ _ => rfl) (some a)
    let first : Run s (fun w => (inspectMissingIntegerIndex a k : M w (Option Addr))) :=
      ⟨path.path.map Point.object, [], .ok path.result, fun _ t _ agree => ⟨trivial, fun _ => by
        simp only [inspectMissingIntegerIndex, missingIntegerIndexOwner, canonical, ↓reduceIte]
        rw [← path.eval agree]
        rfl⟩⟩
    first.bind next
  else
    let first : Run s (fun w => (inspectMissingIntegerIndex a k : M w (Option Addr))) :=
      ⟨[], [], .ok none, fun _ _ _ _ => ⟨trivial, fun _ => by
        simp [inspectMissingIntegerIndex, missingIntegerIndexOwner, canonical]; rfl⟩⟩
    first.bind next

theorem propertyAt_plain {o : Obj} (plain : o.integerView = none) (k : PropertyKey)
    (t : State w) (u : State World.probe) : propertyAt t o k = propertyAt u o k := by
  simp only [propertyAt, plain]

structure Lookup (s : Probe) (a : Addr) (k : PropertyKey) where
  reads : List Point
  descriptor : Option Property
  correct : ∀ {w} (t : State w), Alike reads s.state t →
    proxyLookup t a k = none ∧ lookupProp a k t = .ok descriptor t

/-- Check precisely the three searches used by lookupProp, including the
guards that can stop before a descriptor is reached. -/
def lookup? (s : Probe) (a : Addr) (k : PropertyKey) : Search (Lookup s a k) := do
  let proxy ← walk? s (fun t => proxyLookupStep t k) (fun t _ _ h => by
    simp only [proxyLookupStep, propertyAt_plain h k t s.base]) (some a)
  let host ← walk? s (fun t => hostConstructorLookupStep t k) (fun t _ _ h => by
    simp only [hostConstructorLookupStep, propertyAt_plain h k t s.base]) (some a)
  let prop ← walk? s (fun t _ o => propertyAt t o k) (fun t _ _ h => propertyAt_plain h k t s.base)
    (some a)
  if ok : proxy.result.join = none ∧ host.result.getD false = false then
    match result : prop.result.getD (.known none) with
    | .known p =>
      return ⟨(proxy.path ++ host.path ++ prop.path).map Point.object, p, fun t agree => by
        have noProxy : proxyLookup t a k = none :=
          (congrArg Option.join (proxy.eval (t := t) (agree.mono fun _ mem => by simp [mem]))).trans ok.1
        have noHost : hostConstructorLookup t a k = false :=
          (congrArg (·.getD false) (host.eval (t := t) (agree.mono fun _ mem => by simp [mem]))).trans ok.2
        have found : findProp t t.objectCount a k = .known p :=
          (congrArg (·.getD (.known none)) (prop.eval (t := t) (agree.mono fun _ mem => by simp [mem]))).trans result
        exact ⟨noProxy, by simp only [lookupProp, noProxy, noHost, Bool.false_eq_true, ↓reduceIte, found]⟩⟩
    | _ => failure
  else failure

def hasProp? (key base : Val) : Search (Run s (fun w => (hasProp key base : M w Val))) :=
  match base with
  | .obj a => do
    (← Run.ofBlind (m := fun w => (toKey key : M w PropertyKey)) fun _ => blind_lift _).bind fun k => do
      let result ← lookup? _ a k
      return ⟨result.reads, [], .ok (.bool result.descriptor.isSome), fun _ t _ agree => ⟨trivial, fun _ => by
        rw [M.bind_apply, (result.correct t agree).2]; rfl⟩⟩
  | _ => failure

def walkPrototype? (target : Addr) (parent : Option Addr) :
    Search (Run s (fun w => (walkPrototype target parent : M w Bool))) := do
  let walk ← walk? s (fun _ => prototypeHit target) (fun _ _ _ _ => rfl) parent
  match result : walk.result with
  | some .proxy => failure
  | some .target =>
    return ⟨walk.path.map Point.object, [], .ok true, fun _ _ _ agree => ⟨trivial, fun _ => by
      rw [walkPrototype, (walk.eval agree).trans result]; rfl⟩⟩
  | none =>
    return ⟨walk.path.map Point.object, [], .ok false, fun _ _ _ agree => ⟨trivial, fun _ => by
      rw [walkPrototype, (walk.eval agree).trans result]; rfl⟩⟩

end Debundle.Checker.Footprint
end
