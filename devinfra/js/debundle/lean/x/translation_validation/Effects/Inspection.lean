module

public import Effects.Domain

@[expose] public section

namespace Effects

/-- Callable candidates for implicit calls. The world may return a function, including a program
function it was handed earlier. Builtin paths can also name methods. -/
def hookCandidate (objs : Array Obj) (c : Nat) : Bool :=
  if c ≤ 1 then c == 1 else
    match (objs[c - 1]?.map (·.kind)).getD .world with
    | .plain | .array | .coll | .cell => false
    | .world | .func .. | .klass .. | .bound .. | .builtin _ => true

namespace Inspection

def opaqueContents (ob : Obj) : Bool :=
  ob.escaped || ob.fam.isSome || match ob.kind with
    | .world => true
    | .builtin path => path.startsWith "env:" || path.startsWith "vendor"
    | _ => false

/-- Node can call [a custom inspector](https://nodejs.org/api/util.html#custom-inspection-functions-on-objects)
on a nested value or through its prototype. A symbol key is computed, so a candidate in the
unknown-key bucket may be that method. The bucket also holds array and collection elements.
We conservatively include accessors and opaque contents, even under P3. A world-held object
can contain another object that defines its own inspector.

Follow stored values without invoking getters. A possible call makes the whole inspection
unknown, so we need no assumptions about depth, formatting options or what a hook returns. -/
def children (objs : Array Obj) (o : Nat) : Option (List Nat) :=
  match objs[o]? with
  | none => none
  | some ob =>
    if opaqueContents ob || !ob.acc.isEmpty || ob.any.any (hookCandidate objs) then none
    else some ((ob.proto :: ob.any :: ob.props.values).flatMap AV.objs)

def scan (objs : Array Obj) : Nat → Std.HashSet Nat → List Nat → Bool
  | _, _, [] => false
  | 0, _, _ :: _ => true
  | fuel + 1, seen, o :: rest =>
    if o ∈ seen then scan objs fuel seen rest
    else match children objs o with
      | none => true
      | some kids => scan objs fuel (seen.insert o) (kids ++ rest)

/-- Share the visited set across all arguments. Exhausting the work bound fails closed. -/
def mayRun (objs : Array Obj) (args : List AV) (fuel : Nat) : Bool :=
  scan objs fuel {} (args.flatMap AV.objs)

private theorem scan_closed {objs : Array Obj} {fuel : Nat} {seen : Std.HashSet Nat} {todo : List Nat}
    (clear : scan objs fuel seen todo = false) :
    ∃ done : Std.HashSet Nat, (∀ o ∈ seen, o ∈ done) ∧ (∀ o ∈ todo, o ∈ done) ∧
      ∀ o ∈ done, o ∉ seen → ∃ kids, children objs o = some kids ∧ ∀ k ∈ kids, k ∈ done := by
  induction fuel generalizing seen todo with
  | zero =>
    cases todo
    · exact ⟨seen, fun _ h => h, by simp, fun _ h fresh => (fresh h).elim⟩
    · contradiction
  | succ fuel ih =>
    cases todo with
    | nil => exact ⟨seen, fun _ h => h, by simp, fun _ h fresh => (fresh h).elim⟩
    | cons o rest =>
      simp only [scan] at clear
      split at clear
      · rename_i visited
        obtain ⟨done, old, tail, closed⟩ := ih clear
        exact ⟨done, old, List.forall_mem_cons.mpr ⟨old o visited, tail⟩, closed⟩
      · split at clear
        · contradiction
        · rename_i kids edge
          obtain ⟨done, old, pending, closed⟩ := ih clear
          refine ⟨done, fun p hp => old p (by simp [hp]), ?_, ?_⟩
          · exact List.forall_mem_cons.mpr ⟨old o (by simp), fun p hp => pending p (by simp [hp])⟩
          · intro p hp fresh
            by_cases h : p = o
            · subst p
              exact ⟨kids, edge, fun k hk => pending k (by simp [hk])⟩
            · exact closed p hp (by simp [fresh, Ne.symm h])

/-- A trace-only result covers every argument object. All covered objects have known
contents, no accessors and no callable under a possible symbol key. Every prototype,
computed value, element and named property stays inside the same set, even on cycles. -/
theorem mayRun_false_closed {objs : Array Obj} {args : List AV} {fuel : Nat}
    (clear : mayRun objs args fuel = false) :
    ∃ done : Std.HashSet Nat, (∀ v ∈ args, ∀ o ∈ AV.objs v, o ∈ done) ∧
      ∀ o ∈ done, ∃ ob, objs[o]? = some ob ∧ opaqueContents ob = false ∧ ob.acc = [] ∧
        (∀ c ∈ ob.any, hookCandidate objs c = false) ∧
        ∀ v ∈ ob.proto :: ob.any :: ob.props.values, ∀ k ∈ AV.objs v, k ∈ done := by
  obtain ⟨done, _, roots, closed⟩ := scan_closed (objs := objs) (seen := {}) (fuel := fuel)
    (todo := args.flatMap AV.objs) clear
  refine ⟨done, fun v hv o ho => roots o (List.mem_flatMap.mpr ⟨v, hv, ho⟩), ?_⟩
  intro o ho
  obtain ⟨kids, edge, covered⟩ := closed o ho (by simp)
  unfold children at edge
  split at edge
  · contradiction
  next ob found =>
    split at edge
    · contradiction
    next safe =>
      cases edge
      simp at safe
      refine ⟨ob, found, safe.1.1, safe.1.2, ?_,
        fun v hv k hk => covered k (List.mem_flatMap.mpr ⟨v, hv, hk⟩)⟩
      intro c hc
      obtain ⟨i, hi, rfl⟩ := Array.mem_iff_getElem.mp hc
      exact safe.2 i hi

end Inspection
end Effects

end
