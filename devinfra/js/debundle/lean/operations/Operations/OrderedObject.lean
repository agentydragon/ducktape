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

/-- CreateDataPropertyOrThrow (#sec-createdatapropertyorthrow) acts on
the same receiver after the initializer. Only a normal write visits the
remaining properties; a throw unwinds with the post-write state. -/
private theorem write (ret : Returns w k l) {a : Addr} {ps : List PropDef}
    (tail : Remaining w e e' a ps k l) (key : PropertyKey) :
    Returns w (.propValue a key :: rest e a ps k) (.propValue a key :: rest e' a ps l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      let m : M w Unit := createData a key v
      let run (stack : List Frame) : M w Ret :=
        Next.over stack <$> guarded (do m; give .unit) >>= Machine.run true n
      change run (rest e a ps k) = run (rest e' a ps l)
      funext s
      simp only [run, map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases m s with
      | ok _ next =>
        cases n with
        | zero => rfl
        | succ n => exact congrFun (tail n) next
      | throw t next => exact congrFun (unwindRest (e := e) (e' := e') ret a ps n t) next
      | _ => rfl
  · intro n t
    cases n with
    | zero => rfl
    | succ n => exact unwindRest ret a ps n t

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
      let m : M w PropertyKey := toKey v
      let next (env : Env) : M w Next := do
        let name ← m
        pure (.expr env value, [.propValue a name])
      let run (env : Env) (stack : List Frame) : M w Ret :=
        Next.over (rest env a ps stack) <$> guarded (next env) >>= Machine.run true n
      change run e k = run e' l
      funext s
      simp only [run, next, map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases m s with
      | ok name t => exact congrFun (rhs agree (write ret tail name) n) t
      | throw t next => exact congrFun (unwindRest (e := e) (e' := e') ret a ps n t) next
      | _ => rfl
  · intro n t
    cases n with
    | zero => rfl
    | succ n => exact unwindRest ret a ps n t

/-- Evidence for every key and value, in source order. No assumption on
key uniqueness or the descriptors currently on the receiver. -/
inductive Fields : List PropDef → Prop where
  | nil : Fields []
  | cons {key value ps} : Scoped key → Scoped value → Fields ps → Fields (.init key value :: ps)

private theorem visit {ps : List PropDef} (fields : Fields ps)
    (agree : Agree (freeProps ps) e e') (ret : Returns w k l) (a : Addr) :
    Remaining w e e' a ps k l := by
  induction fields with
  | nil =>
    intro n
    match n with
    | 0 | 1 => rfl
    | n+2 => exact ret.value n (.obj a)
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
