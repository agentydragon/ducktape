module

public import Operations.RecursiveSource

public section

namespace EsmSplit.Approaches.Operations.ImplicitSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

@[expose] def operands (n : Nat) (env : Env) (left right : Expr)
    (convert : Val → Val → M W Val) : M W Val := do
  let x ← evalExpr n env left
  convert x (← evalExpr n env right)

/-- The binary site consumes the same tick as evalExpr. Both operands
use stock evaluation. Only calls made during conversion get the reader. -/
@[expose] def binary (source : Option (View p tree)) (n : Nat) (env : Env) (op : BinOp)
    (left right : Expr) : M W Val :=
  operands n env left right (applyBinary (RecursiveSource.call source n) op)

theorem stock (n : Nat) (env : Env) (op : BinOp) (left right : Expr) :
    binary (W := W) (p := p) (tree := tree) none n env op left right =
      evalExpr (n + 1) env (.binary op left right) := by
  unfold binary
  rw [RecursiveSource.call_stock]
  rfl

theorem binary_le (source : Option (View p tree)) {n m : Nat} (le : n ≤ m)
    (env : Env) (op : BinOp) (left right : Expr) :
    binary (W := W) source n env op left right ⊑ binary source m env op left right := by
  have h := mono (W := W) n m le
  exact M.le_bind (h.expr env left) fun _ => M.le_bind (h.expr env right) fun _ =>
    applyBinary_le (RecursiveSource.call_le source n m le) _ _ _

theorem binary_frame {G r R cells A} (away : Away r R A)
    (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (roots : ∀ i, A (.obj ⟨0, i⟩)) (source : Option (View p tree))
    (n : Nat) (env : Env) (safe : Env.Safe A env) (op : BinOp) (left right : Expr) :
    ReachFrame G r R cells A (SafeVal A) (binary (W := W) source n env op left right) := by
  have h := evaluatorFramesIn W away fresh roots n
  exact (h.expr cells env left safe).bind fun x hx =>
    (h.expr cells env right safe).bind fun y hy =>
      reachFrame_applyBinary away (RecursiveSource.call_frame away fresh roots source n) op x y hx hy

/-- A resolved descriptor can certify the value for every dispatcher,
without evaluating a getter (even one that would return undefined). -/
@[expose] def Reads (a : Addr) (s : State W) (key : PropertyKey) (v : Val) : Prop :=
  ∀ call : Call W, getOrdinaryFromWith (fun x => x) call a (.obj a) key s = .ok v s

private theorem unchanged {a : Addr} {key : PropertyKey} {s t : State W} {prop}
    (h : lookupProp a key s = .ok prop t) : t = s := by
  unfold lookupProp at h
  split at h
  · contradiction
  split at h
  · contradiction
  split at h <;> cases h <;> rfl

def read? (a : Addr) (s : State W) (key : PropertyKey) : Option { v // Reads a s key v } :=
  match found : lookupProp a key s with
  | .ok none _ | .ok (some (.accessor .undef ..)) _ =>
    some ⟨.undef, by
      intro call
      simp only [getOrdinaryFromWith, M.bind_apply, found, unchanged found] <;> rfl⟩
  | .ok (some (.data v ..)) _ =>
    some ⟨v, by
      intro call
      simp only [getOrdinaryFromWith, M.bind_apply, found, unchanged found] <;> rfl⟩
  | _ => none

structure Standard (a : Addr) (s : State W) : Prop where
  hook : Reads a s (.symbol (.wellKnown .toPrimitive)) .undef
  value : Reads a s (.str "valueOf") (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf"))
  string : Reads a s (.str "toString") (.obj functionToString)

def standard? (a : Addr) (s : State W) : Option (PLift (Standard a s)) := do
  let ⟨.undef, hook⟩ ← read? a s (.symbol (.wellKnown .toPrimitive)) | none
  let ⟨.host name, value⟩ ← read? a s (.str "valueOf") | none
  let ⟨.obj method, string⟩ ← read? a s (.str "toString") | none
  if h : name = IntrinsicName.prototypeMethod "Object.prototype" "valueOf" then
    if m : method = functionToString then return ⟨hook, h ▸ value, m ▸ string⟩
    else none
  else none

variable (view : View p tree)

/-- Agreement is on the entire result, including stale or missing source. -/
theorem conversion_eq {a : Addr} {s : State W} (n : Nat) (h : Standard a s) :
    applyBinary (dispatchWith view (n + 1)) .add (.obj a) (.str "") s =
    applyBinary (RecursiveSource.call (some view) (n + 1)) .add (.obj a) (.str "") s := by
  have hook := h.hook
  have value := h.value
  have string := h.string
  unfold Reads at hook value string
  simp only [getOrdinaryFromWith, M.bind_apply] at hook value string
  simp only [applyBinary, objectAddition, beq_self_eq_true, Bool.true_or, Bool.and_true, ↓reduceIte,
    defaultPrimitive, ordinaryPrimitiveStep, getOrdinaryFromWith, M.bind_apply, hook, value, string,
    RecursiveSource.intrinsicWith]

/-- Decide only after both operands have run. A miss leaves the original
conversion in charge, including all getter and override effects. -/
def machine? (n : Nat) (op : BinOp) (x y : Val) (s : State W) :
    Option { r // r = applyBinary (RecursiveSource.call (some view) n) op x y s } :=
  match n, op, x, y with
  | n + 1, .add, .obj a, .str (.text "") => do
    let ⟨h⟩ ← standard? a s
    return ⟨applyBinary (dispatchWith view (n + 1)) .add (.obj a) (.str "") s, conversion_eq view n h⟩
  | _, _, _, _ => none

def convert (source : Option (View p tree)) (n : Nat) (op : BinOp) (x y : Val) : M W Val :=
  fun s =>
    match source with
    | none => applyBinary (RecursiveSource.call (p := p) (tree := tree) none n) op x y s
    | some v =>
      match machine? v n op x y s with
      | some result => result.val
      | none => applyBinary (RecursiveSource.call (some v) n) op x y s

def checked (source : Option (View p tree)) (n : Nat) (env : Env) (op : BinOp)
    (left right : Expr) : M W Val :=
  operands n env left right (convert source n op)

theorem checked_eq (source : Option (View p tree)) (n : Nat) (env : Env) (op : BinOp)
    (left right : Expr) :
    checked (W := W) source n env op left right = binary source n env op left right := by
  unfold checked binary
  congr 1
  funext x y s
  cases source with
  | none => rfl
  | some v =>
    simp only [convert]
    cases machine? v n op x y s with
    | none => rfl
    | some result => exact result.property

/-- For the ordinary path, each lookup starts in the state left by the
preceding one. The source read uses the receiver of the addition and the
heap *after* the final getter. No assumption about the method's code
identity or the closure's site is needed: successful dispatch proves both. -/
theorem ordinary_exact {n : Nat} {addr : Addr} {s h v t u : State World.probe} {method : Obj} {result : Val}
    (hook : getOrdinaryFromWith (fun x => x) (RecursiveSource.call (some view) (n+1))
      addr (.obj addr) (.symbol (.wellKnown .toPrimitive)) s = .ok .undef h)
    (value : getOrdinaryFromWith (fun x => x) (RecursiveSource.call (some view) (n+1))
      addr (.obj addr) (.str "valueOf") h =
        .ok (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) v)
    (string : getOrdinaryFromWith (fun x => x) (RecursiveSource.call (some view) (n+1))
      addr (.obj addr) (.str "toString") v = .ok (.obj functionToString) t)
    (found : getNonProxyObj functionToString t = .ok method t)
    (callable : method.code.isSome = true)
    (ok : applyBinary (RecursiveSource.call (some view) (n+1)) .add (.obj addr) (.str "") s =
      .ok result u) :
    u = t ∧ ∃ m receiver f closed fields, ∃ (k : Nat × Nat)
      (e : CallableSource.Evidence p.input p.initial p.final tree k.1 k.2),
      t.objAt functionToString = some m ∧ m.proxy = none ∧
      m.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      t.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ view.input.entries.lookup k = some e.text ∧ result = .str e.text := by
  simp only [getOrdinaryFromWith, M.bind_apply] at hook value string
  simp only [applyBinary, objectAddition, beq_self_eq_true, Bool.true_or, Bool.and_true, ↓reduceIte,
    defaultPrimitive, ordinaryPrimitiveStep, getOrdinaryFromWith, M.bind_apply, hook, value, string, found, callable,
    RecursiveSource.intrinsic] at ok
  cases read : dispatch view (n+1) (.obj functionToString) (.obj addr) [] t <;>
    rw [read] at ok <;> try contradiction
  obtain ⟨same, m, receiver, f, closed, fields, k, e, live, plain, code, obj, regular, body,
    kind, site, row, text⟩ := dispatch_exact view read
  rw [same, text] at ok
  change Res.ok (Val.str (.text (e.text ++ ""))) t = _ at ok
  rw [String.append_empty] at ok
  cases ok
  exact ⟨rfl, m, receiver, f, closed, fields, k, e, live, plain, code, obj, regular, body, kind, site, row, rfl⟩

end EsmSplit.Approaches.Operations.ImplicitSource

end
