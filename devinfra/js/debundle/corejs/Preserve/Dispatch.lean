module

public import CoreJS.Preserve.Reflection
public import CoreJS.Runtime.Dispatch
public import CoreJS.Runtime.EvalOps

public section

/-! # `Keeps` for host calls and primitive operations -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

/-! ## Runtime.Dispatch -/

attribute [local grind =] PromiseReaction.job inspectsHost Promise.pendingObject prototypeValue

@[grind ←] private theorem visible_mapPromise {f : PromiseSlot → PromiseSlot} {o : Obj} (h : Visible V f)
    (ho : Visible V o) : Visible V (o.mapPromise f) := by
  unfold Obj.mapPromise
  grind

@[grind ←] private theorem visible_react {reaction : PromiseReaction} {slot : PromiseSlot} (h : Visible V reaction)
    (hs : Visible V slot) : Visible V (slot.react reaction) := by
  cases slot <;> unfold PromiseSlot.react <;> grind

@[grind ←] private theorem visible_templateArrayObject {values : List Val} {raw : Option Val} (zero : V 0)
    (h : Visible V values) (hr : Visible V raw) : Visible V (templateArrayObject values raw) := by
  have := visible_arrayElements (property := fun (v, i) => (.str (toString i), .data v false true false)) h
    fun _ h => by simpa using h.1
  cases raw <;> simp_all [templateArrayObject, arrayProto.region_zero]

@[grind ←] private theorem visible_sparseArrayObject {holes : List Nat} {values : List Val} (zero : V 0)
    (h : Visible V values) : Visible V (sparseArrayObject holes values) := by
  have : Visible V ((values.zipIdx.filter fun (_, i) => !(holes.contains i)).map fun (v, i) =>
      (PropertyKey.str (toString i), Property.data v true true true)) :=
    .map fun entry mem => by simpa using (h.zipIdx entry (List.mem_filter.1 mem).1).1
  simp_all [sparseArrayObject, arrayProto.region_zero]

@[grind ←] theorem visible_capture {env : Env} {names : List Name} (h : Visible V env) : Visible V (env.capture names) := by
  have : Visible V (names.eraseDups.filterMap fun x => (env.vars.lookup x).map (x, ·)) :=
    .filterMap fun x _ => .optionMap fun a found => ⟨Plain.visible V x, h.vars.lookup a found⟩
  unfold Env.capture
  grind

@[grind ←] theorem visible_captureVars {env : Env} {names : List Name} (h : Visible V env) :
    Visible V (env.capture names).vars := (visible_capture h).vars
@[grind =] theorem capture_this {env : Env} {names : List Name} : (env.capture names).this = env.this := rfl

@[grind ←] theorem visible_displayName {name : DisplayName} : Visible V name.property := by
  cases name with
  | «scoped» _ key => cases key <;> simp [DisplayName.property]
  | _ => simp [DisplayName.property]

theorem objectIdentity.keeps {arg : Val} (h : Visible V arg) : Keeps (W := W) V (objectIdentity arg) (objectIdentity arg) :=
  .read fun _ _ => by unfold objectIdentity; grind

keeps_rule argumentsTagResult

theorem strictArgumentsReceiver.keeps {this : Val} (h : Visible V this) :
    Keeps (W := W) V (fun s => .ok (strictArgumentsReceiver s this) s) (fun s => .ok (strictArgumentsReceiver s this) s) :=
  .read fun _ _ => ⟨by unfold strictArgumentsReceiver; grind, rfl⟩

theorem withArgumentsTag.keeps {call call' : Call W} {callee this : Val} {fallback fallback' : M W Val}
    (zero : V 0)
    (hc : ∀ f this args, Visible V f → Visible V this → Visible V args → Keeps V (call f this args) (call' f this args))
    (ht : Visible V this) (hf : Keeps V fallback fallback') :
    Keeps V (withArgumentsTag call callee this fallback) (withArgumentsTag call' callee this fallback') := by
  unfold withArgumentsTag
  split
  · refine (strictArgumentsReceiver.keeps ht).bind fun a ha => ?_
    keeps
  · exact hf


theorem dispatchHost.keeps {state : State W} {name : HostIdentity} {this : Val} {args : List Val}
    {fallback fallback' : M W Val} (zero : V 0) (ht : Visible V this) (ha : Visible V args)
    (hf : Keeps V fallback fallback') :
    Keeps V (dispatchHost state name this args (fun op => op) fallback)
      (dispatchHost state name this args (fun op => op) fallback') := by
  unfold dispatchHost
  keeps

keeps_rule constructCollectionParent
keeps_rule constructHost
keeps_rule settlePending
keeps_rule promiseHandler
keeps_rule performPromiseThen
keeps_rule requireIteratorObject
keeps_rule prim

/-! ## Runtime.EvalOps -/

keeps_rule primitiveResult
keeps_rule conversionFailure
keeps_rule ordinaryPrimitiveStep
keeps_rule defaultPrimitive
keeps_rule liftBinaryResult
keeps_rule applyBinary
keeps_rule Flow.functionResult
keeps_rule makeSuperRef
keeps_rule getRef
keeps_rule putRef
keeps_rule selfScope
keeps_rule initSelf
keeps_rule addPrototype
keeps_rule makeFunc
keeps_rule makeClassMethod
keeps_rule makeOpaque

end CoreJS

end
