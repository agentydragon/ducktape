import CoreJSResearch.SharedProviderBoundary
import CoreJSResearch.StaticProviderLinking

/-! Semantic observations of a callable default behind an unchanged provider. -/

namespace CoreJS.CallableDefaultProvider

open LinkedBehavior StaticProviderLinking

/-- An ordinary declaration is already a closure at link time; its executable
default expression has a different cell, still uninitialized at that point. -/
structure Hoisted (state : State World.probe) (env : Env) (name : Name) (published : Addr) where
  cell : Addr
  object : Addr
  closure : Func
  closed : Env
  resolves : env.vars.lookup name = some cell
  installed : (state.cellAt cell).map Binding.value = some (some (.obj object))
  code : (state.objAt object).bind Obj.code = some (.closure closure closed [])
  uninitialized : state.cellAt published = some ⟨none, false⟩
  distinct : cell ≠ published

/-- A caller can observe the published value inside the complete post-evaluation
state, including making several calls and comparing returned object identities. -/
def observeDefault (w : World) (display : Display) (fuel : Nat) (program : Program) (observe : Val → M w α) : Res w α :=
  match runProgram w display fuel program with
  | .ok _ state =>
    (do
        let some cell :=
          (exports w program).bind
            (·.lookup "default") | throwErr .reference "missing executable default"
        observe (← readCell cell))
      state
  | .throw value state => .throw value state
  | .unknown reason state => .unknown reason state
  | .fuel => .fuel
  | .violated promise => .violated promise

structure Certificate (source candidate : Program) where
  link : ProviderLinkCertificate source candidate
  providerName : Name
  consumerName : Name
  importName : Name
  publicCell : Addr
  providerHoisted :
    Hoisted link.before.ready link.beforeProviderEnv providerName link.providerAddress
  sourceEnv : Env
  candidateEnv : Env
  sourceHoisted : Hoisted link.before.ready sourceEnv consumerName publicCell
  candidateHoisted : Hoisted link.after.ready candidateEnv consumerName publicCell
  sourceCapture : sourceHoisted.closed.vars.lookup importName = some link.providerAddress
  candidateCapture : candidateHoisted.closed.vars.lookup importName = some link.providerAddress
  sameObject : sourceHoisted.object = candidateHoisted.object
  exportsBefore :
    EntryExports.resolve source.entry link.before.linked = .ok [("default", publicCell)]
  exportsAfter :
    EntryExports.resolve candidate.entry link.after.linked = .ok [("default", publicCell)]
  providerExportsBefore :
    EntryExports.resolve link.providerName link.before.linked =
      .ok [("default", link.providerAddress)]
  providerExportsAfter :
    EntryExports.resolve link.providerName link.after.linked =
      .ok [("default", link.providerAddress)]
  suffix : SameUnits link.beforeTail link.afterTail

private def Certificate.boundary (built : Certificate source candidate) (w : World) (display : Display) :
    SharedProvider source candidate w display :=
  let link := built.link
  let cells := [("default", link.providerAddress)]
  { before := link.before.forWorld w display
    after := link.after.forWorld w display
    name := link.providerName
    cells := cells
    sourcePre := unitsOf [(link.provider, link.beforeProviderEnv)]
    candidatePre := unitsOf [(link.provider, link.afterProviderEnv)]
    sourceTail := link.beforeTail
    candidateTail := link.afterTail
    ready := congrArg (linkState w display) link.readyEqual
    providerPrefixSame := link.providerPrefixSame
    sourceSchedule := link.beforeSchedule
    candidateSchedule := link.afterSchedule
    sourceProvider :=
      ⟨link.provider, link.beforeProviderEnv, link.beforeHead, link.providerNamed,
        link.providerClosed, link.beforeUnique, rfl⟩
    candidateProvider :=
      ⟨link.provider, link.afterProviderEnv, link.afterHead, link.providerNamed,
        link.providerClosed, link.afterUnique, rfl⟩
    sourceCells := built.providerExportsBefore
    candidateCells := built.providerExportsAfter
    entryCells := link.entryCellsMatch }

/-- Same full state and outcomes after provider initialization, declaration
steps, and publication, including at zero fuel. -/
theorem Certificate.allOutcomes (built : Certificate source candidate) (w : World) (display : Display) (fuel : Nat) :
    runProgram w display fuel source = runProgram w display fuel candidate :=
  (built.boundary w display).run_eq fuel built.suffix

theorem Certificate.publicCells (built : Certificate source candidate) (w : World) :
    exports w source = some [("default", built.publicCell)] ∧
      exports w candidate = some [("default", built.publicCell)] := by
  constructor
  · rw [exports, (built.link.before.forWorld w []).equation]
    change (EntryExports.resolve source.entry built.link.before.linked).toOption = _
    rw [built.exportsBefore]
    rfl
  · rw [exports, (built.link.after.forWorld w []).equation]
    change (EntryExports.resolve candidate.entry built.link.after.linked).toOption = _
    rw [built.exportsAfter]
    rfl

theorem Certificate.externalObservation (built : Certificate source candidate) (w : World)
    (display : Display) (fuel : Nat) (observe : Val → M w α) :
    observeDefault w display fuel source observe = observeDefault w display fuel candidate observe := by
  unfold observeDefault
  rw [built.allOutcomes w display fuel, (built.publicCells w).1, (built.publicCells w).2]

end CoreJS.CallableDefaultProvider
