module

public import Operations.MachineConstruction
public import Operations.MachineCapture
public import Operations.MachinePrefix
public import Operations.MachineSegments
import EsmSplit.CoreJS.HostAdmission

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineConstruction

variable {w : World} {s t : State w} {a : Addr} {data : RegExpData}

/-- Both forms return the allocated object to the pending declaration.
The constructor first resolves its callee and evaluates one argument. -/
private theorem constructed {text : JSString} (read : Native w)
    (valid : regexpConstructorData [.str text] = .ok data)
    (made : alloc (regexpObject data) s = .ok a t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+12) (.expr env (.new (.prim (.globalRef "RegExp") []) [.str text]), k) s =
      Machine.run (n+1) (.ret (.val (.obj a)), k) t := by
  have args : Arguments s env [.str text] [.str text] (n+7) (n+1) := fun _ => rfl
  rw [evaluateNew read (by decide) args (regexpConstruct valid n)]
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

private theorem literal (made : alloc (regexpObject data) s = .ok a t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+2) (.expr env (.regexp data), k) s =
      Machine.run (n+1) (.ret (.val (.obj a)), k) t := by
  change ((Next.over k <$> guarded (do give (.val (.obj (← alloc (regexpObject data)))))) >>=
    Machine.run (n+1)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- The last write needs a live mutable cell in the allocated state.
At the immediately smaller budget it writes but cannot finish the return. -/
private theorem boundary {env : Env} {x : Name} {e : Expr} {dest : Addr} {old : Val}
    (bound : env.vars.lookup x = some dest) (live : t.cellAt dest = some ⟨some old, true⟩)
    (v : Val) (cost n : Nat)
    (step : ∀ k, Machine.run (n+cost) (.expr env e, k) s =
      Machine.run (n+1) (.ret (.val v), k) t) :
    Machine.execStmt (n+cost+1) env (.decl .var x e) s =
      if n = 0 then .fuel else .ok .normal (t.assign dest v) := by
  have write : writeVar env x v t = .ok () (t.assign dest v) := by
    simp only [writeVar, bound, M.bind_apply, getState, live]
    rfl
  change (Machine.run (n+cost) (.expr env e, [.declStmt env .var x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, step, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
    Machine.run n >>= Ret.flow?) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  cases n <;> rfl

/-- Save the actual host read and constructor result, not a padded expression. -/
inductive Source (ps : List HostPromise) : Expr → RegExpData → Bool → Prop where
  | literal (data : RegExpData) : Source ps (.regexp data) data false
  | native {text : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → Native w)
      (valid : regexpConstructorData [.str text] = .ok data) :
      Source ps (.new (.prim (.globalRef "RegExp") []) [.str text]) data true

/-- One allocation in the row's own region followed by the write
to the actual linked var cell. Retain the state between the two. -/
inductive Write (ps : List HostPromise) (s : State World.probe) :
    LinkedUnit → Bool → State World.probe → Prop where
  | put {id : Nat} {env : Env} {x : Name} {e : Expr} {data : RegExpData} {native : Bool}
      {dest a : Addr} {old : Val} {t : State World.probe}
      (source : Source ps e data native) (bound : env.vars.lookup x = some dest)
      (made : alloc (regexpObject data) {s with region := id+1} = .ok a t)
      (live : t.cellAt dest = some ⟨some old, true⟩) :
      Write ps s (id, .decl .var x e, env) native {t.assign dest (.obj a) with region := 0}

structure Direct (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) where
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u
  native : Bool
  write : Write ps s u native budget.next

private def allocation? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (e : Expr) (data : RegExpData) (cost : Nat)
    {native : Bool} (source : Source ps e data native)
    (step : ∀ {w : World}, HostPromise.Worlds ps w → ∀ {r t : State w} {a : Addr},
      alloc (regexpObject data) r = .ok a t → ∀ k n,
        Machine.run (n+cost) (.expr env e, k) r = Machine.run (n+1) (.ret (.val (.obj a)), k) t) :
    Option (Direct ps s (id, .decl .var x e, env)) := do
  let some dest := (env.vars.lookup x).attach | none
  match made : alloc (regexpObject data) {s with region := id+1} with
  | .ok a t =>
    match live : t.cellAt dest.val with
    | some ⟨some old, true⟩ =>
      return ⟨⟨cost+2, {t.assign dest.val (.obj a) with region := 0}, by
        intro fuel w hw d
        have linked := wi_alloc (display := d) w (regexpObject data) {s with region := id+1}
        rw [made, transportResult] at linked
        have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+cost+1) env (.decl .var x e))
            (linkState w d s) = if n = 0 then .fuel
              else .ok .normal (linkState w d {t.assign dest.val (.obj a) with region := 0}) := by
          have one := boundary (s := {linkState w d s with region := id+1})
            (t := linkState w d t) (old := old) (e := e)
            dest.property (by exact live) (.obj a) cost n (fun k => step hw linked k n)
          simp only [CoreJS.inRegion, modifyState, M.bind_apply, one]
          cases n <;> rfl
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
        by_cases low : fuel < cost+2
        · rw [ite_eq_left low]
          have small := run 0
          rw [ite_eq_left rfl] at small
          exact Machine.Suspending.unitStep_fuel_of_le (by omega) small
        · rw [ite_eq_right low, show fuel = fuel - (cost+1) + cost + 1 by omega, run,
            ite_eq_right (by omega)]⟩, native, .put source dest.property made live⟩
    | _ => none
  | _ => none

abbrev NativeRead (ps : List HostPromise) :=
  Thunk (Option (PLift (∀ w, HostPromise.Worlds ps w → Native w)))

def nativeRead (ps : List HostPromise) : NativeRead ps :=
  Thunk.mk fun _ => HostPromise.observedBinding? ps "RegExp" IntrinsicName.regExp

theorem nativeRead_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) :
    (nativeRead (HostPromise.withoutReads written ps).1).get = none :=
  HostPromise.observedBinding_after_write ps "RegExp" IntrinsicName.regExp hit

/-- Require a read guaranteed by the effective promises for the global
constructor. A literal never looks up the global binding. -/
def directWith? (ps : List HostPromise) (native : NativeRead ps) (s : State World.probe) :
    (u : LinkedUnit) → Option (Direct ps s u)
  | (id, .decl .var x (.regexp data), env) =>
    allocation? ps s id env x (.regexp data) data 2 (.literal data) (by
      intro w _ r t a made k n
      exact literal made env k n)
  | (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env) => do
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => do
      let ⟨read⟩ ← native.get
      allocation? ps s id env x (.new (.prim (.globalRef "RegExp") []) [.str text]) data 12
        (.native read h) (by
          intro w hw r t a made k n
          exact constructed (read w hw) h made env k n)
  | _ => none

@[expose] def direct? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option (Direct ps s u) :=
  directWith? ps (nativeRead ps) s u

/-- An earlier write to RegExp rules out the native constructor at
every reached state, even if another observation table names it. -/
theorem direct_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x : Name) (text : JSString) (env : Env) :
    direct? (HostPromise.withoutReads written ps).1 s
      (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env) = none := by
  unfold direct?
  rw [directWith?]
  split
  · rfl
  · rw [nativeRead_after_write ps hit]
    rfl

/-- One native constructor and one literal, in either order. -/
inductive Writes (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → State World.probe → Prop where
  | pair {a b : LinkedUnit} {mid t : State World.probe} {first second : Bool}
      (left : Write ps s a first mid) (right : Write ps mid b second t)
      (different : first ≠ second) : Writes ps s [a,b] t

structure DirectSwap (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ t, Writes ps s us t ∧ Writes ps s vs t
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

private def pair? (ps : List HostPromise) (native : NativeRead ps)
    (s : State World.probe) (a b : LinkedUnit) :
    Option {budget : MachineCapture.PairBudget ps s a b // Writes ps s [a,b] budget.next} := do
  let first ← directWith? ps native s a
  let second ← directWith? ps native first.budget.next b
  if different : first.native ≠ second.native then
    return ⟨MachineCapture.pair first.budget second.budget, .pair first.write second.write different⟩
  else none

/-- Keep the locality and region bounds of the projected independence
rule. The machine additionally checks each allocation and live write. -/
def owned (s : State World.probe) : LinkedUnit → Bool
  | (id, .decl .var x _, env) =>
    id+1 < s.heap.size && id+1 < s.cells.size &&
      (env.vars.lookup x).any (fun dest => dest.region == id+1)
  | _ => false

/-- Only the original adjacent exchange qualifies. A changed initializer,
redirected capture or different proposed script stays with the fallback. -/
def directSwap? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Thunk (Option (List Nat)) → Option (PLift (DirectSwap ps s us vs))
  | [a,b], [c,d], plan => do
    guard (a.id != b.id && owned s a && owned s b)
    -- Only the effective host read is shared. Both orders must still
    -- verify the descriptor, allocation and destination at each reached state.
    let native := nativeRead ps
    let ⟨left, before⟩ ← pair? ps native s a b
    guard (plan.get == some [0])
    let .ok _ := MachineExchange.checkOrdered [b,a] [c,d] | none
    let ⟨right, after⟩ ← pair? ps native s c d
    let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨⟨⟨left.next, before, same.symm ▸ after⟩, by
      intro w hw display n
      rw [left.run _ w hw display, right.run _ w hw display, cost, same]⟩⟩
  | _, _, _ => none

/-- A valid partner cannot rescue a stale constructor by running first.
This also covers proposals that redirect the destination in the target. -/
theorem directSwap_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x : Name) (text : JSString) (env : Env)
    (other c d : LinkedUnit) (plan : Thunk (Option (List Nat))) :
    let ctor : LinkedUnit := (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env)
    let check := directSwap? (HostPromise.withoutReads written ps).1 s
    check [ctor,other] [c,d] plan = none ∧ check [other,ctor] [c,d] plan = none := by
  have missing := fun r => direct_after_write ps hit r id x text env
  unfold direct? at missing
  dsimp only
  constructor
  · simp [directSwap?, pair?, missing]
  · simp [directSwap?, pair?, missing]

end EsmSplit.Approaches.Operations.MachineRegExp

end
