module

public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.LinkedBehavior

variable {display : Display} {s t : State World.probe}

theorem stringKey {a : JSString} {key : String} (hit : a.toString? = some key) :
    (toKey (.str a) : M w PropertyKey) = pure (.str key) := by
  unfold toKey
  simp only [toStr, pure_bind, hit]
  rfl

theorem wi_nonProxy (w : World) (a : Addr) :
    WorldIndependent w display (getNonProxyObj a) (getNonProxyObj a) := by
  intro s
  simp only [getNonProxyObj, linkState, State.objAt]
  split
  · split <;> rfl
  · rfl

/-- Class members write to a fresh constructor or prototype. At a root
address the host may seal the object, so probe success would not suffice. -/
theorem wi_defineOwn (w : World) (a : Addr) (k : PropertyKey) (desc : Desc)
    (own : a.region ≠ 0) :
    WorldIndependent w display (defineOwn a k desc) (defineOwn a k desc) := by
  unfold defineOwn defineOwnWith
  apply (wi_nonProxy w a).bind
  intro o
  split
  · exact fun _ => rfl
  split
  · exact fun _ => rfl
  split
  · exact fun _ => rfl
  apply (wi_lift w _).bind
  intro prop
  cases prop with
  | none => exact fun _ => rfl
  | some p =>
    simp only [writeObj_of_region own]
    exact fun _ => rfl

theorem wi_createData (w : World) (a : Addr) (k : PropertyKey) (v : Val)
    (own : a.region ≠ 0) :
    WorldIndependent w display (createData a k v) (createData a k v) :=
  wi_defineOwn w a k _ own

theorem defineOwn_from_probe {a : Addr} {k : PropertyKey} {desc : Desc} (own : a.region ≠ 0)
    (made : defineOwn a k desc s = .ok () t) (w : World) (d : Display) :
    defineOwn a k desc (linkState w d s) = .ok () (linkState w d t) := by
  rw [wi_defineOwn (display := d) w a k desc own s, made]
  rfl

theorem createData_from_probe {a : Addr} {k : PropertyKey} {v : Val} (own : a.region ≠ 0)
    (made : createData a k v s = .ok () t) (w : World) (d : Display) :
    createData a k v (linkState w d s) = .ok () (linkState w d t) :=
  defineOwn_from_probe own made w d

private theorem wi_classMethod (w : World) (env : Env) (home : Addr) (key : PropertyKey)
    (affix : String) (f : Func) :
    WorldIndependent w display (makeClassMethod env home key affix f)
      (makeClassMethod env home key affix f) := by
  unfold makeClassMethod
  split <;> first | exact wi_makeFunc w _ _ _ | exact fun _ => rfl

theorem defineMethod_from_probe {env : Env} {target home : Addr} {key : PropertyKey}
    {enumerable : Bool} {kind : Machine.MethodKind} {f : Func} (own : target.region ≠ 0)
    (made : Machine.defineMethod env target home key enumerable kind f s = .ok () t)
    (w : World) (d : Display) :
    Machine.defineMethod env target home key enumerable kind f (linkState w d s) =
      .ok () (linkState w d t) := by
  have independent : WorldIndependent w d (Machine.defineMethod env target home key enumerable kind f)
      (Machine.defineMethod env target home key enumerable kind f) := by
    unfold Machine.defineMethod
    apply (wi_classMethod w env home key _ f).bind
    intro closure
    exact wi_defineOwn w target key _ own
  rw [independent s, made]
  rfl

end CoreJS.LinkedBehavior

end
