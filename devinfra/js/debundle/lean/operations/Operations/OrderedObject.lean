module

public import Operations.MachineScope

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame}

private abbrev rest (e : Env) (a : Addr) (ps : List PropDef) (k : List Frame) :=
  Frame.propsRest e a ps :: .objectDone a :: k

private theorem unwindRest (ret : Returns w k l) (a : Addr) (ps : List PropDef)
    (n : Nat) (v : Val) :
    (Machine.run true n (.raise v, rest e a ps k) : M w Ret) =
      Machine.run true n (.raise v, rest e' a ps l) := by
  match n with
  | 0 | 1 => rfl
  | n+2 => exact ret.raised n v

private abbrev Remaining (w : World) (e e' : Env) (a : Addr) (ps : List PropDef)
    (k l : List Frame) :=
  ∀ n, (Machine.run true n (.props e a ps, .objectDone a :: k) : M w Ret) =
    Machine.run true n (.props e' a ps, .objectDone a :: l)

/-- CreateDataPropertyOrThrow (#sec-createdatapropertyorthrow),
CopyDataProperties (#sec-copydataproperties) and the prototype setter
consume the operand before visiting the tail. Use the frame's own action;
a throw skips the tail and unwinds with all effects up to that point. -/
private theorem write (ret : Returns w k l) {a : Addr} {ps : List PropDef}
    (tail : Remaining w e e' a ps k l) (frame : Frame)
    (value : ∀ n v, ∃ action : M w Unit,
      resume (hooks w n) (.val v) frame = (do action; give .unit))
    (raised : ∀ stack n v,
      (Machine.run true (n+1) (.raise v, frame :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) :
    Returns w (frame :: rest e a ps k) (frame :: rest e' a ps l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      change advance (rest e a ps k) n (resume (hooks w n) (.val v) frame) =
        advance (rest e' a ps l) n (resume (hooks w n) (.val v) frame)
      obtain ⟨action, same⟩ := value n v
      rw [same]
      refine advanceBind (unwindRest ret a ps n) rfl fun _ => ?_
      cases n with
      | zero => rfl
      | succ n => exact tail n
  · intro n t
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised]; exact unwindRest ret a ps n t

/-- PropertyDefinitionEvaluation (#sec-runtime-semantics-propertydefinitionevaluation)
for data fields. ToPropertyKey (#sec-topropertykey) uses the machine's
toKey subset; conversion precedes value evaluation. -/
private theorem field {a : Addr} {ps : List PropDef} {key value : Expr}
    (ret : Returns w k l) (tail : Remaining w e e' a ps k l)
    (rhs : Scoped value) (agree : Agree value.free e e') :
    Returns w (.propKey e a (.init key value) :: rest e a ps k)
      (.propKey e' a (.init key value) :: rest e' a ps l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      change advance (rest e a ps k) n (resume (hooks w n) (.val v) (.propKey e a (.init key value))) =
        advance (rest e' a ps l) n (resume (hooks w n) (.val v) (.propKey e' a (.init key value)))
      simp only [resume, Ret.val?, pure_bind]
      refine advanceBind (unwindRest ret a ps n) rfl fun name => ?_
      exact rhs agree (write ret tail (.propValue a name)
        (fun _ v => ⟨createData a name v, rfl⟩) (fun _ _ _ => rfl)) n
  · intro n t
    cases n with
    | zero => rfl
    | succ n => exact unwindRest ret a ps n t

/-- PropertyDefinitionEvaluation (#sec-runtime-semantics-propertydefinitionevaluation).
Only keys execute at definition time for methods and accessors. MakeMethod
(#sec-makemethod) installs the literal as [[HomeObject]]; the machine's
makeClassMethod captures the free cells and applies SetFunctionName
(#sec-setfunctionname) to modeled string and well-known symbol keys.
Keys may alias: the machine defines each descriptor in source order. -/
inductive Fields : List PropDef → Prop where
  | nil : Fields []
  /-- PropertyDefinitionEvaluation (#sec-runtime-semantics-propertydefinitionevaluation)
  uses [[SetPrototypeOf]] on the fresh object for an object or null operand.
  CoreJS ignores primitive operands and declines opaque host values.
  A computed key named "__proto__" remains a data field. -/
  | proto {source ps} : Scoped source → Fields ps → Fields (.proto source :: ps)
  | spread {source excluded ps} : Scoped source → Fields ps → Fields (.spread source excluded :: ps)
  | cons {key value ps} : Scoped key → Scoped value → Fields ps → Fields (.init key value :: ps)
  | method {key f ps} : Scoped key → Fields ps → Fields (.method key f :: ps)
  | getter {key f ps} : Scoped key → Fields ps → Fields (.getter key f :: ps)
  | setter {key f ps} : Scoped key → Fields ps → Fields (.setter key f :: ps)

private theorem visit {ps : List PropDef} (fields : Fields ps)
    (agree : Agree (freeProps ps) e e') (ret : Returns w k l) (a : Addr) :
    Remaining w e e' a ps k l := by
  induction fields with
  | nil =>
    intro n
    match n with
    | 0 | 1 => rfl
    | n+2 => exact ret.value n (.obj a)
  | @spread source excluded ps operand _ ih | @proto source ps operand _ ih =>
    have tail := ih (agree.mono fun x hx => List.mem_append_right _ hx)
    have input : Agree source.free e e' := agree.mono fun x hx => List.mem_append_left _ hx
    intro n
    cases n with
    | zero => rfl
    | succ n =>
      refine operand input (write ret tail _ ?_ (fun _ _ _ => rfl)) n
      intro m v
      simp only [resume, Ret.val?, pure_bind]
      first
      | exact ⟨_, rfl⟩
      | cases v <;> first | exact ⟨_, rfl⟩ | exact ⟨pure (), rfl⟩
  | @cons key value ps sk sv _ ih =>
    have tail := ih (agree.mono fun x hx => List.mem_append_right _ hx)
    have hk : Agree key.free e e' := agree.mono fun x hx =>
      List.mem_append_left _ (List.mem_append_left _ hx)
    have hv : Agree value.free e e' := agree.mono fun x hx =>
      List.mem_append_left _ (List.mem_append_right _ hx)
    intro n
    cases n with
    | zero => rfl
    | succ n => exact sk hk (field (key := key) ret tail sv hv) n
  | @method key f ps sk _ ih | @getter key f ps sk _ ih | @setter key f ps sk _ ih =>
    have tail := ih (agree.mono fun x hx => List.mem_append_right _ hx)
    have hk : Agree key.free e e' := agree.mono fun x hx =>
      List.mem_append_left _ (List.mem_append_left _ hx)
    have body : Agree f.free e e' := agree.mono fun x hx =>
      List.mem_append_left _ (List.mem_append_right _ hx)
    intro n
    cases n with
    | zero => rfl
    | succ n =>
      refine sk hk (k := .propKey e a _ :: rest e a ps k) (l := .propKey e' a _ :: rest e' a ps l) ?_ n
      constructor
      · intro r v
        cases r with
        | zero => rfl
        | succ r =>
          change advance (rest e a ps k) r (resume (hooks w r) (.val v) (.propKey e a _)) =
            advance (rest e' a ps l) r (resume (hooks w r) (.val v) (.propKey e' a _))
          simp only [resume, Ret.val?, pure_bind, makeClassMethod_agree body]
          have raised := unwindRest (e := e) (e' := e') ret a ps r
          refine advanceBind raised rfl fun _ => ?_
          refine advanceBind raised rfl fun _ => ?_
          refine advanceBind raised rfl fun _ => ?_
          cases r with
          | zero => rfl
          | succ r => exact tail r
      · intro r v
        cases r with
        | zero => rfl
        | succ r => exact unwindRest ret a ps r v

/-- Object Initializer evaluation (#sec-object-initializer-runtime-semantics-evaluation).
OrdinaryObjectCreate (#sec-ordinaryobjectcreate) uses %Object.prototype%
before any key is evaluated, even for an empty list. -/
theorem Scoped.obj {ps : List PropDef} (fields : Fields ps) : Scoped (.obj ps) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    let create : M w Addr := alloc { proto := some objectProto, props := [] }
    let start (env : Env) : M w Next := do
      let a ← create
      pure (.props env a ps, [.objectDone a])
    let run (env : Env) (stack : List Frame) : M w Ret :=
      Next.over stack <$> guarded (start env) >>= Machine.run true n
    change run e k = run e' l
    funext s
    simp only [run, start, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases create s with
    | ok a next => exact congrFun (visit fields agree ret a n) next
    | throw v next => exact congrFun (ret.raised n v) next
    | _ => rfl

end EsmSplit.Approaches.Operations.MachineScope

end
