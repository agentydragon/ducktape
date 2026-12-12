module

public import EsmSplit.CoreJS.EqualArguments
public import EsmSplit.CoreJS.Reachability

@[expose] public section

namespace CoreJS.HoistedFunctionLink.PrivatePrefix

open LinkedBehavior DirectCallSchedule
variable {p q : Program} {w : World}

/-- Exactly one executable boolean initializer before a direct lexical
call. Neither linking nor these operands can ask the world a question. -/
def find? (link : CheckedLink p World.probe []) (flag : Bool) :
    Option (Addr × EqualArguments.Cut) :=
  if link.ready.region = 0 then
    match executableUnits link with
    | (_, .decl .const name (.bool b), env) :: u :: rest =>
      if b = flag then
        match env.vars.lookup name with
        | some a =>
          if link.ready.cellAt a = some ⟨none, false⟩ then
            (directInitializer? (link.ready.assign a (.bool b)) u).map fun site => (a, ⟨site, rest⟩)
          else none
        | none => none
      else none
    | _ => none
  else none

theorem reaches {link : CheckedLink p World.probe []} {flag : Bool} {a : Addr} {cut : EqualArguments.Cut}
    (checked : find? link flag = some (a, cut)) (w : World) (display : Display) (n : Nat) :
    let before := (linkState w display link.ready).assign a (.bool flag)
    Reaches p display callFn (n + 2) cut.site.id (cut.site.withRest callFn n cut.rest)
      { before with region := cut.site.id + 1 } ∧
      before.cellAt a = some ⟨some (.bool flag), false⟩ := by
  unfold find? at checked
  split at checked <;> try contradiction
  next root =>
    split at checked <;> try contradiction
    next id name b env u rest units =>
      split at checked <;> try contradiction
      next same =>
        subst b
        split at checked <;> try contradiction
        next addr lookup =>
          split at checked <;> try contradiction
          next fresh =>
            obtain ⟨site, found, eq⟩ := Option.map_eq_some_iff.mp checked
            cases eq
            let start := linkState w display link.ready
            let before := start.assign a (.bool flag)
            let first : LinkedUnit := (id, .decl .const name (.bool flag), env)
            have ran : run callFn (n + 4) [first] start = .ok () before := by
              simp only [first, run_cons, step, LinkedUnit.id, LinkedUnit.env, inRegion,
                execStmt, evalExpr, pure_bind, initVar, lookup, M.bind_apply, modifyState, setCell]
              have zero : start.region = 0 := root
              unfold before State.assign
              rw [zero]
              rfl
            have valid : directInitializer? before u = some site := by
              unfold directInitializer? at found
              split at found <;> try contradiction
              exact found
            obtain ⟨e, x, f, arg, rfl, hit⟩ := suspend_checked ran valid rest
            refine ⟨⟨link.forWorld w display, [first], e, x, .var f, [.var arg], rest,
              root, units, hit⟩, ?_⟩
            have cell : start.cellAt a = some ⟨none, false⟩ := fresh
            exact (State.cellAt_assign_self start a (.bool flag)).trans (by rw [cell]; rfl)

private theorem overwrite (s : State w) (a : Addr) (x y : Val) :
    (s.assign a x).assign a y = s.assign a y := by
  simp only [State.assign]
  congr 1
  apply Array.ext_getElem?
  intro r
  by_cases hr : a.region = r
  · subst r
    simp only [Array.getElem?_modify, ↓reduceIte]
    cases s.cells[a.region]? with
    | none => rfl
    | some row =>
      simp only [Option.map_some, Option.some.injEq]
      apply Array.ext_getElem?
      intro i
      by_cases hi : a.index = i <;> simp [Array.getElem?_modify, hi, Option.map_map, Function.comp_def]
  · simp [Array.getElem?_modify, hr]

structure Evidence (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) where
  cell : Addr
  cut : EqualArguments.Cut
  left : find? l false = some (cell, cut)
  right : find? r true = some (cell, cut)
  ready : l.ready = r.ready

/-- Compare linker output, never post-prefix states or traces. -/
def check (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) :
    Option (Evidence l r) :=
  match hl : find? l false, hr : find? r true with
  | some (a, x), some (b, y) => do
    let ⟨addr⟩ ← SyntaxMatch.scalarEq a b
    let ⟨same⟩ ← EqualArguments.cutMatch x y
    let ⟨ready⟩ ← StateMatch.probe l.ready r.ready
    return ⟨a, x, hl, hr.trans (by rw [addr, same]), ready⟩
  | _, _ => none

/-- The entire post-prefix difference is the update from false to true.
No calls or host interactions precede the common dispatch. Isolation of
the cell during dispatch and in the suffix is a separate obligation. -/
theorem Evidence.pair {l : CheckedLink p World.probe []} {r : CheckedLink q World.probe []}
    (e : Evidence l r) (w : World) (display : Display) (n : Nat) :
    let before := (linkState w display l.ready).assign e.cell (.bool false)
    let s := { before with region := e.cut.site.id + 1 }
    let hit := fun program => Reaches program display callFn (n + 2) e.cut.site.id
      (e.cut.site.withRest callFn n e.cut.rest)
    hit p s ∧ hit q (s.assign e.cell (.bool true)) ∧
      s.cellAt e.cell = some ⟨some (.bool false), false⟩ := by
  obtain ⟨left, cell⟩ := reaches e.left w display n
  have right := (reaches e.right w display n).1
  rw [← e.ready, ← overwrite _ _ (.bool false) (.bool true)] at right
  exact ⟨left, right, cell⟩

end CoreJS.HoistedFunctionLink.PrivatePrefix

end
