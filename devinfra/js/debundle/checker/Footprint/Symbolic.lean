module

public import Checker.Footprint.Run
import CoreJS.Runtime.OwnDataRead

public section

/-! A computation that may carry symbols.

`Symbolic s m` is a `Run` that holds under every valuation: `m w σ` works
on the data that `σ` gives, and the reads, edits and outcome are the probe's
with symbols replaced by their values. Only the operations below pass a
symbol on. Every other step is a `Run`, and `lift?` accepts it when nothing
it reads, writes or returns contains a symbol. No step can therefore inspect
one. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {α β : Type} [Fill α] [Fill β] {s : Probe}

/-- A thrown value never holds a symbol. -/
@[expose] def Outcome.fill (σ : Valuation) : Outcome α → Outcome α
  | .ok v => .ok (Fill.fill σ v)
  | o => o

structure Symbolic (s : Probe) (m : ∀ w, Valuation → M w α) where
  reads : List Point
  edits : List Edit
  outcome : Outcome α
  runs : ∀ w σ (t : State w), t.region = s.region → Agree σ reads s.state t →
    FitsAll (fillAll σ edits) t ∧ (Answered reads t → m w σ t = (outcome.fill σ).at (runAll (fillAll σ edits) t))

/-- A literal step. The checks make its result independent of the valuation. -/
def Run.lift? {m : ∀ w, M w α} (a : Run s m) : Search (Symbolic s (fun w _ => m w)) :=
  if plain : a.reads.all (s.view · |>.closed) = true ∧ a.edits.all Edit.closed = true ∧
      (match a.outcome with | .ok v => closed v | _ => true) = true then
    return ⟨a.reads, a.edits, a.outcome, fun w σ t region agree => by
      have alike := agree.closed (by simpa only [s.view_state] using plain.1)
      rw [fillAll_closed plain.2.1]
      refine ⟨(a.runs w t region alike).1, fun host => ((a.runs w t region alike).2 host).trans ?_⟩
      have value := plain.2.2
      cases out : a.outcome with
      | ok v => simp only [out] at value; rw [Outcome.fill, Fill.fixed value]
      | _ => rfl⟩
  else failure

namespace Symbolic

variable {m : ∀ w, Valuation → M w α}

theorem fits (a : Symbolic s m) : FitsAll a.edits s.state := by
  have := (a.runs _ Valuation.identity s.state s.state_region (.refl _ _)).1
  rwa [fillAll_same] at this

/-- Read as a literal step, where a symbol is the host identity it is written as. -/
def run {m : ∀ w, M w α} (a : Symbolic s (fun w _ => m w)) : Run s m :=
  ⟨a.reads, a.edits, a.outcome, fun w t region alike => by
    have := a.runs w Valuation.identity t region alike.agree
    rw [fillAll_same] at this
    refine ⟨this.1, fun host => (this.2 host).trans ?_⟩
    cases a.outcome <;> simp only [Outcome.fill, Fill.same]⟩

def cast {m' : ∀ w, Valuation → M w α} (a : Symbolic s m)
    (same : ∀ w σ (t : State w), t.region = s.region → Agree σ a.reads s.state t → m' w σ t = m w σ t) : Symbolic s m' :=
  ⟨a.reads, a.edits, a.outcome, fun w σ t region agree =>
    ⟨(a.runs w σ t region agree).1, fun host =>
      (same w σ t region agree).trans ((a.runs w σ t region agree).2 host)⟩⟩

def bind {g : ∀ w, Valuation → α → M w β} (a : Symbolic s m)
    (next : ∀ v, Search (Symbolic (s.runAll a.edits) (fun w σ => g w σ (fill σ v)))) :
    Search (Symbolic s (fun w σ => m w σ >>= g w σ)) :=
  match h : a.outcome with
  | .ok v => do
    let b ← next v
    return ⟨merge (b.reads.flatMap (beforeAll a.edits)) a.reads, a.edits ++ b.edits, b.outcome, by
      intro w σ t region agree
      have first := a.runs w σ t region (agree.mono fun p mem => mem_merge.mpr (.inr mem))
      have second := b.runs w σ (runAll (fillAll σ a.edits) t) (by simp [region]) fun p mem => by
        rw [s.runAll_state]
        exact agreesAll a.fits first.1 fun q inner =>
          agree q (mem_merge.mpr (.inl (List.mem_flatMap.mpr ⟨p, mem, inner⟩)))
      rw [fillAll_append]
      refine ⟨fitsAll_append.mpr ⟨first.1, second.1⟩, fun host => ?_⟩
      rw [M.bind_apply, first.2 (host.mono fun p mem => mem_merge.mpr (.inr mem)), h, runAll_append]
      exact second.2 (host.mono fun p mem => mem_merge.mpr (.inl mem)).after⟩
  | .throw v => return ⟨a.reads, a.edits, .throw v, fun w σ t region agree =>
      ⟨(a.runs w σ t region agree).1, fun host => by
        rw [M.bind_apply, (a.runs w σ t region agree).2 host, h]; rfl⟩⟩
  | .fuel => return ⟨a.reads, a.edits, .fuel, fun w σ t region agree =>
      ⟨(a.runs w σ t region agree).1, fun host => by
        rw [M.bind_apply, (a.runs w σ t region agree).2 host, h]; rfl⟩⟩

def ret (v : α) : Symbolic s (fun w σ => (pure (fill σ v) : M w α)) :=
  ⟨[], [], .ok v, fun _ _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩

/-- Continue with a value that no symbol reaches. Like `Run.then_`, this
does not build the store after `a`. -/
def then_ {g : ∀ w, α → M w β} (a : Symbolic s m) (h : ∀ v w, Blind (g World.probe v) (g w v)) :
    Search (Symbolic s (fun w σ => m w σ >>= g w)) :=
  match first : a.outcome with
  | .ok v =>
    if plain : closed v = true then
      have after {w σ} {t : State w} (region : t.region = s.region) (agree : Agree σ a.reads s.state t)
          (host : Answered a.reads t) :
          (m w σ >>= g w) t = moved (g World.probe v s.base) (runAll (fillAll σ a.edits) t) := by
        rw [M.bind_apply, (a.runs w σ t region agree).2 host, first]
        change g w (fill σ v) _ = _
        rw [Fill.fixed plain σ]
        exact h v w s.base _
      match last : g World.probe v s.base with
      | .ok x _ =>
        if value : closed x = true then
          return ⟨a.reads, a.edits, .ok x, fun w σ t region agree =>
            ⟨(a.runs w σ t region agree).1, fun host => by
              rw [after region agree host, last, Outcome.fill, Fill.fixed value σ]; rfl⟩⟩
        else failure
      | .throw x _ => return ⟨a.reads, a.edits, .throw x, fun w σ t region agree =>
          ⟨(a.runs w σ t region agree).1, fun host => by rw [after region agree host, last]; rfl⟩⟩
      | .fuel => return ⟨a.reads, a.edits, .fuel, fun w σ t region agree =>
          ⟨(a.runs w σ t region agree).1, fun host => by rw [after region agree host, last]; rfl⟩⟩
      | .unknown .. | .violated _ => failure
    else failure
  | .throw x => return ⟨a.reads, a.edits, .throw x, fun w σ t region agree =>
      ⟨(a.runs w σ t region agree).1, fun host => by
        rw [M.bind_apply, (a.runs w σ t region agree).2 host, first]; rfl⟩⟩
  | .fuel => return ⟨a.reads, a.edits, .fuel, fun w σ t region agree =>
      ⟨(a.runs w σ t region agree).1, fun host => by
        rw [M.bind_apply, (a.runs w σ t region agree).2 host, first]; rfl⟩⟩

/-- Pass the result on inside other data. -/
def map (a : Symbolic s m) (f : α → β) (g : Valuation → α → β) (same : ∀ σ v, g σ (fill σ v) = fill σ (f v)) :
    Symbolic s (fun w σ => m w σ >>= fun v => (pure (g σ v) : M w β)) :=
  ⟨a.reads, a.edits, (match a.outcome with
    | .ok v => .ok (f v)
    | .throw v => .throw v
    | .fuel => .fuel), fun w σ t region agree => ⟨(a.runs w σ t region agree).1, fun host => by
      rw [M.bind_apply, (a.runs w σ t region agree).2 host]
      cases a.outcome with
      | ok v => exact congrArg (Res.ok · _) (same σ v)
      | _ => rfl⟩⟩

end Symbolic

/-! ## Operations that pass a symbol on -/

/-- Allocate an object whose fields may be symbols. -/
def allocOpen? (probe : Obj) : Search (Symbolic s (fun w σ => (alloc (fill σ probe) : M w Addr))) :=
  match row : (s.objects? s.region).map Array.size with
  | none => failure
  | some n => return ⟨[.objectCount s.region], [.alloc ⟨s.region, n⟩ probe], .ok ⟨s.region, n⟩, by
      intro w σ t region agree
      have size := (agree.objectCount (by simp)).trans (s.state_heap _ ▸ row)
      exact ⟨⟨size, trivial⟩, fun _ => region ▸ alloc_next (fill σ probe) (region ▸ size)⟩⟩

/-- GetValue on a binding. The engine's own error for an uninitialized
binding differs between worlds, so that read has no footprint. -/
def readVar? (env : Env) (x : Name) : Search (Symbolic s (fun w _ => (readVar env x : M w Val))) :=
  match bound : env.vars.lookup x with
  | none => failure
  | some a =>
    match live : s.cellAt a with
    | some ⟨some v, _⟩ => return ⟨[.binding a], [], .ok v, fun w σ t _ agree => ⟨trivial, fun _ => by
        have here := agree.binding (a := a) (by simp)
        rw [s.state_cellAt, live] at here
        simp only [readVar, bound, M.bind_apply, getState, here]; rfl⟩⟩
    | _ => failure

/-- PutValue also reads its target: it must be initialized and mutable. -/
def writeVar? (env : Env) (x : Name) (v : Val) :
    Search (Symbolic s (fun w σ => (writeVar env x (fill σ v) : M w Unit))) :=
  match bound : env.vars.lookup x with
  | none => failure
  | some a =>
    match live : s.cellAt a with
    | some ⟨some _, true⟩ => return ⟨[.binding a], [.assign a v], .ok (), fun w σ t _ agree =>
        ⟨⟨trivial, trivial⟩, fun _ => by
          have here := agree.binding (a := a) (by simp)
          rw [s.state_cellAt, live] at here
          simp only [writeVar, bound, M.bind_apply, getState, here]; rfl⟩⟩
    | _ => failure

def initOpen? (env : Env) (x : Name) (v : Val) :
    Search (Symbolic s (fun w σ => (initVar env x (fill σ v) : M w Unit))) :=
  match bound : env.vars.lookup x with
  | none => failure
  | some a => return ⟨[], [.assign a v], .ok (), fun w σ t _ _ =>
      ⟨⟨trivial, trivial⟩, fun _ => by simp only [initVar, bound]; rfl⟩⟩

/-- OrdinaryGet on an own property. An accessor needs a proof of the whole call;
callers that can only handle data properties omit that callback. -/
def getOwn? (n : Nat) (base key : Val)
    (getter : ∀ g a : Addr, Search (Symbolic s (fun w _ =>
      (Machine.call n (.obj g) (.obj a) [] : M w Val))) := fun _ _ => failure)
    (other : Unit → Search (Symbolic s (fun w _ =>
      (getProp (Machine.call n) base key : M w Val))) := fun _ => failure) :
    Search (Symbolic s (fun w _ => (getProp (Machine.call n) base key : M w Val))) :=
  match base, key with
  | .obj a, .str text =>
    match text.toString? with
    | none => other ()
    | some name =>
      if same : text = (name : JSString) then
        match found : s.objAt a with
        | none => other ()
        | some o =>
          match plain : o.proxy, own : o.props.lookup (.str name) with
          | none, some (.data v writable e c) =>
            return ⟨[.object a], [], .ok v, fun w σ t _ agree => ⟨trivial, fun _ => by
              subst same
              have here := agree.object (a := a) (by simp)
              rw [s.state_objAt, found] at here
              refine getProp_ownData (o := fill σ o) (v := fill σ v) (w := writable) (e := e) (c := c) _ here plain ?_
              exact (lookup_fill σ o.props (.str name)).trans (by rw [own]; rfl)⟩⟩
          | none, some (.accessor (.obj g) setter e c) => do
            let body ← getter g a
            return ⟨merge body.reads [.object a], body.edits, body.outcome, fun w σ t region agree => by
              subst same
              have here := agree.object (a := a) (mem_merge.mpr (.inr (by simp)))
              rw [s.state_objAt, found] at here
              have prop : (fill σ o).props.lookup (.str name) = some (.accessor (.obj g) setter e c) :=
                (lookup_fill σ o.props (.str name)).trans (by rw [own]; rfl)
              rw [getProp_ownGetter _ here plain prop]
              obtain ⟨fits, ran⟩ := body.runs w σ t region (agree.mono fun _ h => mem_merge.mpr (.inl h))
              exact ⟨fits, fun host => ran (host.mono fun _ h => mem_merge.mpr (.inl h))⟩⟩
          | _, _ => other ()
      else other ()
  | _, _ => other ()

/-- CreateDataProperty replaces a configurable property without comparing values. -/
private theorem define_open {current : Option Property} (free : current.all Property.configurable = true) (v : Val) :
    applyDesc current { kind := .data (.value v (some true)), enumerable := some true, configurable := some true } =
      .ok (some (.data v true true true)) := by
  cases current with
  | none => rfl
  | some p =>
    cases p <;> simp only [Option.all_some, Property.configurable] at free <;>
      first | (cases free; done) | (subst free; rfl)

private theorem createData_open {w : World} {t : State w} {a : Addr} {o : Obj} (here : t.objAt a = some o)
    (own : a.region ≠ 0) (plain : o.kind = .ordinary) (grows : o.extensible = true) (fresh : o.forInRevision = none)
    (k : PropertyKey) (free : (o.props.lookup k).all Property.configurable = true) (v : Val) :
    createData a k v t =
      .ok () ((Edit.replace a { o with props := setOwn o.props k (.data v true true true) }).run t) := by
  have index : ownIndexWrite o k = some none := by simp [ownIndexWrite, Obj.integerView, Obj.array, plain]
  have object : getNonProxyObj a t = .ok o t := by simp only [getNonProxyObj, here, Obj.proxy, plain]; rfl
  simp only [createData, defineOwn, defineOwnWith, M.bind_apply, object, grows, Bool.not_true, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte, Obj.array, plain, ObjKind.array?, index, Option.isNone_some, define_open free]
  change writeObj a _ t = _
  rw [writeObj_of_region own, modifyObj_at here]
  simp only [Obj.withWrite, fresh, plain, grows, defineOwnProps, Option.getD_some]

/-- CreateDataProperty on an ordinary object outside the realm's own region. -/
def createField? (a : Addr) (k : PropertyKey) (v : Val) (own : a.region ≠ 0) :
    Search (Symbolic s (fun w σ => (createData a k (fill σ v) : M w Unit))) :=
  match found : s.objAt a with
  | none => failure
  | some o =>
    if ok : o.kind = .ordinary ∧ o.extensible = true ∧ o.forInRevision = none ∧
        (o.props.lookup k).all Property.configurable = true then
      return ⟨[.object a], [.replace a { o with props := setOwn o.props k (.data v true true true) }], .ok (),
        fun w σ t _ agree => by
          have here := agree.object (a := a) (by simp)
          rw [s.state_objAt, found] at here
          refine ⟨⟨by simp only [Edit.fill, Edit.Fits, here, Option.map_some, Option.isSome_some], trivial⟩, fun _ => ?_⟩
          refine (createData_open (o := fill σ o) here own ok.1 ok.2.1 ok.2.2.1 k ?_ (fill σ v)).trans ?_
          · refine (congrArg (Option.all Property.configurable) (lookup_fill σ o.props k)).trans ?_
            rw [Option.all_map]
            refine .trans ?_ ok.2.2.2
            congr 1
            funext p
            cases p <;> rfl
          · refine congrArg (fun ps => Res.ok () ((Edit.replace a { o with props := ps }).run t)) ?_
            exact setOwn_fill σ o.props k (.data v true true true)⟩
    else failure

end Debundle.Checker.Footprint
end
