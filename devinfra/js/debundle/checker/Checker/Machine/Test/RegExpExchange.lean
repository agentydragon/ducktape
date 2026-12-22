module

public import Checker.Machine.Object
public import Checker.Machine.Exchange
public import Checker.Machine.RegExp

public section

namespace Debundle.Checker.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

/- Independent, oriented exchange certificates for differential tests. -/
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
  | (id, .decl .const x (.str text), env) => do
    let r ← SharedPrefix.resolve? env x (.str text)
    guard (s.cellAt r.dest == some ⟨none, false⟩)
    let ⟨b, realized⟩ ← MachineDeclaration.lexicalBudget? s id (kind := .const) (by decide) r
    return ⟨⟨b.threshold, b.next, fun fuel w _ => b.run fuel w trivial⟩, false, by
      obtain ⟨_, v, value, post⟩ := realized
      have valueText : v = .str text := by
        cases source : r.source with
        | literal literal hit =>
          rw [source] at value
          change literal = v at value
          have literalText : .str text = literal := by
            simpa only [Expr.literalValue?, Option.some.injEq] using hit
          exact Eq.symm (literalText.trans value)
      subst v
      change Write ps s _ false b.next
      rw [post]
      exact .text r value⟩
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

/-- Exchange a literal across a constructor and the object that captures
a reader. Save the reached writes for the independent evaluator audit. -/
structure ReaderSwap (ps : List HostPromise) (M : Middle) (s : State World.probe)
    (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b c x y z l m r q t, us = [a,b,c] ∧ vs = [x,y,z] ∧
    MachineObject.Reader s a l ∧ M l b m ∧ Write ps m c false t ∧
    Write ps s x false r ∧ MachineObject.Reader r y q ∧ M q z t
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

variable {ps : List HostPromise} {s : State World.probe} {a b c : LinkedUnit}

private abbrev RowBudget (ps : List HostPromise) :=
  MachineDeclaration.BudgetFor (HostPromise.Worlds ps)

private def worldBudget (reader : MachineDeclaration.Budget s a) : RowBudget ps s a :=
  ⟨reader.threshold, reader.next, fun fuel w _ => reader.run fuel w trivial⟩

/-- Move only the literal, one exchange at a time, preserving captures
and checking the actual destination in both orders. -/
def readerSwap? (ps : List HostPromise) (M : Middle) (resolve : NativeRead ps → Resolve ps M)
    (s : State World.probe) : (us vs : List LinkedUnit) → Thunk (Option (List Nat)) →
    Option (PLift (ReaderSwap ps M s us vs))
  | [a,b,c], [x,y,z], plan => do
    guard (a.id != b.id && a.id != c.id && b.id != c.id && owned s a && owned s b && owned s c)
    let ⟨reader, first⟩ ← MachineObject.reader? s a
    -- Share only the effective binding. Every row still resolves its
    -- own expression and destination in the state reached by this order.
    let native := nativeRead ps
    let ⟨call, mid⟩ ← resolve native (some (a.id+1)) (some (c.id+1)) reader.next b
    let lit ← pivot? ps native b call.next c
    let .isTrue literal := (inferInstance : Decidable (lit.native = false)) | none
    guard (plan.get == some [1,0])
    let .ok _ := MachineExchange.checkOrdered [c,a,b] [x,y,z] | none
    let moved ← pivot? ps native b s x
    let .isTrue literal' := (inferInstance : Decidable (moved.native = false)) | none
    let ⟨again, next⟩ ← MachineObject.reader? moved.budget.next y
    let ⟨last, finalCall⟩ ← resolve native none none again.next z
    let left := MachinePrefix.PrefixBudgetFor.prepend (worldBudget reader) (MachinePrefix.pair call lit.budget)
    let right := MachinePrefix.PrefixBudgetFor.prepend moved.budget (MachinePrefix.pair (worldBudget again) last)
    let ⟨same, runs⟩ ← MachinePrefix.compareBudgets? left right
    return ⟨⟨⟨a,b,c,x,y,z,reader.next,call.next,moved.budget.next,again.next,left.next,rfl,rfl,
      first,mid,literal ▸ lit.write,literal' ▸ moved.write,next,same.symm ▸ finalCall⟩,
      fun w hw d n => runs w hw d (n+2)⟩⟩
  | _, _, _ => none

/-- A failed middle check at every reached state rules out the exchange,
independently of what the reader captured. -/
theorem readerSwap_missing (ps : List HostPromise) (M : Middle) (resolve : NativeRead ps → Resolve ps M)
    (s : State World.probe) (reader middle pivot a b c : LinkedUnit) (plan : Thunk (Option (List Nat)))
    (missing : ∀ t, resolve (nativeRead ps) (some (reader.id+1)) (some (pivot.id+1)) t middle = none) :
    readerSwap? ps M resolve s [reader,middle,pivot] [a,b,c] plan = none := by
  simp [readerSwap?, missing]

abbrev DirectReader (ps : List HostPromise) :=
  ReaderSwap ps (fun r u t => Write ps r u true t)

def directReader? (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (PLift (DirectReader ps s us vs)) :=
  readerSwap? ps (fun r u t => Write ps r u true t) (fun read _ _ r u => do
    let row ← directWith? ps read r u
    let .isTrue native := (inferInstance : Decidable (row.native = true)) | none
    return ⟨row.budget, native ▸ row.write⟩) s us vs plan

/-- The reached reader write cannot restore an excluded constructor.
The refusal is independent of the candidate captures and the proposed script. -/
theorem directReader_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (s : State World.probe)
    (id : Nat) (x : Name) (text : JSString) (env : Env)
    (reader pivot a b c : LinkedUnit) (plan : Thunk (Option (List Nat))) :
    directReader? (HostPromise.withoutReads written ps).1 s
      [reader, (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env), pivot]
      [a,b,c] plan = none := by
  have missing := fun r => direct_after_write ps hit r id x text env
  unfold direct? at missing
  simp [directReader?, readerSwap?, missing]

abbrev FactoryReader (ps : List HostPromise) := ReaderSwap ps (FactoryWrite ps)

def factoryReader? (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (PLift (FactoryReader ps s us vs)) :=
  readerSwap? ps (FactoryWrite ps) (resolveFactoryWith? ps s) s us vs plan

/-- The call precedes the local pivot.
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
    let lit ← pivot? ps native a call.next b
    let .isTrue literal := (inferInstance : Decidable (lit.native = false)) | none
    guard (plan.get == some [0])
    let .ok _ := MachineExchange.checkOrdered [b,a] [c,d] | none
    let moved ← pivot? ps native a s c
    let .isTrue literal' := (inferInstance : Decidable (moved.native = false)) | none
    let ⟨last, finalCall⟩ ← resolveFactoryWith? ps s native none none moved.budget.next d
    let left := MachinePrefix.pair call lit.budget
    let right := MachinePrefix.pair moved.budget last
    let ⟨same, runs⟩ ← MachinePrefix.compareBudgets? left right
    return ⟨⟨⟨a,b,c,d,call.next,moved.budget.next,left.next,rfl,rfl,first,
      literal ▸ lit.write, literal' ▸ moved.write, same.symm ▸ finalCall⟩,
      fun w hw display n => runs w hw display (n+2)⟩⟩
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

end Debundle.Checker.MachineRegExp

end
