module

public import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.CoreJS.Runtime

@[expose] public section

namespace CoreJS.StateMatch

open SyntaxMatch (MatchEq scalarEq listEq optionEq)

def arrayMatch (element : MatchEq α) : MatchEq (Array α) := fun a b =>
  (listEq element a.toList b.toList).map fun h => ⟨Array.toList_inj.mp h.down⟩

def fieldMatch : MatchEq (PropertyKey × Expr)
  | (a, v), (b, w) => do
    let ⟨name⟩ ← scalarEq a b
    let ⟨initial⟩ ← SyntaxMatch.exprEq v w
    return ⟨name ▸ initial ▸ rfl⟩

def codeMatch : MatchEq Code
  | .derived, .derived => some ⟨rfl⟩
  | .derivedFields env fields, .derivedFields env' fields' => do
    let ⟨c⟩ ← scalarEq env env'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨c ▸ inits ▸ rfl⟩
  | .derivedBody before args f env fields, .derivedBody before' args' g env' fields' => do
    let ⟨p⟩ ← listEq SyntaxMatch.stmtEq before before'
    let ⟨a⟩ ← SyntaxMatch.superCallEq args args'
    let ⟨b⟩ ← SyntaxMatch.funcEq f g
    let ⟨c⟩ ← scalarEq env env'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨p ▸ a ▸ b ▸ c ▸ inits ▸ rfl⟩
  | .host a, .host b => (scalarEq a b).map fun h => ⟨congrArg Code.host h.down⟩
  | .closure f e fields, .closure g e' fields' => do
    let ⟨function⟩ ← SyntaxMatch.funcEq f g
    let ⟨env⟩ ← scalarEq e e'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨function ▸ env ▸ inits ▸ rfl⟩
  | .awaitResume rest env target promise rejected, .awaitResume rest' env' target' promise' rejected' => do
    let ⟨body⟩ ← listEq SyntaxMatch.stmtEq rest rest'
    let ⟨e⟩ ← scalarEq env env'
    let ⟨t⟩ ← scalarEq target target'
    let ⟨p⟩ ← scalarEq promise promise'
    let ⟨r⟩ ← scalarEq rejected rejected'
    return ⟨body ▸ e ▸ t ▸ p ▸ r ▸ rfl⟩
  | .opaque code part cells ctor, .opaque code' part' cells' ctor' => do
    let ⟨c⟩ ← scalarEq code code'
    let ⟨p⟩ ← scalarEq part part'
    let ⟨s⟩ ← scalarEq cells cells'
    let ⟨t⟩ ← scalarEq ctor ctor'
    return ⟨c ▸ p ▸ s ▸ t ▸ rfl⟩
  | _, _ => none

def objMatch : MatchEq Obj
  | ⟨proto, props, code, array, view, rx, frozen, promise, setData, mapData, mapValueCursor, revision, snapshot, proxy⟩,
    ⟨proto', props', code', array', view', rx', frozen', promise', setData', mapData', mapValueCursor', revision', snapshot', proxy'⟩ => do
    let ⟨p⟩ ← scalarEq proto proto'
    let ⟨ps⟩ ← scalarEq props props'
    let ⟨c⟩ ← optionEq codeMatch code code'
    let ⟨a⟩ ← scalarEq array array'
    let ⟨iv⟩ ← scalarEq view view'

    let ⟨r⟩ ← scalarEq rx rx'
    let ⟨f⟩ ← scalarEq frozen frozen'
    let ⟨pr⟩ ← scalarEq promise promise'
    let ⟨set⟩ ← scalarEq setData setData'
    let ⟨map⟩ ← scalarEq mapData mapData'
    let ⟨cursor⟩ ← scalarEq mapValueCursor mapValueCursor'
    let ⟨rev⟩ ← scalarEq revision revision'
    let ⟨keys⟩ ← scalarEq snapshot snapshot'
    let ⟨exotic⟩ ← scalarEq proxy proxy'
    return ⟨p ▸ ps ▸ c ▸ a ▸ iv ▸ r ▸ f ▸ pr ▸ set ▸ map ▸ cursor ▸ rev ▸ keys ▸ exotic ▸ rfl⟩

/- Match a complete state, including heap addresses, objects, the host state,
and the world's handed handles. -/
def state {w : World} [DecidableEq w.σ] : MatchEq (State w)
  | ⟨heap, cells, region, out, jobs, ⟨worldState, handed⟩, display⟩,
    ⟨heap', cells', region', out', jobs', ⟨worldState', handed'⟩, display'⟩ => do
    let ⟨h⟩ ← arrayMatch (arrayMatch objMatch) heap heap'
    let ⟨c⟩ ← scalarEq cells cells'
    let ⟨r⟩ ← scalarEq region region'
    let ⟨o⟩ ← scalarEq out out'
    let ⟨j⟩ ← scalarEq jobs jobs'
    let ⟨w⟩ ← scalarEq worldState worldState'
    let ⟨i⟩ ← scalarEq handed handed'
    let ⟨d⟩ ← scalarEq display display'
    return ⟨h ▸ c ▸ r ▸ o ▸ j ▸ w ▸ i ▸ d ▸ rfl⟩

/- The ordinary probe has Unit host state, so the generic matcher's equality
instance is available without additional assumptions. -/
def probe : MatchEq (State World.probe) := by
  letI : DecidableEq World.probe.σ := by
    change DecidableEq Unit
    infer_instance
  exact state

end CoreJS.StateMatch

end
