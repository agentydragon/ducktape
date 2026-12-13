module

public import EsmSplit.CoreJS.EqualArguments
public import EsmSplit.CoreJS.Reachability

@[expose] public section

namespace CoreJS.HoistedFunctionLink.PrivatePrefix

open LinkedBehavior DirectCallSchedule
variable {p q : Program} {w : World}

inductive Operand where
  | lexical
  | numeric

/-- Evaluating a binary sum takes one more tick than a variable read. -/
def Operand.fuel : Operand → Nat → Nat
  | .lexical, n => n
  | .numeric, n => n + 1

def initializer? (mode : Operand) (s : State w) (u : LinkedUnit) : Option TerminalCall :=
  match mode with
  | .lexical => directInitializer? s u
  | .numeric =>
    match u with
    | (id, .decl .const x (.call (.var f) [arg]), env) =>
      match linkedValue s env f, EqualArguments.number? arg, env.vars.lookup x with
      | some callee, some v, some result =>
        if s.cellAt result = some ⟨none, false⟩ then some ⟨id, callee, .num v, result⟩ else none
      | _, _, _ => none
    | _ => none

private theorem suspendAt {mode : Operand} {n : Nat} {pre : List LinkedUnit}
    {s initial : State w} {probe : State World.probe} {u : LinkedUnit} {site : TerminalCall}
    (ran : run callFn (mode.fuel n + 4) pre initial = .ok () s) (cells : s.cells = probe.cells)
    (checked : initializer? mode probe u = some site) (rest : List LinkedUnit) :
    ∃ env x f arg, u = (site.id, .decl .const x (.call (.var f) [arg]), env) ∧
      suspend callFn (mode.fuel n + 2) pre site.id env x (.var f) [arg] rest initial =
        .ok (site.withRest callFn (mode.fuel n) rest) { s with region := site.id + 1 } := by
  have read : ∀ env name, linkedValue s env name = linkedValue probe env name := by
    intros
    simp only [linkedValue, State.cellAt, cells]
  cases mode with
  | lexical =>
    have valid : directInitializer? s u = some site := by
      simp only [initializer?, directInitializer?, read, State.cellAt, cells] at checked ⊢
      exact checked
    obtain ⟨env, x, f, arg, rfl, hit⟩ := suspend_checked (n := n) ran valid rest
    exact ⟨env, x, f, .var arg, rfl, hit⟩
  | numeric =>
    simp only [initializer?] at checked
    split at checked <;> try contradiction
    next id x f arg env =>
      split at checked <;> try contradiction
      next callee v result hf ha hx =>
        split at checked <;> try contradiction
        cases checked
        refine ⟨env, x, f, arg, rfl, ?_⟩
        have fn := read_linked (s := { s with region := id + 1 }) (env := env)
          (x := f) (v := callee) ((read env f).trans hf)
        simp only [Operand.fuel] at ran ⊢
        rw [suspend, EqualArguments.arguments ha n]
        simp only [M.bind_apply, ran, modifyState, evalExpr, fn,
          TerminalCall.withRest, TerminalCall.pending, initVar, hx, bind_assoc, pure_bind]
        rfl

/-- Exactly one executable boolean initializer precedes a call with
a lexical or pure numeric argument. Neither operand can query the world. -/
def find? (link : CheckedLink p World.probe []) (flag : Bool) (mode : Operand := .lexical) :
    Option (Addr × EqualArguments.Cut) :=
  if link.ready.region = 0 then
    match executableUnits link with
    | (_, .decl .const name (.bool b), env) :: u :: rest =>
      if b = flag then
        match env.vars.lookup name with
        | some a =>
          if link.ready.cellAt a = some ⟨none, false⟩ then
            (initializer? mode (link.ready.assign a (.bool b)) u).map fun site => (a, ⟨site, rest⟩)
          else none
        | none => none
      else none
    | _ => none
  else none

theorem reaches {link : CheckedLink p World.probe []} {flag : Bool} {a : Addr} {cut : EqualArguments.Cut}
    {mode : Operand} (checked : find? link flag mode = some (a, cut)) (w : World) (display : Display) (n : Nat) :
    let before := (linkState w display link.ready).assign a (.bool flag)
    Reaches p display callFn (mode.fuel n + 2) cut.site.id (cut.site.withRest callFn (mode.fuel n) cut.rest)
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
            have ran : run callFn (mode.fuel n + 4) [first] start = .ok () before := by
              simp only [first, run_cons, step, LinkedUnit.id, LinkedUnit.env, inRegion,
                execStmt, evalExpr, pure_bind, initVar, lookup, M.bind_apply, modifyState, setCell]
              have zero : start.region = 0 := root
              unfold before State.assign
              rw [zero]
              rfl
            obtain ⟨e, x, f, arg, rfl, hit⟩ := suspendAt (n := n) ran rfl found rest
            refine ⟨⟨link.forWorld w display, [first], e, x, .var f, [arg], rest,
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

structure Evidence (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) (mode : Operand := .lexical) where
  cell : Addr
  cut : EqualArguments.Cut
  left : find? l false mode = some (cell, cut)
  right : find? r true mode = some (cell, cut)
  ready : l.ready = r.ready

/-- Compare linker output, never post-prefix states or traces. -/
def check (l : CheckedLink p World.probe []) (r : CheckedLink q World.probe []) (mode : Operand := .lexical) :
    Option (Evidence l r mode) :=
  match hl : find? l false mode, hr : find? r true mode with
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
    {mode : Operand} (e : Evidence l r mode) (w : World) (display : Display) (n : Nat) :
    let before := (linkState w display l.ready).assign e.cell (.bool false)
    let s := { before with region := e.cut.site.id + 1 }
    let hit := fun program => Reaches program display callFn (mode.fuel n + 2) e.cut.site.id
      (e.cut.site.withRest callFn (mode.fuel n) e.cut.rest)
    hit p s ∧ hit q (s.assign e.cell (.bool true)) ∧
      s.cellAt e.cell = some ⟨some (.bool false), false⟩ := by
  obtain ⟨left, cell⟩ := reaches e.left w display n
  have right := (reaches e.right w display n).1
  rw [← e.ready, ← overwrite _ _ (.bool false) (.bool true)] at right
  exact ⟨left, right, cell⟩

end CoreJS.HoistedFunctionLink.PrivatePrefix

end
