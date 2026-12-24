module

public import Checker.Machine.ClassWorld
public import Checker.Machine.Declaration
public import Checker.Machine.LiteralBudget
public import Checker.Machine.LiteralObject
public import Checker.Machine.Projection
public import Checker.Machine.Region

public section

namespace Debundle.Checker.MachineObject

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World} {env : Env} {a : Addr} {s t : State w} {text : JSString}
    {key : String} {rhs : Expr} {v : Val}

/-- Enter the property, evaluate its name, and resume propKey. -/
private theorem keyStep {name : Expr} {nameCost : Nat} {value : Val}
    (read : MachineProjection.Reads s env name nameCost value)
    (hit : (toKey value : M w PropertyKey) = pure (.str key)) (a : Addr)
    (rhs : Expr) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run (n+1+nameCost+1) (.props env a (.init name rhs :: ps), k) s =
      Machine.run n (.expr env rhs, .propValue a (.str key) :: .propsRest env a ps :: k) s := by
  change Machine.run (n+1+nameCost) (.expr env name,
    .propKey env a (.init name rhs) :: .propsRest env a ps :: k) s = _
  rw [read]
  change ((Next.over (.propsRest env a ps :: k) <$> guarded (resume (hooks w n) (.val value)
    (.propKey env a (.init name rhs)))) >>= Machine.run n) s = _
  simp only [resume, Ret.val?, pure_bind, hit]
  rfl

/-- The write consumes one tick, and returning through propsRest another.
Even at the short bound the write must succeed before the machine can exhaust. -/
private theorem writeStep (made : createData a (.str key) v s = .ok () t)
    (env : Env) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run (n+1) (.ret (.val v), .propValue a (.str key) :: .propsRest env a ps :: k) s =
      Machine.run n (.ret .unit, .propsRest env a ps :: k) t := by
  change ((Next.over (.propsRest env a ps :: k) <$> guarded (do
    createData a (.str key) v
    give .unit)) >>= Machine.run n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- A function literal captures bindings without reading their values.
Its allocation must be visible when the property is defined. -/
private structure Value (s : State World.probe) (env : Env) (rhs : Expr) where
  cost : Nat
  result : Val
  next : State World.probe
  operand : ∀ w r, MachineRegion.Operand w r (fun _ => False) env rhs
  function : ∀ f, rhs = .func f → makeFunc env f f.display s = .ok result next
  step : ∀ w d k n, Machine.run (n+cost) (.expr env rhs, k) (linkState w d s) =
    Machine.run n (.ret (.val result), k) (linkState w d next)

private theorem fieldStep {name : Expr} {nameCost : Nat} {value : Val} {mid : State w} {cost : Nat}
    (nameRead : MachineProjection.Reads s env name nameCost value)
    (hit : (toKey value : M w PropertyKey) = pure (.str key))
    (read : ∀ k n, Machine.run (n+cost) (.expr env rhs, k) s = Machine.run n (.ret (.val v), k) mid)
    (made : createData a (.str key) v mid = .ok () t) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run n (.props env a (.init name rhs :: ps), k) s =
      if n < cost+1+nameCost+3 then .fuel else Machine.run (n-(cost+1+nameCost+3)) (.props env a ps, k) t := by
  have advance (m : Nat) : Machine.run (m+1+cost+1+nameCost+1) (.props env a (.init name rhs :: ps), k) s =
      Machine.run m (.ret .unit, .propsRest env a ps :: k) t := by
    rw [keyStep nameRead hit, read, writeStep made]
  by_cases low : n < cost+1+nameCost+3
  · rw [ite_eq_left low]
    have le := (Machine.Suspending.mono (W := w) n (0+1+cost+1+nameCost+1) (by omega)).run
      (.props env a (.init name rhs :: ps), k) s
    exact le.elim (fun h => h) (fun h => h.trans (advance 0))
  · rw [ite_eq_right low, show n = (n-(cost+1+nameCost+3))+1+1+cost+1+nameCost+1 by omega, advance]
    rw [show n-(cost+1+nameCost+3)+1+1+cost+1+nameCost+1-(cost+1+nameCost+3) = n-(cost+1+nameCost+3) by omega]
    rfl

theorem initStep {mid : State w} {cost : Nat} (hit : text.toString? = some key)
    (read : ∀ k n, Machine.run (n+cost) (.expr env rhs, k) s = Machine.run n (.ret (.val v), k) mid)
    (made : createData a (.str key) v mid = .ok () t) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run n (.props env a (.init (.str text) rhs :: ps), k) s =
      if n < cost+5 then .fuel else Machine.run (n-(cost+5)) (.props env a ps, k) t := by
  exact fieldStep (MachineProjection.Reads.literal (v := .str text) rfl) (stringKey hit) read made ps k n

/-- Both object expressions and declarations resume at the empty property
list. Before that point a short run exhausts its fuel. -/
theorem writesRun {ps : List PropDef} {cost : Nat} (writes : MachineLiteralObject.Writes a s ps t cost)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run n (.props env a ps,k) s =
      if n < cost then .fuel else Machine.run (n-cost) (.props env a [],k) t := by
  induction writes generalizing n with
  | nil => simp
  | @init _ _ _ _ _ _ _ rest decoded rhs made _ ih =>
    rw [initStep decoded (rhs.run _ env) made]
    by_cases short : n < rhs.cost+5
    · rw [ite_eq_left short, ite_eq_left (by omega)]
    rw [ite_eq_right short, ih, Nat.sub_sub]
    simp only [show n-(rhs.cost+5) < rest ↔ n < rhs.cost+5+rest by omega]

/-- The inner object returns to its enclosing property before the parent
can write it. Keep the allocated address, heap and exact continuation cost. -/
structure Nested (a : Addr) (s : State World.probe) (env : Env) (ps : List PropDef) where
  cost : Nat
  next : State World.probe
  operand : ∀ w r, MachineRegion.Fields w r (fun _ => False) env ps
  step : ∀ w d k n, Machine.run (n+cost) (.props env a ps, .objectDone a :: k) (linkState w d s) =
    Machine.run n (.ret (.val (.obj a)), k) (linkState w d next)

mutual
private def value? (s : State World.probe) (env : Env) : (rhs : Expr) → Option (Value s env rhs)
  | .obj ps => do
    match made : alloc { proto := some objectProto, props := [] } s with
    | .ok a t =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      let fields ← nested? a own t env ps
      return ⟨fields.cost+1, .obj a, fields.next,
        fun w r => MachineRegion.Operand.record (fields.operand w r), (by intro f eq; cases eq), by
        intro w d k n
        have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] } s
        rw [made, transportResult] at linked
        let enter : M w Next := do
          let addr ← alloc { proto := some objectProto, props := [] }
          pure (.props env addr ps, [.objectDone addr])
        change ((Next.over k <$> guarded enter) >>= Machine.run (n+fields.cost)) (linkState w d s) = _
        simp only [enter, map_eq_pure_bind, guarded, attempt, M.bind_apply, linked]
        exact fields.step w d k n⟩
    | _ => none
  | .func f =>
    match made : makeFunc env f f.display s with
    | .ok v t => some ⟨1, v, t, fun _ _ => MachineRegion.Operand.func f, by intro g h; cases h; exact made, by
        intro w d k n
        have linked := makeFunc_from_probe made w d
        change ((Next.over k <$> guarded (do
          give (.val (← makeFunc env f)))) >>= Machine.run n) (linkState w d s) = _
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, linked]
        rfl⟩
    | _ => none
  | rhs => do
    let v ← MachineLiteralBudget.plain? s rhs
    return ⟨v.cost, v.value, s, fun w r => v.operand w r env,
      fun f h => (v.notFunc f h).elim, fun w d => v.run (linkState w d s) env⟩

private def nested? (a : Addr) (own : a.region ≠ 0) (s : State World.probe) (env : Env) :
    (ps : List PropDef) → Option (Nested a s env ps)
  | [] => some ⟨2, s, fun _ _ => MachineRegion.Fields.nil, fun _ _ _ _ => rfl⟩
  | .init (.str text) rhs :: ps => do
    let ⟨key, decoded⟩ ← text.toString?.attach
    let v ← value? s env rhs
    match made : createData a (.str key) v.result v.next with
    | .ok () mid =>
      let rest ← nested? a own mid env ps
      return ⟨v.cost+5+rest.cost, rest.next, fun w r =>
        MachineRegion.Fields.init (MachineRegion.Operand.literal (v := .str text) rfl)
          (v.operand w r) (rest.operand w r), by
        intro w d k n
        rw [initStep decoded (v.step w d) (createData_from_probe own made w d),
          ite_eq_right (by omega), show n+(v.cost+5+rest.cost)-(v.cost+5) = n+rest.cost by omega]
        exact rest.step w d k n⟩
    | _ => none
  | _ => none
end

/-- Continue an object literal after an independently proved property. -/
def remaining? (a : Addr) (own : a.region ≠ 0) (s : State World.probe) (env : Env) (ps : List PropDef) :
    Option (Nested a s env ps) :=
  nested? a own s env ps

/-- The declaration publishes the finished object. A var declaration
needs an existing writable binding, checked after allocating the properties. -/
def publish? (s : State World.probe) (kind : DeclKind) (env : Env)
    (x : Name) (dest : Addr) (value : Val) (bound : env.vars.lookup x = some dest) :
    Option {u : Unit // ∀ w d,
      (if kind == .var then writeVar env x value else initVar env x value)
        (linkState w d s) = .ok u (linkState w d (s.assign dest value))} :=
  if mutable : kind == .var then
    match cell : s.cellAt dest with
    | some ⟨some old, true⟩ => some ⟨(), by
        intro w d
        rw [ite_eq_left mutable]
        have live : (linkState w d s).cellAt dest = some ⟨some old, true⟩ := cell
        exact SharedPrefix.writeLive bound live _⟩
    | _ => none
  else some ⟨(), by
      intro w d
      rw [ite_eq_right mutable]
      simp only [initVar, bound]
      rfl⟩

/-- Erased trace of the property writes and publication. Retain the exact
closure allocation when the right side is a function. -/
inductive Fields (kind : DeclKind) (env : Env) (x : Name) (a : Addr) :
    State World.probe → List PropDef → State World.probe → Prop where
  | done {s t : State World.probe} (written : ∀ w d,
      (if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a))
        (linkState w d s) = .ok () (linkState w d t)) : Fields kind env x a s [] t
  | init {s mid u t : State World.probe} {text : JSString} {key : String}
      {rhs : Expr} {v : Val} {ps : List PropDef}
      (hit : text.toString? = some key)
      (fn : ∀ f, rhs = .func f → makeFunc env f f.display s = .ok v mid)
      (made : createData a (.str key) v mid = .ok () u)
      (tail : Fields kind env x a u ps t) : Fields kind env x a s (.init (.str text) rhs :: ps) t

/-- A reached key may read earlier bindings. Only the literal mode can
supply the stronger read-free region and closure traces. -/
private structure Key (plain : Bool) (s : State World.probe) (env : Env) (name : Expr) where
  key : String
  value : Val
  cost : Nat
  read : ∀ w d, MachineProjection.Reads (linkState w d s) env name cost value
  convert : ∀ w, (toKey value : M w PropertyKey) = pure (.str key)
  literal : plain → ∃ text : JSString, name = .str text ∧ text.toString? = some key

private theorem convertKey {value : Val} (coerce : toStr value = .ok text)
    (decoded : text.toString? = some key) (w : World) : (toKey value : M w PropertyKey) = pure (.str key) := by
  change toStr value = pure text at coerce
  cases value <;> first
    | contradiction
    | (simp only [toKey, coerce, pure_bind, decoded]; rfl)

private def key? (plain : Bool) (s : State World.probe) (env : Env) : (name : Expr) → Option (Key plain s env name)
  | .str text => do
    let ⟨key, decoded⟩ ← text.toString?.attach
    return ⟨key, .str text, 1, fun _ _ => MachineProjection.Reads.literal rfl,
      fun _ => stringKey decoded, fun _ => ⟨text, rfl, decoded⟩⟩
  | name => do
    if literal : plain then none else
      if name matches .get .. then
        let path ← MachineProjection.path? (fun _ => True) s env name
        match hit : toStr path.value with
        | .ok text =>
          let ⟨key, decoded⟩ ← text.toString?.attach
          return ⟨key,path.value,MachineProjection.pathExtra name+1,
            fun w d => path.replay (linkState w d s) rfl (fun _ _ => rfl),
            convertKey hit decoded,fun h => (literal h).elim⟩
        | _ => none
      let source ← MachineProjection.intrinsic? [] s env name
      match hit : toStr source.value with
      | .ok text =>
        let ⟨key, decoded⟩ ← text.toString?.attach
        return ⟨key, source.value, source.cost, fun _ _ => source.derivation.read
          (by simp [StableIntrinsic.Worlds]) (fun _ _ => rfl),
          convertKey hit decoded, fun h => (literal h).elim⟩
      | _ => none

private def Checked (plain : Bool) (kind : DeclKind) (env : Env) (x : Name) (a : Addr)
    (s : State World.probe) (ps : List PropDef) (t : State World.probe) (cost : Nat) : Prop :=
  (plain → Fields kind env x a s ps t ∧ ∀ w r, MachineRegion.Fields w r (fun _ => False) env ps) ∧
  ∀ w d n, (Machine.run n (.props env a ps, [.objectDone a, .declStmt env kind x]) >>=
    Ret.flow?) (linkState w d s) =
    if n < cost then .fuel else .ok .normal (linkState w d t)

private theorem checkedWrites {plain : Bool} {kind : DeclKind} {x : Name} {ps : List PropDef}
    {s t u : State World.probe} {cost last : Nat} (own : a.region ≠ 0)
    (writes : MachineLiteralObject.Writes a s ps t cost)
    (done : Checked plain kind env x a t [] u last) :
    Checked plain kind env x a s ps u (cost+last) := by
  have linked (w : World) (d : Display) :
      MachineLiteralObject.Writes a (linkState w d s) ps (linkState w d t) cost := by
    clear done
    induction writes with
    | nil => exact .nil
    | init decoded rhs made _ ih => exact .init decoded rhs (createData_from_probe own made w d) ih
  constructor
  · intro literal
    clear linked
    induction writes with
    | nil => exact done.1 literal
    | init decoded rhs made _ ih =>
      exact ⟨.init decoded (fun f h => (rhs.notFunc f h).elim) made (ih done).1,
        fun w r => MachineRegion.Fields.init (MachineRegion.Operand.literal (v := .str _) rfl)
          (rhs.operand w r env) ((ih done).2 w r)⟩
  intro w d n
  rw [M.bind_apply, writesRun (linked w d)]
  by_cases short : n < cost
  · rw [ite_eq_left short, ite_eq_left (by omega)]
  rw [ite_eq_right short, ← M.bind_apply, done.2]
  simp only [show n-cost < last ↔ n < cost+last by omega]

/-- Check each write against the object left by the preceding property.
The empty tail consumes four ticks: props, objectDone, the declaration and return. -/
private def properties? (plain : Bool) (kind : DeclKind) (env : Env) (x : Name) (dest a : Addr)
    (bound : env.vars.lookup x = some dest) (own : a.region ≠ 0) (s : State World.probe) :
    (ps : List PropDef) → Option ((cost : Nat) × {t // Checked plain kind env x a s ps t cost})
  | [] => do
    let some ⟨_, written⟩ := publish? s kind env x dest (.obj a) bound | none
    return ⟨4, s.assign dest (.obj a), fun _ => ⟨.done written, fun _ _ => MachineRegion.Fields.nil⟩, by
      intro w d n
      match n with
      | 0 | 1 | 2 => rfl
      | k + 3 =>
        change ((Next.over [] <$> guarded (do
          if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a)
          give (.flow .normal))) >>= Machine.run k >>= Ret.flow?) (linkState w d s) = _
        have stored := written w d
        by_cases isVar : (kind == .var) = true
        · rw [ite_eq_left isVar] at stored ⊢
          simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
          cases k <;> rfl
        · rw [ite_eq_right isVar] at stored ⊢
          simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
          cases k <;> rfl⟩
  | .init name rhs :: ps => do
    let field ← key? plain s env name
    let value ← value? s env rhs
    match made : createData a (.str field.key) value.result value.next with
    | .ok () mid =>
      let ⟨cost, t, rest, tail⟩ ← properties? plain kind env x dest a bound own mid ps
      return ⟨value.cost+1+field.cost+3+cost, t, by
        intro literal
        obtain ⟨text, rfl, decoded⟩ := field.literal literal
        exact ⟨.init decoded value.function made (rest literal).1,
          fun w r => MachineRegion.Fields.init (MachineRegion.Operand.literal (v := .str text) rfl)
            (value.operand w r) ((rest literal).2 w r)⟩, by
        intro w d n
        have written := createData_from_probe own made w d
        rw [M.bind_apply, fieldStep (field.read w d) (field.convert w) (value.step w d) written]
        by_cases short : n < value.cost+1+field.cost+3
        · rw [ite_eq_left short, ite_eq_left (by omega)]
        rw [ite_eq_right short, ← M.bind_apply, tail]
        simp only [show n-(value.cost+1+field.cost+3) < cost ↔ n < value.cost+1+field.cost+3+cost by omega]⟩
    | _ => none
  | _ => none

/-- Allocate the finished record when the keys are distinct and the values
are closed. In both cases the certificate starts with an empty allocation
and the ordinary publication check runs on the final state. -/
private def freshProperties? (plain : Bool) (kind : DeclKind) (env : Env) (x : Name) (dest : Addr)
    (bound : env.vars.lookup x = some dest) (s : State World.probe) (ps : List PropDef) :
    Option ((cost : Nat) × {u // ∃ a t, alloc (MachineLiteralObject.ordinary []) s = .ok a t ∧
      a.region ≠ 0 ∧ Checked plain kind env x a t ps u cost}) := do
  let fields := MachineLiteralObject.check? s {} ps
  match made : alloc (MachineLiteralObject.ordinary ((fields.map (·.props)).getD [])) s with
  | .ok a mid =>
    let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
    match found : fields with
    | none =>
      let ⟨cost, u, done⟩ ← properties? plain kind env x dest a bound own mid ps
      return ⟨cost, u, a, mid, by simpa [found] using made, own, done⟩
    | some batch =>
      let ⟨last, u, done⟩ ← properties? plain kind env x dest a bound own mid []
      return ⟨batch.cost+last, u, by
        obtain ⟨start,hit,writes⟩ := batch.build [] (by simp [MachineLiteralObject.Covers]) own
          (show alloc (MachineLiteralObject.ordinary batch.props) s = .ok a mid by simpa [found] using made)
        exact ⟨a,start,hit,own,checkedWrites own writes done⟩⟩
  | _ => none

theorem objectRun {kind : DeclKind} {ps : List PropDef} {x : Name}
    (made : alloc { proto := some objectProto, props := [] } s = .ok a t) (n : Nat) :
    Machine.execStmt (n+2) env (.decl kind x (.obj ps)) s =
      (Machine.run n (.props env a ps, [.objectDone a, .declStmt env kind x]) >>= Ret.flow?) t := by
  let enter : M w Next := do
    let addr ← alloc { proto := some objectProto, props := [] }
    pure (.props env addr ps, [.objectDone addr])
  change ((Next.over [.declStmt env kind x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [enter, map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

inductive Publication (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | put {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {ps : List PropDef}
      {a : Addr} {t u : State World.probe}
      (made : alloc { proto := some objectProto, props := [] } {s with region := id+1} = .ok a t)
      (own : a.region ≠ 0) (fields : Fields kind env x a t ps u) :
      Publication s (id, .decl kind x (.obj ps), env) {u with region := 0}

/-- Two entry ticks, four plus the key and value costs per property and four for the final continuation. -/
private def object? (plain : Bool) (s : State World.probe) (id : Nat) (kind : DeclKind) (x : Name)
    (ps : List PropDef) (env : Env) : Option
      {b : MachineDeclaration.Budget s (id, .decl kind x (.obj ps), env) //
        plain → Publication s (id, .decl kind x (.obj ps), env) b.next ∧
          ∀ w, MachineRegion.Operand w (id+1) (fun _ => False) env (.obj ps)} := do
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    let ⟨cost, u, checked⟩ ← freshProperties? plain kind env x dest.val dest.property {s with region := id+1} ps
    return ⟨⟨cost + 2, {u with region := 0}, by
      obtain ⟨a,t,made,_,_,done⟩ := checked
      intro fuel w _ d
      match fuel with
      | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
      | n + 2 =>
        have linked := wi_alloc (display := d) w (MachineLiteralObject.ordinary [])
          {s with region := id+1}
        rw [made, transportResult] at linked
        have ran := objectRun (kind := kind) (env := env) (ps := ps) (x := x) linked n
        rw [done] at ran
        change Machine.execStmt (n+2) env (.decl kind x (.obj ps))
          {linkState w d s with region := id+1} = _ at ran
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
          modifyState, M.bind_apply, ran, show n+2 < cost + 2 ↔ n < cost by omega]
        by_cases low : n < cost <;> simp only [low, ↓reduceIte] <;> rfl⟩,
      by
        intro h
        obtain ⟨a,t,made,own,saved,_⟩ := checked
        exact ⟨.put made own (saved h).1, fun w => MachineRegion.Operand.record ((saved h).2 w (id+1))⟩⟩

def publication? (s : State World.probe) :
    (u : LinkedUnit) → Option {b : MachineDeclaration.Budget s u // Publication s u b.next}
  | (id, .decl kind x (.obj ps), env) => (object? true s id kind x ps env).map fun b => ⟨b.val, (b.property rfl).1⟩
  | _ => none

/-- Use the reached budget and operand proof collected by the publication walk. -/
def budget? (s : State World.probe) (id : Nat) (kind : DeclKind) (x : Name)
    (ps : List PropDef) (env : Env) : Option
      {_b : MachineDeclaration.Budget s (id, .decl kind x (.obj ps), env) //
        ∀ w, MachineRegion.Operand w (id+1) (fun _ => False) env (.obj ps)} :=
  (object? true s id kind x ps env).map fun b => ⟨b.val, (b.property rfl).2⟩

def check? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl kind x (.obj ps), env) => (object? false s id kind x ps env).map Subtype.val
  | _ => none

/-- The reader stores one closure; invoking it is not part of the row. -/
inductive Reader (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | stored {id : Nat} {x : Name} {env : Env} {text : JSString} {f : Func} {t : State World.probe}
      (saved : Publication s (id, .decl .var x (.obj [.init (.str text) (.func f)]), env) t) :
      Reader s (id, .decl .var x (.obj [.init (.str text) (.func f)]), env) t

def reader? (s : State World.probe) :
    (u : LinkedUnit) → Option {b : MachineDeclaration.Budget s u // Reader s u b.next}
  | (id, .decl .var x (.obj [.init (.str text) (.func f)]), env) => do
    let some dest := env.vars.lookup x | none
    guard ((s.cellAt dest).any fun b => b.value.isSome && b.mutable)
    let ⟨budget, saved⟩ ← publication? s (id, .decl .var x (.obj [.init (.str text) (.func f)]), env)
    return ⟨budget, .stored saved⟩
  | _ => none

end Debundle.Checker.MachineObject

end
