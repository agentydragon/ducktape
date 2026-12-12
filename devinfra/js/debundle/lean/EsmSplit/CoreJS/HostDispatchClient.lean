module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.HostDispatch
public import EsmSplit.CoreJS.ThrowingRegistration

@[expose] public section

namespace CoreJS.HoistedFunctionLink

open RetainedCallback ThrowingRegistration

/-- In this protocol, registration saves the reader and throws before the
initializer writes its result. From the same throw state, the host can recall
the reader before and after the owner writes the captured cell. This assumes
a reached initializer and a live capture, with no browser scheduling claim. -/
theorem OrderedLinks.registerReader {source candidate : Program} {display : Display}
    {n id : Nat} {c : OpenCall host} {s : State host} {a cell : Addr} {o : Obj} {closed writer : Env}
    (proof : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 2) id c s)
    (callee : c.callee = .host "register") (args : c.args = [.obj a])
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell) (target : writer.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some (.bool false), true⟩) :
    ∃ (t : State host) (k : Nat), let next := t.assign cell (.bool true)
      runProgram host display (n + 4) source = .throw (.str "registration failed") t ∧
      runProgram host display (n + 4) candidate = .throw (.str "registration failed") t ∧
      t.cells = s.cells ∧ t.world.state = some k ∧ CallbackHandle.Holds t k a o ∧
      writeVar writer "value" (.bool true) t = .ok () next ∧
      ∀ m, callSaved (m + 5) t = .ok (.bool false) t ∧ callSaved (m + 5) next = .ok (.bool true) next := by
  have route : hostFallback s "register" a := by
    have objects : worldArgs "register" .undef [.obj a] = none := by
      unfold worldArgs
      cases worldFunction "register" with
      | none => rfl
      | some method => cases method <;> rfl
    have prefixNe : "register".startsWith "get TypedArray.prototype." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    simp only [hostFallback, hostAnswers, objects, prefixNe]
    rfl
  obtain ⟨k, handed, sent, _, before, after⟩ := proof.hostDispatch hit callee args route
  obtain ⟨_, _, other, held⟩ := CallbackHandle.handoff atObj
  rw [sent] at other
  cases other
  have cells : handed.cells = s.cells := by
    simp only [toW] at sent
    split at sent <;> cases sent <;> rfl
  let t := withHostState handed (some k)
  have ready : t.cellAt cell = some ⟨some (.bool false), true⟩ := by
    change handed.cellAt cell = _
    simpa only [State.cellAt, cells] using live
  have seen := across_write (s := t) (before := .bool false) held.lookup held.2 ordinary code
    capture target ready (.bool true)
  refine ⟨t, k, before, after, cells, rfl, held, (seen 0).2.1, fun m => ?_⟩
  exact ⟨recall_saved rfl (seen m).1, recall_saved rfl (seen m).2.2⟩

/-- A host identity and an object argument alone do not imply a handoff.
Array.isArray resumes the initializer in the original state, without giving
the world a handle to the argument. -/
theorem OpenCall.invoke_isArray {w : World} {c : OpenCall w} {s : State w} {a : Addr} {o : Obj}
    (callee : c.callee = .host Array.isArrayHandle) (args : c.args = [.obj a])
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none) (n : Nat) :
    hostFallback s Array.isArrayHandle a = false ∧ c.invoke (callFn (n + 1)) s = c.resume (.bool o.array) s := by
  refine ⟨rfl, ?_⟩
  have native : callFn (n + 1) (.host Array.isArrayHandle) .undef [.obj a] s = .ok (.bool o.array) s := by
    change arrayIsArray (.obj a) s = _
    have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, atObj, ordinary]
    simp only [arrayIsArray, M.bind_apply, inspectProxy, State.proxyOf, atObj, Option.bind_some,
      ordinary, Option.map_none, Option.getD_none, get]
    rfl
  simp only [OpenCall.invoke, callee, args, M.bind_apply, native]

end CoreJS.HoistedFunctionLink

end
