module

public import EsmSplit.CoreJS.FuelBase
public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

/-! Monotonicity of ordinary and Proxy-aware property reads. -/

namespace CoreJS

variable {W : World}

private theorem getOrdinaryFromWith_le {call call' : Call W} (h : Call.le call call')
    (a : Addr) (base : Val) (k : PropertyKey) :
    getOrdinaryFromWith (fun x => x) call a base k ⊑
      getOrdinaryFromWith (fun x => x) call' a base k := by
  unfold getOrdinaryFromWith
  refine M.le_bind (M.le_refl _) ?_
  intro found
  cases found with
  | none => exact M.le_refl _
  | some property =>
    cases property with
    | data .. => exact M.le_refl _
    | accessor getter .. =>
      cases getter with
      | undef => exact M.le_refl _
      | _ => exact h _ _ _
    | named .. => exact M.le_refl _

private theorem getFromWithFuel_le {fuel : Nat} {call call' : Call W} (h : Call.le call call')
    (a : Addr) (base : Val) (k : PropertyKey) :
    getFromWithFuel fuel (fun x => x) call a base k ⊑ getFromWithFuel fuel (fun x => x) call' a base k := by
  induction fuel generalizing a base k with
  | zero =>
    change
      (do
        match ← inspectProxyLookup a k with
        | none => getOrdinaryFromWith (fun x => x) call a base k
        | some _ => unknown "Proxy get dispatch limit exceeded") ⊑
      (do
        match ← inspectProxyLookup a k with
        | none => getOrdinaryFromWith (fun x => x) call' a base k
        | some _ => unknown "Proxy get dispatch limit exceeded")
    refine M.le_bind (M.le_refl _) ?_
    intro found
    cases found with
    | none => exact getOrdinaryFromWith_le h _ _ _
    | some _ => exact M.le_refl _
  | succ fuel ih =>
    change
      (do
        match ← inspectProxyLookup a k with
        | none => getOrdinaryFromWith (fun x => x) call a base k
        | some proxy => do
          let trap ← getFromWithFuel fuel (fun x => x) call proxy.handler (.obj proxy.handler) (.str "get")
          match trap with
          | .null | .undef => getFromWithFuel fuel (fun x => x) call proxy.target base k
          | _ => do
            let result ← call trap (.obj proxy.handler) [.obj proxy.target, k.val, base]
            proxyCheckGet proxy.target k result) ⊑
      (do
        match ← inspectProxyLookup a k with
        | none => getOrdinaryFromWith (fun x => x) call' a base k
        | some proxy => do
          let trap ← getFromWithFuel fuel (fun x => x) call' proxy.handler (.obj proxy.handler) (.str "get")
          match trap with
          | .null | .undef => getFromWithFuel fuel (fun x => x) call' proxy.target base k
          | _ => do
            let result ← call' trap (.obj proxy.handler) [.obj proxy.target, k.val, base]
            proxyCheckGet proxy.target k result)
    refine M.le_bind (M.le_refl _) ?_
    intro found
    cases found with
    | none => exact getOrdinaryFromWith_le h _ _ _
    | some proxy =>
      refine M.le_bind (ih h proxy.handler (.obj proxy.handler) (.str "get")) ?_
      intro trap
      cases trap <;> first
      | exact ih h proxy.target base k
      | exact M.le_bind (h _ _ _) (fun _ => M.le_refl _)

theorem getFrom_le {call call' : Call W} (h : Call.le call call') (a : Addr) (base : Val)
    (k : PropertyKey) : getFrom call a base k ⊑ getFrom call' a base k := by
  exact getFromWithFuel_le (fuel := proxyGetDispatchLimit) h a base k

end CoreJS

end
