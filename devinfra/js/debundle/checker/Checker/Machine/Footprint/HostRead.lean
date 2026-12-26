module

public import Checker.Machine.Footprint.Run
import EsmSplit.CoreJS.StableIntrinsicDescriptor

public section

/-! Reads that the host answers.

Each operation asks for an answer and lists it among the points it reads.
Whoever uses the footprint must show that the host gives that answer. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : State World.probe}

/-- The facts to assume about the host. -/
structure Answers where
  read : HostRef → Option HostValue := fun _ => none
  absent : String → Bool := fun _ => false

/-- One host read, before its value is resolved to a modeled object. -/
def hostRef? (answers : Answers) (ref : HostRef) : Search (Run s (fun w => (readHostRef ref : M w Val))) :=
  match answers.read ref with
  | none => failure
  | some value => return ⟨[.answer (.read ref value)], [], .ok value.val, fun _ t _ _ => ⟨trivial, fun host =>
      readHostRef_direct t (host (.read ref value) (by simp))⟩⟩

private def globalTypeof? (answers : Answers) (name : String) :
    Search (Run s (fun w => (observeGlobalTypeof name : M w Val))) :=
  if answers.absent name then
    return ⟨[.answer (.absent name)], [], .ok (.str TypeofTag.undefined.text), fun _ t _ _ => ⟨trivial, fun host =>
      have facts := host (.absent name) (by simp)
      observeGlobalTypeof_absent t facts.1 facts.2⟩⟩
  else failure

private theorem observed_plain {w : World} {v : Val} (plain : modeledRealmAddr? v = none) (ref : HostRef) {t u : State w}
    (read : readHostRef ref t = .ok v u) : readObservedRef ref t = .ok v u := by
  have noFunction : (v == .host IntrinsicName.functionPrototypeToString) = false := by
    cases h : (v == .host IntrinsicName.functionPrototypeToString)
    · rfl
    · simp [modeledRealmAddr?, h] at plain
  have noInteger : integerViewRealmAddr? v = none := by
    cases h : integerViewRealmAddr? v with
    | none => rfl
    | some _ => simp [modeledRealmAddr?, h, noFunction, Option.orElse] at plain
  have noError : errorRealmAddr? v = none := by
    simpa [modeledRealmAddr?, noFunction, noInteger, Option.orElse] using plain
  simp only [readObservedRef, M.bind_apply, read, noFunction, Bool.false_eq_true, ite_false, noInteger, noError,
    Option.elim, ite_self]
  rfl

/-- GetValue on a global reference. An identity that the realm models as a
heap object depends on the realm, so it has no footprint. -/
def observedRef? (answers : Answers) (ref : HostRef) : Search (Run s (fun w => (readObservedRef ref : M w Val))) := do
  let read ← hostRef? (s := s) answers ref
  match out : read.outcome with
  | .ok v =>
    if plain : modeledRealmAddr? v = none then
      return ⟨read.reads, read.edits, .ok v, fun w t region agree =>
        ⟨(read.runs w t region agree).1, fun host => observed_plain plain ref (by
          rw [(read.runs w t region agree).2 host, out]; rfl)⟩⟩
    else failure
  | _ => failure

private theorem blind_check {w : World} (c : Bool) (v : Val) (why : String) :
    Blind (w := w) (if c = true then pure v else unknown why) (if c = true then pure v else unknown why) := by
  cases c
  · exact blind_unknown _
  · exact blind_pure _

private def symbolMember? (answers : Answers) (k : String) : Search (Run s (fun w => (symbolMember k : M w Val))) :=
  match found : WellKnownSymbol.ofMember? k with
  | some sym => do
    let value : Run s (fun w => (if sym.inEveryRealm then pure (.symbol (.wellKnown sym))
        else do
          if (← readHostRef (.property IntrinsicName.symbol k)) == .host sym.description then
            pure (.symbol (.wellKnown sym))
          else unknown s!"ambient {sym.description} has an unsupported identity" : M w Val)) ←
      Run.branch (fun _ => return .ret _) fun _ => do
        (← hostRef? answers (.property IntrinsicName.symbol k)).then_ fun _ _ => blind_check _ _ _
    return value.cast fun _ _ _ _ => by simp only [symbolMember, found]
  | none => do
    let value : Run s (fun w => (if k == "prototype" then pure (.host Symbol.prototypeHandle)
        else unknown "a property of host value %Symbol%" : M w Val)) ← Run.ofBlind fun _ => blind_check _ _ _
    return value.cast fun _ _ _ _ => by simp only [symbolMember, found]

private def prototype? (answers : Answers) (constructor owner handle : String) (prototype : Addr) :
    Search (Run s (fun w => (readIntrinsicPrototype constructor owner handle prototype : M w Val))) := do
  (← hostRef? answers (.property owner "prototype")).then_ fun _ _ => blind_check _ _ _

/-- The fixed `prototype` of `Map` and `Set`, or the host's own answer. -/
private def fixedMember? (answers : Answers) (name k : String) : Search (Run s (fun w =>
    (if name == CollectionKind.map.identity && k == "prototype" then pure (.obj (collectionProto .map))
      else if name == CollectionKind.set.identity && k == "prototype" then pure (.obj (collectionProto .set))
      else readObservedRef (.property name k) : M w Val))) :=
  Run.branch (fun _ => return .ret _) fun _ => Run.branch (fun _ => return .ret _) fun _ => observedRef? answers _

private def inheritedMember? (answers : Answers) (name k : String) : Search (Run s (fun w =>
    (if let some expected := HostPremises.inheritedFunctionMethod? name k then readInheritedHostMethod name k expected
      else if name == CollectionKind.map.identity && k == "prototype" then pure (.obj (collectionProto .map))
      else if name == CollectionKind.set.identity && k == "prototype" then pure (.obj (collectionProto .set))
      else readObservedRef (.property name k) : M w Val))) :=
  match found : HostPremises.inheritedFunctionMethod? name k with
  | some _ => failure
  | none => do return (← fixedMember? answers name k).cast fun _ _ _ _ => by simp only [found]

private def constantMember? (answers : Answers) (name k : String) : Search (Run s (fun w =>
    (match intrinsicConstant? name k with
      | some value => pure value.val
      | none =>
        if name == IntrinsicName.object && k == "prototype" then
          readIntrinsicPrototype "Object" IntrinsicName.object Object.prototypeHandle objectProto
        else if name == IntrinsicName.array && k == "prototype" then
          readIntrinsicPrototype "Array" IntrinsicName.array Array.prototypeHandle arrayProto
        else if name == IntrinsicName.function && k == "prototype" then
          readIntrinsicPrototype "Function" IntrinsicName.function Function.prototypeHandle functionProto
        else if name == Error.identity && k == "prototype" then
          readIntrinsicPrototype "Error" Error.identity Error.prototypeHandle errorProto
        else if name == DOMException.identity && k == "prototype" then
          readIntrinsicPrototype "DOMException" DOMException.identity DOMException.prototypeHandle domExceptionHostProto
        else if let some expected := HostPremises.inheritedFunctionMethod? name k then
          readInheritedHostMethod name k expected
        else if name == CollectionKind.map.identity && k == "prototype" then pure (.obj (collectionProto .map))
        else if name == CollectionKind.set.identity && k == "prototype" then pure (.obj (collectionProto .set))
        else readObservedRef (.property name k) : M w Val))) :=
  match intrinsicConstant? name k with
  | some value => return .ret value.val
  | none =>
    Run.branch (fun _ => prototype? answers _ _ _ _) fun _ =>
    Run.branch (fun _ => prototype? answers _ _ _ _) fun _ =>
    Run.branch (fun _ => prototype? answers _ _ _ _) fun _ =>
    Run.branch (fun _ => prototype? answers _ _ _ _) fun _ =>
    Run.branch (fun _ => prototype? answers _ _ _ _) fun _ => inheritedMember? answers name k

/-- [[Get]] with a string key on a host object: an intrinsic, a namespace or
the page. A method inherited from `Function.prototype` also depends on that
object, and has no footprint yet. -/
def hostMember? (answers : Answers) (name k : String) : Search (Run s (fun w => (hostMember name k : M w Val))) := do
  let member : Run s (fun w => (if observedHostProperty name k then readObservedRef (.property name k)
      else if name == IntrinsicName.symbol then symbolMember k
      else match intrinsicConstant? name k with
      | some value => pure value.val
      | none =>
        if name == IntrinsicName.object && k == "prototype" then
          readIntrinsicPrototype "Object" IntrinsicName.object Object.prototypeHandle objectProto
        else if name == IntrinsicName.array && k == "prototype" then
          readIntrinsicPrototype "Array" IntrinsicName.array Array.prototypeHandle arrayProto
        else if name == IntrinsicName.function && k == "prototype" then
          readIntrinsicPrototype "Function" IntrinsicName.function Function.prototypeHandle functionProto
        else if name == Error.identity && k == "prototype" then
          readIntrinsicPrototype "Error" Error.identity Error.prototypeHandle errorProto
        else if name == DOMException.identity && k == "prototype" then
          readIntrinsicPrototype "DOMException" DOMException.identity DOMException.prototypeHandle domExceptionHostProto
        else if let some expected := HostPremises.inheritedFunctionMethod? name k then
          readInheritedHostMethod name k expected
        else if name == CollectionKind.map.identity && k == "prototype" then pure (.obj (collectionProto .map))
        else if name == CollectionKind.set.identity && k == "prototype" then pure (.obj (collectionProto .set))
        else readObservedRef (.property name k) : M w Val)) ←
    Run.branch (fun _ => observedRef? answers _) fun _ =>
    Run.branch (fun _ => symbolMember? answers k) fun _ => constantMember? answers name k
  return member.cast fun _ _ _ _ => rfl

/-- [[Get]] on a host object. -/
def getHost? (answers : Answers) (n : Nat) (name : String) (key : Val) :
    Search (Run s (fun w => (getProp (Machine.call n) (.host name) key : M w Val))) :=
  match key with
  | .str text =>
    match text.toString? with
    | none => failure
    | some k =>
      if same : text = (k : JSString) then do
        return (← hostMember? answers name k).cast fun _ _ _ _ => by subst same; rfl
      else failure
  | _ => failure

/-- BigInt literals, and primitive steps that only read the host. -/
def hostPrim? (answers : Answers) (call : ∀ w, Call w) (p : Prim) (args : List Val) :
    Search (Run s (fun w => prim (call w) p args)) :=
  match p with
  | .bigint n => return (Run.ret (.bigint n)).cast fun _ _ _ _ => rfl
  | .iteratorSymbol => return (Run.ret (.symbol (.wellKnown .iterator))).cast fun _ _ _ _ => rfl
  | .globalTypeof name => do return (← globalTypeof? answers name).cast fun _ _ _ _ => rfl
  | .globalRef name => do return (← observedRef? answers (.binding name)).cast fun _ _ _ _ => rfl
  | .importMeta key => do return (← hostRef? answers (.importMeta key)).cast fun _ _ _ _ => rfl
  | .wellKnownSymbol sym => do
    return (← (← hostRef? answers (.property "Symbol" sym.member)).then_
      (g := fun w value => (if value == .host sym.description then pure (.symbol (.wellKnown sym))
        else unknown s!"ambient {sym.description} has an unsupported identity" : M w Val))
      fun _ _ => blind_check _ _ _).cast fun _ _ _ _ => rfl
  | _ => failure

end Debundle.Checker.Footprint
end
