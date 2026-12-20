module

public import EsmSplit.CoreJS.IntrinsicName
public import EsmSplit.CoreJS.Request.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallableOrigin

open CoreJS

/-- The caller must exclude proxies before inspecting the object's code.
Only an ordinary closure can supply a source site. -/
def site? (o : Obj) : Option (Nat × Nat) := do
  let some (.closure f ..) := o.code | none
  if f.kind = .normal then f.sourceSite else none

theorem site_closure {o : Obj} {key} (site : site? o = some key) :
    ∃ f env fields, o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some key := by
  cases h : o.code with
  | none => simp [site?, h] at site
  | some code =>
    cases code <;> simp [site?, h] at site
    case closure f env fields => exact ⟨f, env, fields, rfl, site⟩

def intrinsic (o : Obj) : Bool :=
  match o.code with
  | some (.host name) => name == IntrinsicName.functionPrototypeToString
  | _ => false

theorem intrinsic_iff {o : Obj} :
    intrinsic o = true ↔ o.code = some (.host IntrinsicName.functionPrototypeToString) := by
  cases h : o.code with
  | none => simp [intrinsic, h]
  | some code => cases code <;> simp [intrinsic, h]

variable {W : World} {s t : State W} {addr : Addr}

/-- Resolve the site in the heap at the point of invocation. Read the
intrinsic first so a changed method stops before inspecting the receiver.
This operation has no source text and cannot authorize an answer. -/
def lookup (addr : Addr) : M W (Nat × Nat) := do
  if intrinsic (← getNonProxyObj functionToString) then
    let some key := site? (← getNonProxyObj addr) | unknown "unverified ordinary callable source"
    return key
  else unknown "unverified Function.prototype.toString"

theorem lookup_ok {key} (ok : lookup addr s = .ok key t) :
    t = s ∧ ∃ method receiver f closed fields,
      s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      s.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧ f.sourceSite = some key := by
  unfold lookup at ok
  obtain ⟨method, u, hm, rest⟩ := bind_ok ok
  obtain ⟨found, plain, rfl⟩ := getNonProxyObj_ok hm
  split at rest
  case isFalse => contradiction
  rename_i auth
  obtain ⟨receiver, v, hr, result⟩ := bind_ok rest
  obtain ⟨live, ordinary, rfl⟩ := getNonProxyObj_ok hr
  cases site : site? receiver with
  | none => simp [site, unknown] at result
  | some k =>
    simp [site, pure] at result
    obtain ⟨f, closed, fields, code, kind, origin⟩ := site_closure site
    exact ⟨result.2.symm, method, receiver, f, closed, fields, found, plain, intrinsic_iff.mp auth,
      live, ordinary, code, kind, origin.trans (congrArg some result.1)⟩

theorem lookup_of_closure {method receiver f closed fields key}
    (found : s.objAt functionToString = some method) (plain : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (live : s.objAt addr = some receiver) (ordinary : receiver.proxy = none)
    (closure : receiver.code = some (.closure f closed fields))
    (kind : f.kind = .normal) (site : f.sourceSite = some key) :
    lookup addr s = .ok key s := by
  simp [lookup, getNonProxyObj, M.bind_apply, found, plain, intrinsic, code,
    live, ordinary, site?, closure, kind, site, pure]

theorem lookup_frame {G r R cells A} (away : Away r R A)
    (hc : SafeVal A (.obj functionToString)) (ht : SafeVal A (.obj addr)) :
    ReachFrame G r R cells A (fun _ => True) (lookup addr : M W _) := by
  unfold lookup
  apply (reachFrame_getNonProxyObj away (safeVal_obj.mp hc)).bind
  intro method _
  split
  case isFalse => exact reachFrame_unknown _ _ _ _ _ _
  apply (reachFrame_getNonProxyObj away (safeVal_obj.mp ht)).bind
  intro receiver _
  split
  · exact reachFrame_pure _ _ _ _ _ trivial
  · exact reachFrame_unknown _ _ _ _ _ _

end EsmSplit.Approaches.Operations.CallableOrigin

end
