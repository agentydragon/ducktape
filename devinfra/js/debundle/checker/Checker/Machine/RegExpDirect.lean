module

public import Checker.Machine.Construction
public import Checker.Machine.Prefix
public import Checker.Machine.LiteralBudget
public import Checker.Machine.Segments
import EsmSplit.CoreJS.Host.HostAdmission

public section

namespace Debundle.Checker.MachineRegExp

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

/-- Concatenating two primitive strings is a state-preserving pattern
expression. Keep this admitted source shape narrow: template interpolation
and identifier reads need their own evaluation evidence. -/
private theorem staticTextAdd {a b : JSString} (env : Env) (s : State w) :
    Evaluates s env (.binary .add (.str a) (.str b)) 5 (.str (a ++ b)) s := by
  intro k n
  let left : Evaluates s env (.str a) 1 (.str a) s := fun k n =>
    congrFun (literalStep (e := .str a) (v := .str a) rfl env k n) s
  let right : Evaluates s env (.str b) 1 (.str b) s := fun k n =>
    congrFun (literalStep (e := .str b) (v := .str b) rfl env k n) s
  rw [show n+5 = (n+1) + (1+1+2) by omega, Evaluates.operands left right .add k (n+1)]
  have operation : applyBinary (Machine.call n) .add (.str a) (.str b) s = .ok (.str (a ++ b)) s := by
    simp [applyBinary, objectAddition, binop, binopNumeric, toStr]
    rfl
  exact resumeValue operation k n

private theorem staticTextArguments {a b : JSString} (env : Env) (s : State w) (n : Nat) :
    Arguments s env [.binary .add (.str a) (.str b)] [.str (a ++ b)] (n+11) (n+1) := by
  intro k
  have args : SharedPrefix.Arguments s env [.binary .add (.str a) (.str b)]
      [.str (a ++ b)] 9 := SharedPrefix.Arguments.single rfl (staticTextAdd env s)
  rw [show n+11 = (n+2)+9 by omega]
  exact SharedPrefix.Arguments.at args k (n+2)

/-- The constructor proof for one statically concatenated string argument. -/
private theorem constructedStatic {a b : JSString} {data : RegExpData} (read : Native w)
    (valid : regexpConstructorData [.str (a ++ b)] = .ok data)
    (made : alloc (regexpObject data) s = .ok a₀ t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+16) (.expr env (.new (.prim (.globalRef "RegExp") [])
      [.binary .add (.str a) (.str b)]), k) s =
      Machine.run (n+1) (.ret (.val (.obj a₀)), k) t := by
  rw [evaluateNew read (by decide) (staticTextArguments env s n) (regexpConstruct valid n)]
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- Save the actual host read and constructor result, not a padded expression. -/
inductive Source (ps : List HostPromise) : Expr → RegExpData → Bool → Prop where
  | literal (data : RegExpData) : Source ps (.regexp data) data false
  | native {text : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → Native w)
      (valid : regexpConstructorData [.str text] = .ok data) :
      Source ps (.new (.prim (.globalRef "RegExp") []) [.str text]) data true
  | nativeStatic {a b : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → Native w)
      (valid : regexpConstructorData [.str (a ++ b)] = .ok data) :
      Source ps (.new (.prim (.globalRef "RegExp") []) [.binary .add (.str a) (.str b)]) data true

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
  | text {id : Nat} {env : Env} {x : Name} {text : JSString}
      (r : SharedPrefix.ResolvedWrite env x (.str text)) (value : r.source.Value s (.str text)) :
      Write ps s (id, .decl .const x (.str text), env) false
        {s.assign r.dest (.str text) with region := 0}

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
  | (id, .decl kind x (.new (.prim (.globalRef "RegExp") [])
      [.binary .add (.str a) (.str b)]), env) => do
    match h : regexpConstructorData [.str (a ++ b)] with
    | .error _ => none
    | .ok data => do
      let ⟨read⟩ ← native.get
      allocation? ps s id env kind x
        (.new (.prim (.globalRef "RegExp") []) [.binary .add (.str a) (.str b)]) data 16
        (.nativeStatic read h) (by
          intro w hw r t addr made k n
          exact constructedStatic (read w hw) h made env k n)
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

end Debundle.Checker.MachineRegExp
end
