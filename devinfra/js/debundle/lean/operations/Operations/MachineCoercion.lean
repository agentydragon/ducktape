module

public import Operations.LiveClosureSource
public import EsmSplit.CoreJS.Runtime.EvalOps

public section

namespace EsmSplit.Approaches.Operations.ImplicitSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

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

/-- Plain descriptors take the same path for any dispatcher that agrees
on the final intrinsic call. Preserve the whole result, including stops. -/
theorem Standard.conversion {a : Addr} {s : State W} (h : Standard a s) (n : Nat) (call : Call W)
    (intrinsic : call (.obj functionToString) (.obj a) [] =
      dispatchWith view (n+1) (.obj functionToString) (.obj a) []) :
    applyBinary (dispatchWith view (n+1)) .add (.obj a) (.str "") s =
      applyBinary call .add (.obj a) (.str "") s := by
  have hook := h.hook
  have value := h.value
  have string := h.string
  unfold Reads at hook value string
  simp only [getOrdinaryFromWith, M.bind_apply] at hook value string
  simp only [applyBinary, objectAddition, beq_self_eq_true, Bool.true_or, Bool.and_true, ↓reduceIte,
    defaultPrimitive, ordinaryPrimitiveStep, getOrdinaryFromWith, M.bind_apply, hook, value, string,
    intrinsic]

/-- Inspect the heap only after both operands have run. A miss leaves
the caller's conversion in charge of all getter and override effects. -/
@[expose] def machine? (n : Nat) (op : BinOp) (x y : Val) (s : State W) :
    Option { r : Res W Val // ∀ call : Call W,
      (∀ a, call (.obj functionToString) (.obj a) [] =
        dispatchWith view n (.obj functionToString) (.obj a) []) →
      r = applyBinary call op x y s } :=
  match n, op, x, y with
  | n + 1, .add, .obj a, .str (.text "") => do
    let ⟨h⟩ ← standard? a s
    return ⟨applyBinary (dispatchWith view (n + 1)) .add (.obj a) (.str "") s,
      fun call agrees => Standard.conversion view h n call (agrees a)⟩
  | _, _, _, _ => none

/-- For the ordinary path, each lookup starts in the state left by the
preceding one. The source read uses the receiver of the addition and the
heap *after* the final getter. No assumption about the method's code
identity or the closure's site is needed: successful dispatch proves both. -/
theorem ordinary_exactWith {n : Nat} {addr : Addr} {s h v t u : State W} {method : Obj} {result : Val}
    {call : Call W} (intrinsic : call (.obj functionToString) (.obj addr) [] =
      dispatchWith view (n+1) (.obj functionToString) (.obj addr) [])
    (hook : getOrdinaryFromWith (fun x => x) call
      addr (.obj addr) (.symbol (.wellKnown .toPrimitive)) s = .ok .undef h)
    (value : getOrdinaryFromWith (fun x => x) call
      addr (.obj addr) (.str "valueOf") h =
        .ok (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) v)
    (string : getOrdinaryFromWith (fun x => x) call
      addr (.obj addr) (.str "toString") v = .ok (.obj functionToString) t)
    (found : getNonProxyObj functionToString t = .ok method t)
    (callable : method.code.isSome = true)
    (ok : applyBinary call .add (.obj addr) (.str "") s =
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
    intrinsic] at ok
  cases read : dispatchWith (W := W) view (n+1) (.obj functionToString) (.obj addr) [] t <;>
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
