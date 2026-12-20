module

public import Operations.Machine.Construction
public import Operations.Machine.Exchange
public import Operations.Machine.Prefix
public import Operations.Machine.LiteralBudget
public import Operations.Machine.Segments
import EsmSplit.CoreJS.Host.HostAdmission

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineConstruction

variable {w : World} {s t : State w} {a : Addr} {data : RegExpData}

/-- Resolve the constructor and evaluate one argument before allocation. -/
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

/-- Save the actual host read and constructor result, not a padded expression. -/
inductive Source (ps : List HostPromise) : Expr → RegExpData → Bool → Prop where
  | literal (data : RegExpData) : Source ps (.regexp data) data false
  | native {text : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → Native w)
      (valid : regexpConstructorData [.str text] = .ok data) :
      Source ps (.new (.prim (.globalRef "RegExp") []) [.str text]) data true

/-- Capture a write to the actual linked cell. For a RegExp retain the
allocation state; a scalar peer writes directly into its fresh binding. -/
inductive Write (ps : List HostPromise) (s : State World.probe) :
    LinkedUnit → Bool → State World.probe → Prop where
  | put {id : Nat} {env : Env} {x : Name} {e : Expr} {data : RegExpData} {native : Bool}
      {dest a : Addr} {kind : DeclKind} {t : State World.probe}
      (source : Source ps e data native) (bound : env.vars.lookup x = some dest)
      (made : alloc (regexpObject data) {s with region := id+1} = .ok a t)
      (target : MachineLiteralBudget.Destination t dest kind) :
      Write ps s (id, .decl kind x e, env) native {t.assign dest (.obj a) with region := 0}
  | scalar {id : Nat} {env : Env} {x : Name} {n : Float} {v : Val}
      (r : SharedPrefix.ResolvedWrite env x (.num n)) (value : r.source.Value s v) :
      Write ps s (id, .decl .const x (.num n), env) false {s.assign r.dest v with region := 0}

  | marker {u : LinkedUnit} (b : MachineDeclaration.Budget s u)
      (shape : match u.stmt with
        | .decl .var _ (.num _) | .decl .var _ (.obj _) => True
        | _ => False) : Write ps s u false b.next

structure Direct (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) where
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u
  native : Bool
  write : Write ps s u native budget.next

private def allocation? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (kind : DeclKind) (x : Name) (e : Expr) (data : RegExpData) (cost : Nat)
    {native : Bool} (source : Source ps e data native)
    (step : ∀ {w : World}, HostPromise.Worlds ps w → ∀ {r t : State w} {a : Addr},
      alloc (regexpObject data) r = .ok a t → ∀ k n,
        Machine.run (n+cost) (.expr env e, k) r = Machine.run (n+1) (.ret (.val (.obj a)), k) t) :
    Option (Direct ps s (id, .decl kind x e, env)) := do
  let some dest := (env.vars.lookup x).attach | none
  match made : alloc (regexpObject data) {s with region := id+1} with
  | .ok a t =>
    let target? : Option (PLift (MachineLiteralBudget.Destination t dest.val kind)) :=
      match kind, live : t.cellAt dest.val with
      | .var, some ⟨some _, true⟩ => some ⟨.mutable live⟩
      | .const, some ⟨none, false⟩ => some ⟨.constant live⟩
      | .let_, some ⟨none, true⟩ => some ⟨.localLet live⟩
      | _, _ => none
    let ⟨target⟩ ← target?
    return ⟨MachineLiteralBudget.allocated dest.property made target cost step, native, .put source dest.property made target⟩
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
  | (id, .decl kind x (.regexp data), env) =>
    allocation? ps s id env kind x (.regexp data) data 2 (.literal data) (by
      intro w _ r t a made k n
      exact MachineLiteralBudget.regexp made env k n)
  | (id, .decl kind x (.new (.prim (.globalRef "RegExp") []) [.str text]), env) => do
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => do
      let ⟨read⟩ ← native.get
      allocation? ps s id env kind x (.new (.prim (.globalRef "RegExp") []) [.str text]) data 12
        (.native read h) (by
          intro w hw r t a made k n
          exact constructed (read w hw) h made env k n)
  | _ => none

/-- A factory can also cross an ordinary numeric or object declaration.
Check its actual write in each order with no native spread assumption. -/
def pivot? (ps : List HostPromise) (native : NativeRead ps) (middle : LinkedUnit)
    (s : State World.probe) (u : LinkedUnit) : Option (Direct ps s u) := do
  if middle.stmt matches .decl .var _ (.call ..) then
    match h : u.stmt with
    | .decl .var _ (.num _) | .decl .var _ (.obj _) =>
      let b ← MachinePrefix.ordinary? false s u
      return ⟨⟨b.threshold, b.next, fun n w _ => b.run n w trivial⟩, false, .marker b (by rw [h]; trivial)⟩
    | _ => pure ()
  directWith? ps native s u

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

/-- One native constructor and one literal or marker, in either order. -/
inductive Writes (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → State World.probe → Prop where
  | pair {a b : LinkedUnit} {mid t : State World.probe} {first second : Bool}
      (left : Write ps s a first mid) (right : Write ps mid b second t)
      (different : first ≠ second) : Writes ps s [a,b] t

structure DirectSwap (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ t, Writes ps s us t ∧ Writes ps s vs t
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

/-- Only the direct two-row exchange accepts a numeric marker. The
other row must be a native constructor, checked in its reached state. -/
private def directOrMarker? (ps : List HostPromise) (native : NativeRead ps) (s : State World.probe) :
    (u : LinkedUnit) → Option (Direct ps s u)
  | (id, .decl .const x (.num n), env) => do
    let r ← SharedPrefix.resolve? env x (.num n)
    guard (s.cellAt r.dest == some ⟨none, false⟩)
    let ⟨b, realized⟩ ← MachineDeclaration.lexicalBudget? s id (kind := .const) (by decide) r
    return ⟨⟨b.threshold, b.next, fun fuel w _ => b.run fuel w trivial⟩, false, by
      obtain ⟨_, v, value, post⟩ := realized
      change Write ps s _ false b.next
      rw [post]
      exact .scalar r value⟩
  | u => directWith? ps native s u

private def pair? (ps : List HostPromise) (native : NativeRead ps)
    (s : State World.probe) (a b : LinkedUnit) :
    Option {budget : MachinePrefix.PrefixBudgetFor (HostPromise.Worlds ps) s [a,b] // Writes ps s [a,b] budget.next} := do
  let first ← directOrMarker? ps native s a
  let second ← directOrMarker? ps native first.budget.next b
  if different : first.native ≠ second.native then
    return ⟨MachinePrefix.pair first.budget second.budget, .pair first.write second.write different⟩
  else none

/-- Keep the locality and region bounds of the projected independence
rule. The machine additionally checks each allocation and live write. -/
def owned (s : State World.probe) : LinkedUnit → Bool
  | (id, .decl _ x _, env) =>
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
    let ⟨same, runs⟩ ← MachinePrefix.compareBudgets? left right
    return ⟨⟨⟨left.next, before, same.symm ▸ after⟩,
      fun w hw display n => runs w hw display (n+2)⟩⟩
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
  have missing (r : State World.probe) :
      directOrMarker? (HostPromise.withoutReads written ps).1
        (nativeRead (HostPromise.withoutReads written ps).1) r
        (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env) = none :=
    direct_after_write ps hit r id x text env
  dsimp only
  constructor
  · simp [directSwap?, pair?, missing]
  · simp [directSwap?, pair?, missing]

end EsmSplit.Approaches.Operations.MachineRegExp

end
