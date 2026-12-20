module

public import EsmSplit.CoreJS.ConstWriterEntry
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace CoreJS.ConstWriterLowering

open ConstWriterEntry LinkedBehavior

variable {p q : Program}

def writer (src : Source p) : Func :=
  .mk src.label .normal src.self [] [.expr (.assign (.frozen src.x) (.num src.m))] src.site

/-- An explicit relation on two heaps, not an operation executed by either
program. Only the code of the already hoisted writer may differ. -/
def replaceCode (src : Source p) (s : State w) : State w :=
  {s with heap := s.heap.modify src.fn.region fun region =>
    region.modify src.fn.index fun o => {o with code := some (.closure (writer src) src.closed [])}}

/-- Link the normalized program independently. Match all state, the complete
scopes of both rows, and the namespace resolved through any entry facade. -/
structure Bridge (src : Source p) (q : Program) where
  link : CheckedLink q World.probe []
  ready : link.ready = replaceCode src src.link.ready
  order : unitsOf link.linked = [
    (src.initId, .decl .const src.x (.num src.n), src.env),
    (src.writerId, .funDecl (writer src), src.writerEnv)]
  found : link.ready.objAt src.fn =
    some {src.obj with code := some (.closure (writer src) src.closed [])}
  bindings : EntryExports.Bindings
  original : EntryExports.resolve p.entry src.link.linked = .ok bindings
  exports : EntryExports.resolve q.entry link.linked = .ok bindings

def linkedEq : SyntaxMatch.MatchEq LinkedUnit
  | (i, a, env), (j, b, scope) => do
    let ⟨id⟩ ← SyntaxMatch.scalarEq i j
    let ⟨stmt⟩ ← SyntaxMatch.stmtEq a b
    let ⟨same⟩ ← SyntaxMatch.scalarEq env scope
    return ⟨by rw [id, stmt, same]⟩


def bridge? (src : Source p) (q : Program) : Option (Bridge src q) := do
  let link ← (checkLink q).toOption
  let ⟨order⟩ ← SyntaxMatch.listEq linkedEq (unitsOf link.linked)
    [(src.initId, .decl .const src.x (.num src.n), src.env),
     (src.writerId, .funDecl (writer src), src.writerEnv)]
  let ⟨ready⟩ ← StateMatch.probe link.ready (replaceCode src src.link.ready)
  let ⟨found⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (link.ready.objAt src.fn)
    (some {src.obj with code := some (.closure (writer src) src.closed [])})
  match original : EntryExports.resolve p.entry src.link.linked,
      exports : EntryExports.resolve q.entry link.linked with
  | .ok names, .ok other =>
    let .isTrue same := decEq names other | none
    return ⟨link, ready, order, found, names, original, by rw [same]; exact exports⟩
  | _, _ => none

namespace Bridge

variable {src : Source p}

def after (h : Bridge src q) (w : World) (d : Display) : State w :=
  {(linkState w d h.link.ready).assign src.target (.num src.n) with region := 0}

theorem machine (h : Bridge src q) (w : World) (d : Display) (fuel : Nat) :
    Machine.runProgram w d fuel q =
      if fuel < 4 then .fuel else .ok () (h.after w d) := by
  simp only [Machine.runProgram, M.bind_apply, link_from_probe h.link, h.order]
  match fuel with
  | 0 | 1 | 2 => rfl
  | k+3 =>
    have step : (Machine.execStmt (k+3) src.env (.decl .const src.x (.num src.n)) : M w Flow) =
        (((Machine.Next.over [] <$> Machine.guarded
          (do initVar src.env src.x (.num src.n); Machine.give (.flow .normal))) >>=
            Machine.run k) >>= Machine.Ret.flow?) := by rfl
    simp only [Machine.runUnits, step, initVar, src.dest]
    cases k <;> rfl

theorem after_eq (h : Bridge src q) (w : World) (d : Display) :
    h.after w d = replaceCode src (src.after w d) := by
  unfold after
  rw [h.ready]
  rfl

theorem initialized (h : Bridge src q) (w : World) (d : Display) :
    (h.after w d).cellAt src.target = some ⟨some (.num src.n), false⟩ := by
  rw [h.after_eq]
  exact src.initialized w d

theorem captured (h : Bridge src q) (w : World) (d : Display) :
    (h.after w d).objAt src.fn =
      some {src.obj with code := some (.closure (writer src) src.closed [])} :=
  h.found

theorem sameExports (h : Bridge src q) : SameExports p q := by
  apply CheckedProbePair.sameExports ⟨src.link, h.link⟩
  simp [exportsMatchFrom, h.original, h.exports, Except.toOption, compareExports]

end Bridge

end CoreJS.ConstWriterLowering

end
