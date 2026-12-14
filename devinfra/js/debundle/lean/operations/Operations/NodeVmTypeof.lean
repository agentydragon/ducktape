module

public import Operations.NodeVm
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.GlobalResolution

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

private theorem typeGuard {ps : List HostPromise} {name : String}
    (observed : (HostPromise.premisesFor ps).typeofBindings.lookup name = some .undefined) :
    ∃ id, (.str name, id) ∈ nodeVmTypeofGuards ps := by
  have member : (name, TypeofTag.undefined) ∈ (HostPromise.premisesFor ps).typeofBindings := by
    obtain ⟨pre, post, eq, _⟩ := List.lookup_eq_some_iff.mp observed
    rw [eq]
    simp
  simp only [HostPromise.premisesFor, List.mem_flatMap, List.mem_filterMap] at member
  obtain ⟨facts, ⟨p, included, offered⟩, row⟩ := member
  cases p with
  | observations id data =>
    cases offered
    exact ⟨id, List.mem_flatMap.mpr ⟨_, included, List.mem_filterMap.mpr ⟨_, row, rfl⟩⟩⟩
  | _ => contradiction

/-- Measuring a global data property, method or source cannot supply
an ambient binding, even for a constructor with the same name. -/
private theorem nodeVm_binding (ps : List HostPromise) (o : NodeObservations) (name : String) :
    let facts := HostPromise.premisesFor ps
    (facts.specialize (nodeVmWorld ps o)).hostRef (.binding name) =
      (facts.specialize (referenceWorld ps none true)).hostRef (.binding name) := by
  have absent : o.globals.find? (fun c => c.ref == .binding name) = none := by
    apply List.find?_eq_none.mpr
    intro c _ same
    have eq : c.ref = .binding name := by simpa using same
    cases eq
  simp only [HostPremises.specialize, nodeVmWorld, NodeObservations.world, NativeSource.world,
    NodeObservations.install, NativeSource.withToStringCall, withVmConstructors]
  cases o.inheritedCall <;> simp [absent, nodeVmBase]

/-- At any linked prefix, including an abrupt exit, the initially missing
prototype key is still absent. The ambient type probe leaves the whole
state unchanged if the underlying reference world declines the binding.
The direct read still stops. This does not establish global lexical or
own-property absence. -/
theorem nodeVm_typeof_prefix {ps : List HostPromise} {o : NodeObservations} {name : String}
    (observed : (HostPromise.premisesFor ps).typeofBindings.lookup name = some .undefined)
    (s : State ((HostPromise.premisesFor ps).specialize (nodeVmWorld ps o)))
    (initial : s.RootOwnAbsent (.str name)) (n : Nat) (units : List LinkedUnit) :
    let reference := (HostPromise.premisesFor ps).specialize (referenceWorld ps none true)
    (runUnits n units s).StateOutcome fun t : State ((HostPromise.premisesFor ps).specialize (nodeVmWorld ps o)) =>
      t.RootOwnAbsent (.str name) ∧
      (reference.hostRef (.binding name) t.world.state = none → ∀ env,
        evalExpr 2 env (.prim (.globalTypeof name) []) t = .ok (.str "undefined") t ∧
        evalExpr 2 env (.prim (.globalRef name) []) t = .unknown (.unansweredHostRef (.binding name)) t) := by
  let w := (HostPromise.premisesFor ps).specialize (nodeVmWorld ps o)
  let reference := (HostPromise.premisesFor ps).specialize (referenceWorld ps none true)
  obtain ⟨id, guard⟩ := typeGuard observed
  have offered : (.str name, id) ∈ w.absentRootKeys :=
    List.mem_append_right _ guard
  have probe (t : State w) (miss : reference.hostRef (.binding name) t.world.state = none) (env : Env) :
      evalExpr 2 env (.prim (.globalTypeof name) []) t = .ok (.str "undefined") t ∧
      evalExpr 2 env (.prim (.globalRef name) []) t = .unknown (.unansweredHostRef (.binding name)) t := by
    have unanswered : w.hostRef (.binding name) t.world.state = none :=
      (congrFun (nodeVm_binding ps o name) t.world.state).trans miss
    refine ⟨?_, GlobalResolution.readBinding_unanswered (callFn 2) env name t unanswered⟩
    have tag : w.globalTypeof name t.world.state = some (.ret (.str "undefined"), t.world.state) :=
      ((HostPromise.premisesFor ps).satisfied_specialize (nodeVmWorld ps o)).1
        name .undefined observed t.world.state
    change observeGlobalTypeof name t = _
    simp only [observeGlobalTypeof, World.observeBindingType, unanswered, tag]
    rfl
  induction units generalizing s with
  | nil => exact ⟨initial, probe s⟩
  | cons u rest ih =>
    obtain ⟨index, stmt, env⟩ := u
    have kept := execStmt_preservesRootOwnAbsent n env stmt { s with region := index + 1 }
      (Nat.succ_ne_zero _) offered initial
    simp only [runUnits, runUnit, inRegion, M.bind_apply, modifyState]
    cases step : execStmt n env stmt { s with region := index + 1 } with
    | ok _ t =>
      rw [step] at kept
      exact ih { t with region := 0 } kept
    | throw _ t | unknown _ t =>
      rw [step] at kept
      exact ⟨kept, probe t⟩
    | fuel | violated => trivial

end EsmSplit.Approaches.Operations

end
