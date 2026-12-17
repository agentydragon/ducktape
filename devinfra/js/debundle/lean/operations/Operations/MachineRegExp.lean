module

public import Operations.MachineConstruction
public import Operations.MachineIntrinsicBudget
public import Operations.MachinePrefix
public import Operations.MachineRegExpDirect
public import Operations.MachineRegExpReader
public import Operations.MachineSegments

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineConstruction

/-- Record the resolved call, including the reached closure, parameter
cell, allocated result and destination. No evaluator is used here. -/
inductive FactoryWrite (ps : List HostPromise) (s : State World.probe) :
    LinkedUnit → State World.probe → Prop where
  | call {id : Nat} {env : Env} {x f : Name} {text : JSString} {data : RegExpData}
      {dest src a arg addr : Addr} {old : Val} {mutable : Bool} {o : Obj}
      {label : DisplayName} {self : Bool} {p : Name} {site : Option (Nat × Nat)}
      {closed : Env} {t u : State World.probe}
      (native : ∀ w, HostPromise.Worlds ps w → Native w)
      (valid : regexpConstructorData [.str text] = .ok data)
      (destination : env.vars.lookup x = some dest)
      (source : env.vars.lookup f = some src)
      (cell : s.cellAt src = some ⟨some (.obj a), mutable⟩)
      (found : s.objAt a = some o) (plain : o.proxy = none)
      (code : o.code = some (.closure (RegExpFactory.factory label self p site) closed []))
      (noArgs : "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)])
      (noTarget : newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)])
      (made : newCell ⟨some (.str text), true⟩ {s with region := id+1} = .ok arg t)
      (allocated : alloc (regexpObject data) t = .ok addr u)
      (live : u.cellAt dest = some ⟨some old, true⟩) :
      FactoryWrite ps s (id, .decl .var x (.call (.var f) [.str text]), env)
        {u.assign dest (.obj addr) with region := 0}

private abbrev Factory (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :=
  {budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u //
    FactoryWrite ps s u budget.next}

/-- Read the current binding and its actual heap object. A syntactically
matching function declaration alone cannot justify invoking it. -/
private def factory? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x f : Name) (text : JSString) (data : RegExpData)
    (valid : regexpConstructorData [.str text] = .ok data)
    (native : ∀ w, HostPromise.Worlds ps w → Native w)
    (ready : State World.probe) (readerRegion pivotRegion : Option Nat) :
    Option (Factory ps s
      (id, .decl .var x (.call (.var f) [.str text]), env)) := do
  let some dest := (env.vars.lookup x).attach | none
  let some src := (env.vars.lookup f).attach | none
  match cell : s.cellAt src.val with
  | some ⟨some (.obj a), mutable⟩ =>
    -- The old exchange rule requires the destination to be writable
    -- before the parameter cell is allocated. A later live cell could be that parameter.
    guard (readerRegion.all fun r => src.val.region != r && a.region != r)
    guard (pivotRegion.all fun r => src.val.region != r && a.region != r &&
      (ready.cellAt dest.val).any fun binding => binding.value.isSome && binding.mutable)
    let some obj := (s.objAt a).attach | none
    match plain : obj.val.proxy, code : obj.val.code with
    | none, some (.closure (.mk label .normal self [p] [.ret
        (.new (.prim (.globalRef "RegExp") []) [.var y])] site) closed []) =>
      if safe : y = p ∧ "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)] ∧
          newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)] then
        match made : newCell ⟨some (.str text), true⟩ {s with region := id+1} with
        | .ok arg t =>
          match allocated : alloc (regexpObject data) t with
          | .ok addr u =>
            match live : u.cellAt dest.val with
            | some ⟨some old, true⟩ =>
              return ⟨⟨27, {u.assign dest.val (.obj addr) with region := 0}, by
                intro fuel w hw d
                obtain ⟨rfl, noArgs, noTarget⟩ := safe
                let start := {linkState w d s with region := id+1}
                have entry : readVar env f start = .ok (.obj a) start := by
                  have loaded : start.cellAt src.val = some ⟨some (.obj a), mutable⟩ := cell
                  simp only [readVar, src.property, getState, M.bind_apply, loaded]
                  rfl
                have found : start.objAt a = some obj.val := obj.property
                have bound := wi_newCell (display := d) w ⟨some (.str text), true⟩ {s with region := id+1}
                rw [made, transportResult] at bound
                have built := wi_alloc (display := d) w (regexpObject data) t
                rw [allocated, transportResult] at built
                change newCell ⟨some (.str text), true⟩ start = .ok arg (linkState w d t) at bound
                have writable : (linkState w d u).cellAt dest.val = some ⟨some old, true⟩ := live
                simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
                by_cases low : fuel < 27
                · rw [ite_eq_left low]
                  have out := callDeclFuel (native w hw) valid noArgs noTarget found plain code
                    entry x bound built
                  have short : CoreJS.inRegion id
                      (Machine.execStmt 26 env (.decl .var x (.call (.var f) [.str text])))
                      (linkState w d s) = .fuel := by
                    unfold start at out
                    simp only [CoreJS.inRegion, modifyState, M.bind_apply, out]
                  exact Machine.Suspending.unitStep_fuel_of_le (by omega) short
                rw [ite_eq_right low]
                obtain ⟨n, rfl⟩ : ∃ n, fuel = n+27 := ⟨fuel-27, by omega⟩
                have done := callDecl (native w hw) valid noArgs noTarget found plain code entry x n
                have result : RegExpFactory.allocate text data start =
                    .ok (.obj addr) (linkState w d u) := by
                  simp only [RegExpFactory.allocate, M.bind_apply, bound, built]
                  rfl
                simp only [store, M.bind_apply, result, SharedPrefix.writeLive dest.property writable] at done
                unfold start at done
                simp only [CoreJS.inRegion, modifyState, M.bind_apply, done]
                rfl⟩, by
                  obtain ⟨rfl, noArgs, noTarget⟩ := safe
                  exact .call native valid dest.property src.property cell obj.property plain code
                    noArgs noTarget made allocated live⟩
            | _ => none
          | _ => none
        | _ => none
      else none
    | _, _ => none
  | _ => none

/-- A reader preceding the call and a literal moving ahead of it must
both preserve the callee cell and object. Check the destination at entry,
then resolve the live closure and parameter allocation at the reached state. -/
private def resolveFactoryWith? (ps : List HostPromise) (ready : State World.probe) (native : NativeRead ps)
    (readerRegion pivotRegion : Option Nat)
    (s : State World.probe) : (u : LinkedUnit) →
    Option {b : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u // FactoryWrite ps s u b.next}
  | (id, .decl .var x (.call (.var f) [.str text]), env) => do
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => do
      let ⟨read⟩ ← native.get
      factory? ps s id env x f text data h read ready readerRegion pivotRegion
  | _ => none

def resolveFactory? (ps : List HostPromise) (ready : State World.probe) : Resolve ps (FactoryWrite ps) :=
  resolveFactoryWith? ps ready (nativeRead ps)

/-- A source write rules out a factory certificate even if an earlier
reader left a callable object in the reached state. The entry state and
both crossed regions are arbitrary. -/
theorem resolveFactory_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (ready s : State World.probe)
    (readerRegion pivotRegion : Option Nat) (id : Nat) (x f : Name) (text : JSString) (env : Env) :
    resolveFactory? (HostPromise.withoutReads written ps).1 ready readerRegion pivotRegion s
      (id, .decl .var x (.call (.var f) [.str text]), env) = none := by
  unfold resolveFactory?
  rw [resolveFactoryWith?]
  split
  · rfl
  · rw [nativeRead_after_write ps hit]
    rfl

abbrev FactoryReader (ps : List HostPromise) := ReaderSwap ps (FactoryWrite ps)

def factoryReader? (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (PLift (FactoryReader ps s us vs)) :=
  readerSwap? ps (FactoryWrite ps) (resolveFactoryWith? ps s) s us vs plan

private def row? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u)
  | (id, .funDecl fn, env) =>
    some ⟨2, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 | _+2 => rfl⟩
  | (id, .decl .var x (.call (.var f) [.str text]), env) =>
    (resolveFactory? ps s none none s (id, .decl .var x (.call (.var f) [.str text]), env)).map fun row => row.val
  | u => (direct? ps s u).map fun row => row.budget

/-- As in RegExpFactory.check?, the call precedes the local pivot.
The pivot must leave both the callee binding and the closure untouched. -/
structure FactorySwap (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b c d l r t, us = [a,b] ∧ vs = [c,d] ∧
    FactoryWrite ps s a l ∧ Write ps l b false t ∧ Write ps s c false r ∧ FactoryWrite ps r d t
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

def factorySwap? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Thunk (Option (List Nat)) → Option (PLift (FactorySwap ps s us vs))
  | [a,b], [c,d], plan => do
    guard (a.id != b.id && owned s a && owned s b)
    let native := nativeRead ps
    let ⟨call, first⟩ ← resolveFactoryWith? ps s native none (some (b.id+1)) s a
    let lit ← directWith? ps native call.next b
    let .isTrue literal := (inferInstance : Decidable (lit.native = false)) | none
    guard (plan.get == some [0])
    let .ok _ := MachineExchange.checkOrdered [b,a] [c,d] | none
    let moved ← directWith? ps native s c
    let .isTrue literal' := (inferInstance : Decidable (moved.native = false)) | none
    let ⟨last, finalCall⟩ ← resolveFactoryWith? ps s native none none moved.budget.next d
    let left := MachineCapture.pair call lit.budget
    let right := MachineCapture.pair moved.budget last
    let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨⟨⟨a,b,c,d,call.next,moved.budget.next,left.next,rfl,rfl,first,
      literal ▸ lit.write, literal' ▸ moved.write, same.symm ▸ finalCall⟩, by
      intro w hw display n
      rw [left.run _ w hw display, right.run _ w hw display, cost, same]⟩⟩
  | _, _, _ => none

/-- No pivot, reached reader, candidate schedule or script can turn a
filtered constructor observation into a factory exchange certificate. -/
theorem factorySwap_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x f : Name) (text : JSString) (env : Env)
    (pivot a b : LinkedUnit) (plan : Thunk (Option (List Nat))) :
    factorySwap? (HostPromise.withoutReads written ps).1 s
      [(id, .decl .var x (.call (.var f) [.str text]), env), pivot] [a,b] plan = none := by
  have missing := fun r pivotRegion t =>
    resolveFactory_after_write ps hit s t r pivotRegion id x f text env
  unfold resolveFactory? at missing
  simp [factorySwap?, missing]

theorem factoryReader_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x f : Name) (text : JSString) (env : Env)
    (reader pivot a b c : LinkedUnit) (plan : Thunk (Option (List Nat))) :
    factoryReader? (HostPromise.withoutReads written ps).1 s
      [reader, (id, .decl .var x (.call (.var f) [.str text]), env), pivot] [a,b,c] plan = none := by
  unfold factoryReader?
  apply readerSwap_missing
  intro t
  exact resolveFactory_after_write ps hit s t _ _ id x f text env

private structure Budget (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, HostPromise.Worlds ps w → ∀ d,
    Machine.runUnits fuel us (linkState w d s) =
      if fuel < threshold then .fuel else .ok () (linkState w d next)

private def singleton? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option (Budget ps s [u]) := do
  if let some first := row? ps s u then
    return ⟨first.threshold, first.next, by
      intro fuel w hw d
      rw [MachinePrefix.runCons u [] (first.run fuel w hw d)]
      rfl⟩
  let ordinary ← MachinePrefix.prefixBudget? s [u] false
  return ⟨ordinary.threshold, ordinary.next, fun fuel w _ => ordinary.run fuel w⟩

/-- Other initializers still need the ordinary budget proof at the
reached state. No array iterator assumption is introduced here. -/
private def budget? (ps : List HostPromise) (s : State World.probe) :
    (us : List LinkedUnit) → Option (Budget ps s us)
  | [] => some ⟨0, s, by intro fuel w _ d; rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl⟩
  | u :: us => do
    let first ← singleton? ps s u
    let rest ← budget? ps first.next us
    return ⟨max first.threshold rest.threshold, rest.next, by
      intro fuel w hw d
      rw [← List.singleton_append, MachineExchange.append, M.bind_apply, first.run fuel w hw d]
      by_cases h : fuel < first.threshold
      · rw [ite_eq_left h, ite_eq_left (show fuel < max first.threshold rest.threshold by omega)]
      rw [ite_eq_right h]
      simp only [show (fuel < max first.threshold rest.threshold) ↔ fuel < rest.threshold by omega]
      exact rest.run fuel w hw d⟩

def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s))) := do
  guard (us.any fun u => match u.stmt with
    | .decl .var _ (.call (.var _) [.str _]) => true
    | .decl .var _ (.new (.prim (.globalRef "RegExp") []) [.str _]) => true
    | _ => false)
  let left ← budget? ps s us
  let right ← budget? ps s vs
  let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
  let ⟨same⟩ ← StateMatch.probe left.next right.next
  return ⟨by
    intro w hw d n
    rw [left.run _ w hw d, right.run _ w hw d, cost, same]⟩

end EsmSplit.Approaches.Operations.MachineRegExp

end
