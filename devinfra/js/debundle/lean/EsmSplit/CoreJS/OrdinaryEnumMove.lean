module

public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.OrdinaryEnum
public import EsmSplit.CoreJS.ThrowPivot

@[expose] public section


namespace CoreJS.OrdinaryEnum

open LinkedBehavior

/-- A single checked declaration in its actual linked environment. -/
structure Site where
  id : Nat
  env : Env
  self : Name
  display : DisplayName
  param : Name
  body : Body
  cell : Addr
  linked : env.vars.lookup self = some cell
  owned : cell.region = id + 1
  nonempty : body.keys ≠ []
  distinct : body.keys.Nodup
  returns : body.returnsReceiver = true
  depth : 2 ≤ body.depth

def Site.unit (p : Site) : LinkedUnit :=
  (p.id, .decl .var p.self (.call (.func (factory p.display p.param p.body))
    [.logical .or (.var p.self) (.obj [])]), p.env)

/-- The host-profile premises still missing for the fresh-allocation path of this enum. -/
def Site.missingPromises (p : Site) (promises : List HostPromise) : List HostPromise :=
  (p.body.keys.map HostPromise.objectPrototypeOwnAbsent).filter (!promises.contains ·)

/-- Recognize the original arrow, its sole argument, the assignment tree,
the returned receiver and the linked address of this declaration. -/
def site? : (u : LinkedUnit) → Option ((p : Site) ×' p.unit = u)
  | (id, .decl .var self (.call (.func (.mk display .arrow false [param] [.ret e]))
      [.logical .or (.var x) (.obj [])]), env) => do
    let ⟨b, body⟩ ← body? param e
    let some c := env.vars.lookup self | none
    if h : self = x ∧ env.vars.lookup self = some c ∧ c.region = id + 1 ∧ b.keys.Nodup ∧
        b.returnsReceiver = true ∧ 2 ≤ b.depth ∧ b.keys ≠ [] then
      let site : Site := ⟨id, env, self, display, param, b, c, h.2.1, h.2.2.1, h.2.2.2.2.2.2, h.2.2.2.1,
        h.2.2.2.2.1, h.2.2.2.2.2.1⟩
      return ⟨site, by rw [body, ← h.1]; rfl⟩
    else none
  | _ => none

private def Site.action (p : Site) : M w Flow := do
  let v ← replay p.env p.display p.param p.body true
  writeVar p.env p.self v
  return .normal

private theorem Site.localAction (p : Site) :
    Local (p.id + 1) (fun _ => False) (p.action : M w Flow) :=
  (replay_local p.env p.display p.param p.body).bind' fun v =>
    (local_writeVar (x := p.self) (fun c h => by rw [p.linked] at h; cases h; exact p.owned) v).bind'
      fun _ => local_pure _

/-- Evidence for just the inherited lookups at this enum. -/
def Site.roots (p : Site) (s : State w) :=
  ∃ root, s.objAt objectProto = some root ∧ root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧
    ∀ k ∈ p.body.keys, root.props.lookup (.str k) = none

structure Site.LinkedRows (p : Site) (s : State w) : Prop where
  heap : (s.heap[p.id + 1]?).isSome
  cells : (s.cells[p.id + 1]?).isSome
  undef : s.cellAt p.cell = some ⟨some .undef, true⟩

def Site.rows? (p : Site) (s : State w) : Option (PLift (p.LinkedRows s)) := do
  if h : (s.heap[p.id + 1]?).isSome ∧ (s.cells[p.id + 1]?).isSome ∧
      s.cellAt p.cell = some ⟨some .undef, true⟩ then
    return ⟨⟨h.1, h.2.1, h.2.2⟩⟩
  else none

def Site.roots? (p : Site) (s : State w) : Option (PLift (p.roots s)) := do
  match atRoot : s.objAt objectProto with
  | some root =>
    if h : root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ p.body.keys.all (fun k => (root.props.lookup (.str k)).isNone) then
      return ⟨⟨root, atRoot, h.1, h.2.1, h.2.2.1, fun k hk => Option.isNone_iff_eq_none.mp (List.all_eq_true.mp h.2.2.2 k hk)⟩⟩
    else none
  | none => none

theorem Site.preserveKeys (p : Site) {s t : State w} (before : p.roots s)
    (transport : ∀ k ∈ p.body.keys, s.RootOwnAbsent (.str k) → t.RootOwnAbsent (.str k)) : p.roots t := by
  obtain ⟨root, atRoot, terminal, noView, ordinary, facts⟩ := before
  have preserved (k : String) (hk : k ∈ p.body.keys) := transport k hk ⟨root, atRoot, terminal, noView, ordinary, facts k hk⟩
  obtain ⟨key, mem⟩ := List.exists_mem_of_ne_nil _ p.nonempty
  obtain ⟨next, found, parent, nextNoView, nextOrdinary, _⟩ := preserved key mem
  refine ⟨next, found, parent, nextNoView, nextOrdinary, fun k hk => ?_⟩
  obtain ⟨same, atSame, _, _, _, absent⟩ := preserved k hk
  rw [found] at atSame
  cases atSame
  exact absent

private theorem Site.canonical (p : Site) (s : State w) (rows : p.LinkedRows s) :
    ∃ t, p.action { s with region := p.id + 1 } = .ok .normal t := by
  let start := { s with region := p.id + 1 }
  have size : Sized start := ⟨rows.heap, rows.cells, Nat.succ_ne_zero _⟩
  obtain ⟨v, t, ran, keeps⟩ := replay_completes p.env p.display p.param p.body start size
  have cell := keeps p.cell _ rows.undef
  refine ⟨t.assign p.cell v, ?_⟩
  change p.action start = _
  simp only [Site.action, M.bind_apply, ran, writeVar, p.linked, getState, cell]
  rfl

private theorem Site.sameCell (p : Site) {ready t : State w} (rows : p.LinkedRows ready)
    (cells : t.cells[p.id + 1]? = ready.cells[p.id + 1]?) :
    t.cellAt p.cell = some ⟨some .undef, true⟩ := by
  rw [← rows.undef]
  simp only [State.cellAt, p.owned, cells]

/-- At adequate fuel, every guarded position applies the same replacement
to the pivot region. Its original closure and parameter cell are in that row. -/
theorem Site.fixed (p : Site) (ready : State w) (rows : p.LinkedRows ready)
    (n : Nat) (enough : p.body.depth + 5 ≤ n) :
    ∃ H C, ∀ t : State w, PivotReady ready p.unit [] t → p.roots t →
      unitStep n p.unit t = .ok .normal (t.put (p.id + 1) H C) := by
  let r := p.id + 1
  let reference := { ready with region := r }
  obtain ⟨canonical, hc⟩ := p.canonical ready rows
  obtain ⟨H, C, row, _⟩ := p.localAction reference reference .normal canonical (Sees.refl rfl) hc
  refine ⟨H, C, fun t ht roots => ?_⟩
  obtain ⟨outside, heap, cells, _⟩ := ht
  let start := { t with region := r }
  have sees : Sees r (fun _ => False) reference start :=
    ⟨rfl, rfl, heap.symm, cells.symm, fun _ h => h.elim⟩
  obtain ⟨H', C', row', replayed⟩ := p.localAction reference start .normal canonical sees hc
  have eqH : H = H' := by
    have he := congrArg (fun s : State w => s.heap[r]?) (row.symm.trans row')
    obtain ⟨arr, ha⟩ := Option.isSome_iff_exists.mp rows.heap
    have lt := (Array.getElem?_eq_some_iff.mp ha).1
    simpa [State.put, r, reference, lt] using he
  have eqC : C = C' := by
    have he := congrArg (fun s : State w => s.cells[r]?) (row.symm.trans row')
    obtain ⟨arr, ha⟩ := Option.isSome_iff_exists.mp rows.cells
    have lt := (Array.getElem?_eq_some_iff.mp ha).1
    simpa [State.put, r, reference, lt] using he
  subst H'; subst C'
  obtain ⟨k, rfl⟩ : ∃ k, n = k + 6 := ⟨n - 6, by have := p.depth; omega⟩
  have high : p.body.depth ≤ k + 1 := by omega
  have expr := evalFactory p.env p.display p.self p.param p.body start p.linked (p.sameCell rows cells)
    (Nat.succ_ne_zero _) roots p.distinct k
  simp only [high, decide_true] at expr
  rw [← put_region outside]
  apply runUnit_of
  change ((evalExpr (k + 5) p.env _ >>= fun v =>
    writeVar p.env p.self v >>= fun _ => pure Flow.normal) start) = _
  simpa only [M.bind_apply, expr, Site.action] using replayed

theorem Site.noEarly (p : Site) (ready : State w) (rows : p.LinkedRows ready)
    (n : Nat) (short : n < p.body.depth + 5) (t : State w)
    (ht : PivotReady ready p.unit [] t) (roots : p.roots t) (f : Flow) (u : State w) :
    unitStep n p.unit t ≠ .ok f u := by
  intro done_
  obtain ⟨mid, exec, _⟩ := runUnit_ok done_
  cases n with
  | zero => cases exec
  | succ n =>
    obtain ⟨_, _, eval, _⟩ := bind_ok exec
    exact factory_short (s := { t with region := p.id + 1 }) p.env p.display p.self p.param p.body p.linked (p.sameCell rows ht.2.2.1)
      (Nat.succ_ne_zero _) roots p.distinct p.depth n (by omega) eval

private def Site.domain (p : Site) (A : HeapNode → Prop) (ready t : State w) : Prop :=
  Access [] A t ∧ PivotReady ready p.unit [] t ∧ p.roots t

private structure Window (p : Site) (A : HeapNode → Prop) (ready : State w)
    (pre crossed : List LinkedUnit) (n : Nat) : Prop where
  start : ∀ t, runUnits n pre ready = .ok () t → p.domain A ready t
  keep : ∀ u ∈ crossed, ∀ t t' f, p.domain A ready t → unitStep n u t = .ok f t' → p.domain A ready t'
  replace : ∀ u ∈ crossed, ∀ t, p.domain A ready t → ∀ H C,
    unitStep n u (t.put (p.id + 1) H C) = (unitStep n u t).put (p.id + 1) H C

private theorem window (p : Site) {A : HeapNode → Prop} {ready : State w} {pre crossed : List LinkedUnit}
    (checks : KeptPivot ready pre crossed p.unit A) (region : ready.region = 0) (initial : p.roots ready)
    (n : Nat) (preserve : ∀ u ∈ pre ++ crossed, ∀ (s t : State w) f,
      p.roots s → unitStep n u s = .ok f t → p.roots t) : Window p A ready pre crossed n where
  start t run := by
    obtain ⟨access, heap, cells, reg⟩ := checks.prefix pre (fun _ hu => List.mem_append_left _ hu)
      _ t checks.access run
    exact ⟨access, ⟨reg region, heap, cells, by simp⟩,
      runUnits_preserve n pre (fun u hu => preserve u (List.mem_append_left _ hu)) initial run⟩
  keep u hu t t' f ht run := by
    have mem := List.mem_append_right pre hu
    obtain ⟨access, heap, cells, reg⟩ := checks.step mem ht.1 run
    exact ⟨access, ⟨reg, heap.trans ht.2.1.2.1, cells.trans ht.2.1.2.2.1, by simp⟩,
      preserve u mem t t' f ht.2.2 run⟩
  replace u hu t ht H C := by
    have mem := List.mem_append_right pre hu
    have frame := checks.frame n mem
    have runs := checks.runs mem
    have atState : FramesAt (p.id + 1) (fun _ => False) (execStmt n u.env u.stmt)
        {t with region := u.id + 1} :=
      ⟨fun _ _ => frame.replace _ _ _ (Access.withRegion ht.1 _) runs, frame.preserves _ (Access.withRegion ht.1 _) runs⟩
    exact atState.runUnit_replace H C

private theorem fixedComm {r : Nat} {A B : M w Flow} {P : State w → Prop} (H : Array Obj)
    (C : Array Binding) (fixed : ∀ s, P s → A s = .ok .normal (s.put r H C))
    (replace : ∀ s, P s → B (s.put r H C) = (B s).put r H C)
    (keep : ∀ s t f, P s → B s = .ok f t → P t) : CommuteOn P A B ∧ CommuteOn P B A := by
  constructor
  · intro s hs t final a b ha hb
    rw [fixed s hs] at ha
    cases ha
    rw [replace s hs] at hb
    cases ran : B s with
    | ok v mid =>
      rw [ran] at hb
      cases hb
      exact ⟨mid, rfl, fixed mid (keep s mid _ hs ran)⟩
    | _ => rw [ran] at hb; cases hb
  · intro s hs t final b a hb ha
    rw [fixed t (keep s t b hs hb)] at ha
    cases ha
    exact ⟨s.put r H C, fixed s hs, by rw [replace s hs, hb]; rfl⟩

private theorem Window.comm {p : Site} {ready : State w} {A pre crossed n} (window : Window p A ready pre crossed n)
    (rows : p.LinkedRows ready) (u : LinkedUnit) (hu : u ∈ crossed) :
    CommuteOn (p.domain A ready) (unitStep n p.unit) (unitStep n u) ∧
      CommuteOn (p.domain A ready) (unitStep n u) (unitStep n p.unit) := by
  if high : p.body.depth + 5 ≤ n then
    obtain ⟨H, C, applyRows⟩ := p.fixed ready rows n high
    exact fixedComm H C (fun s h => applyRows s h.2.1 h.2.2)
      (fun s h => window.replace u hu s h H C) (window.keep u hu)
  else
    constructor
    · intro s hs mid final a b pivot _
      exact (p.noEarly ready rows n (by omega) s hs.2.1 hs.2.2 a mid pivot).elim
    · intro s hs mid final b a crossedStep pivot
      have kept := window.keep u hu s mid b hs crossedStep
      exact (p.noEarly ready rows n (by omega) mid kept.2.1 kept.2.2 a final pivot).elim

/-- The same linked rows and root-key facts hold at both positions. An enum
that runs to completion updates only its unreachable region. At lower fuel
neither order can complete normally through it. -/
theorem Site.agrees (p : Site) {promises : List HostPromise} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {A : HeapNode → Prop} (checks : KeptPivot ready pre crossed p.unit A)
    (rows : p.LinkedRows ready) (region : ready.region = 0) (initial : p.roots ready)
    (preserve : ∀ w, HostPromise.Worlds promises w → ∀ n u, u ∈ pre ++ crossed → ∀ s t f,
      p.roots s → unitStep (W := w) n u s = .ok f t → p.roots t) :
    Agrees true promises ready (pre ++ crossed ++ [p.unit] ++ suffix) (pre ++ [p.unit] ++ crossed ++ suffix) := by
  have win (w : World) (hw : HostPromise.Worlds promises w) (display : Display) (n : Nat) :=
    window p (checks.forWorld w display) region initial n (preserve w hw n)
  have linkedRows (w : World) (display : Display) : p.LinkedRows (linkState w display ready) :=
    ⟨rows.heap, rows.cells, rows.undef⟩
  refine ⟨⟨fun w hw display n final => ?_, p.body.depth + 5, fun w hw display n high ⟨v, out, world, view⟩ => ?_⟩,
    fun _ => ⟨p.body.depth + 5, fun w hw display n high ⟨out, world, view⟩ => ?_⟩⟩
  · let Q := win w hw display n
    exact (runUnits_pivot n pre crossed suffix p.unit _ _ final Q.start Q.keep (Q.comm (linkedRows w display))).symm
  · let Q := win w hw display n
    obtain ⟨H, C, fixed⟩ := p.fixed _ (linkedRows w display) n high
    apply runUnits_pivot_throw n (p.id + 1) pre crossed suffix p.unit _ _ Q.start Q.keep
      (Q.comm (linkedRows w display)) (fun t ht => ⟨_, H, C, fixed t ht.2.1 ht.2.2⟩) Q.replace _ v out world view
    intro t ht value t' ran H C
    obtain ⟨access, safe⟩ := (checks.forWorld w display).throw crossed (fun _ h => List.mem_append_right _ h)
      t t' value ht.1 ran
    exact view_put access safe checks.away H C
  · let Q := win w hw display n
    obtain ⟨H, C, fixed⟩ := p.fixed _ (linkedRows w display) n high
    apply runUnits_pivot_stop n (p.id + 1) pre crossed suffix p.unit _ _ Q.start Q.keep
      (Q.comm (linkedRows w display)) (fun t ht => ⟨_, H, C, fixed t ht.2.1 ht.2.2⟩) Q.replace _ out world view
    intro t ht why t' ran H C
    have access := (checks.forWorld w display).stop crossed (fun _ h => List.mem_append_right _ h) t t' why ht.1 ran
    exact view_put access (fun _ h => by simp [Val.nodes] at h) checks.away H C

/-- Check the literal's keys and actual linked rows. The host-profile rule
only supplies transport of the individual root-key observations. -/
def checkMove? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) :
    Option (Except StructuralRefusal (PLift (Agrees true promises ready
      ((pre ++ crossed ++ [pivot] ++ suffix).map PreparedUnit.unit)
      ((pre ++ [pivot] ++ crossed ++ suffix).map PreparedUnit.unit)))) := do
  let ⟨site, matched⟩ ← site? pivot.unit
  if offered : site.body.keys.all (fun k => promises.contains (.objectPrototypeOwnAbsent k)) then
    let ⟨rows⟩ ← site.rows? ready
    let ⟨roots⟩ ← site.roots? ready
    if region : ready.region = 0 then
      return do
        let ⟨kept⟩ ← checkWindow ready incoming pre crossed pivot.unit
        return ⟨by
          obtain ⟨A, checks⟩ := kept
          have checkSite := matched.symm ▸ checks
          have same := site.agrees (suffix := suffix.map PreparedUnit.unit) checkSite rows region roots
            (fun w hw n u _ s t f initial ran => site.preserveKeys initial (fun k member absent => by
              obtain ⟨mid, exec, rfl⟩ := runUnit_ok ran
              have supplied := List.contains_iff_mem.mp (List.all_eq_true.mp offered k member)
              have post := execStmt_preservesRootOwnAbsent n u.env u.stmt { s with region := u.id + 1 }
                (Nat.succ_ne_zero _) (hw (.objectPrototypeOwnAbsent k) supplied) absent
              rw [exec] at post
              exact post))
          simpa only [List.map_append, List.map_cons, List.map_nil, matched] using same⟩
    else none
  else none

end CoreJS.OrdinaryEnum
