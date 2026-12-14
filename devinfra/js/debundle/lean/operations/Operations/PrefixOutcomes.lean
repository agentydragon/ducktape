module

public import Operations.ExchangeCut

@[expose] public section

namespace EsmSplit.Approaches.Operations.PrefixOutcomes

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat}

/-- Reverse the same proof; no second exchange search or target run. -/
def reverse (cut : ExchangeCut.Checked p q) : ExchangeCut.Checked q p where
  pair := ⟨cut.pair.after, cut.pair.before⟩
  ready := cut.ready.symm
  left := cut.right
  right := cut.left
  tail := cut.tail
  source := cut.target
  target := cut.source
  runs := by
    change ExactProjectedSwap.EqualRuns cut.pair.after.ready cut.right cut.left
    rw [← cut.ready]
    exact fun world display fuel => (cut.runs world display fuel).symm

theorem reaches_iff (cut : ExchangeCut.Checked p q) {id : Nat} {c : OpenCall w} {s : State w}
    (left : id ∉ cut.left.map LinkedUnit.id) (right : id ∉ cut.right.map LinkedUnit.id) :
    Reaches p d callFn n id c s ↔ Reaches q d callFn n id c s :=
  ⟨cut.reaches left, (reverse cut).reaches right⟩

/-- Execute the real captured prefix. Only successful steps can construct
the cursor, including the first request's operand cells. -/
def advance (p : Program) (w : World) (d : Display) (n : Nat) :
    (count : Nat) → (units : List LinkedUnit) → (s : State w) →
    AfterPrefix p d callFn n units s →
    Except String (Σ next : State w, PLift (AfterPrefix p d callFn n (units.drop count) next))
  | 0, _, s, before => .ok ⟨s, ⟨before⟩⟩
  | _ + 1, [], _, _ => .error "prefix exceeds schedule"
  | count + 1, u :: rest, s, before =>
    match ran : DirectCallSchedule.run callFn (n + 4) [u] s with
    | .ok () next => advance p w d n count rest next (before.runUnit ran)
    | _ => .error "prefix did not finish"

/-- Both calls are actual suspensions with the same request, state and
continuation. A denied reply must throw at the guard, before dispatching
the next initializer. A grant must reach register and finish normally. -/
def Branch (p q : Program) (w : World) (d : Display) (n : Nat) (allow : Bool) : Prop :=
  ∃ (first : TerminalCall) (guard second : LinkedUnit) (rest : List LinkedUnit) (atAsk next : State w),
    first.callee = .host "ask" ∧ first.argument = .bool true ∧
    (∀ r, r = p ∨ r = q → Reaches r d callFn (n + 2) first.id
      (first.withRest callFn n (guard :: second :: rest)) atAsk) ∧
    callFn (n + 2) first.callee .undef [first.argument] atAsk = .ok (.bool allow) next ∧
    let start := { next.assign first.result (.bool allow) with region := 0 }
    if allow then
      ∃ (mid : State w) (site : TerminalCall) (a : Addr) (o : Obj) (final : State w),
        DirectCallSchedule.run callFn (n + 4) [guard] start = .ok () mid ∧
        directInitializer? mid second = some site ∧
        site.callee = .host "register" ∧ site.argument = .obj a ∧
        let atCall := { mid with region := site.id + 1 }
        (∀ r, r = p ∨ r = q → Reaches r d callFn (n + 2) site.id
          (site.withRest callFn n rest) atCall ∧ runProgram w d (n + 4) r = .ok () final) ∧
        RetainedReplyTransfer (source := p) (candidate := q) d n site rest atCall "register" a o
    else
      ∃ final, DirectCallSchedule.run callFn (n + 4) [guard] start = .throw (.str "denied") final ∧
        ∀ r, r = p ∨ r = q → runProgram w d (n + 4) r = .throw (.str "denied") final

theorem ends {site : TerminalCall} {guard second : LinkedUnit} {rest : List LinkedUnit}
    {s next final : State w}
    (hit : Reaches p d callFn (n + 2) site.id (site.withRest callFn n (guard :: second :: rest)) s)
    (answer : callFn (n + 2) site.callee .undef [site.argument] s = .ok (.bool false) next)
    (denied : DirectCallSchedule.run callFn (n + 4) [guard]
      { next.assign site.result (.bool false) with region := 0 } = .throw (.str "denied") final) :
    runProgram w d (n + 4) p = .throw (.str "denied") final := by
  rw [hit.runProgram]
  change (callFn (n + 2) site.callee .undef [site.argument] >>= fun v =>
    site.pending.resume v >>= fun _ => DirectCallSchedule.run callFn (n + 4)
      ([guard] ++ second :: rest)) s = _
  rw [run_append]
  simp only [M.bind_apply, answer]
  change (DirectCallSchedule.run callFn (n + 4) [guard] >>= fun _ =>
    DirectCallSchedule.run callFn (n + 4) (second :: rest))
    { next.assign site.result (.bool false) with region := 0 } = _
  simp only [M.bind_apply, denied]

theorem same : ∀ units : List LinkedUnit, SameUnits units units
  | [] => .nil
  | (_, stmt, env) :: rest => .cons ⟨rfl, rfl, Agree.refl stmt.free env⟩ (same rest)

def checkBranch (cut : ExchangeCut.Checked p q) (w : World) (d : Display) (n count : Nat)
    (allow : Bool) : Except String (PLift (Branch p q w d n allow)) := do
  let linked := cut.pair.before.forWorld w d
  let .isTrue root := (inferInstance : Decidable (linked.ready.region = 0)) | throw "not at root"
  let ⟨s, ⟨before⟩⟩ ← advance p w d n count (executableUnits linked) linked.ready (.start linked root)
  match shape : (executableUnits linked).drop count with
  | u :: guard :: second :: rest =>
    have cursor : AfterPrefix p d callFn n (u :: guard :: second :: rest) s := shape ▸ before
    match firstCheck : directInitializer? s u with
    | none => throw "expected question"
    | some first =>
      let atAsk := { s with region := first.id + 1 }
      let .isTrue ask := (inferInstance : Decidable (first.callee = .host "ask" ∧ first.argument = .bool true))
        | throw "changed question"
      let .isTrue outside := (inferInstance : Decidable (first.id ∉ cut.left.map LinkedUnit.id))
        | throw "question within exchange"
      have hit := cursor.reaches firstCheck
      have both : ∀ r, r = p ∨ r = q → Reaches r d callFn (n + 2) first.id
          (first.withRest callFn n (guard :: second :: rest)) atAsk := by
        rintro _ (rfl | rfl)
        · exact hit
        · exact cut.reaches outside hit
      match answer : callFn (n + 2) first.callee .undef [first.argument] atAsk with
      | .ok (.bool answerValue) next =>
        let .isTrue answers := (inferInstance : Decidable (answerValue = allow))
          | throw "unexpected earlier reply"
        have reply : callFn (n + 2) first.callee .undef [first.argument] atAsk =
            .ok (.bool allow) next := by rw [← answers]; exact answer
        let start := { next.assign first.result (.bool allow) with region := 0 }
        if granted : allow = true then
          have resumed : AfterPrefix p d callFn n (guard :: second :: rest) start :=
            cursor.resume firstCheck (by
              change first.pending.invoke (callFn (n + 2)) atAsk = _
              simp only [OpenCall.invoke, M.bind_apply, reply, TerminalCall.pending]
              rfl)
          match guardRun : DirectCallSchedule.run callFn (n + 4) [guard] start with
          | .ok () mid =>
            match check : directInitializer? mid second with
            | none => throw "expected registration"
            | some site =>
              let atCall := { mid with region := site.id + 1 }
              let .isTrue callee := (inferInstance : Decidable (site.callee = .host "register"))
                | throw "changed registration"
              let .isTrue later := (inferInstance : Decidable (site.id ∉ cut.left.map LinkedUnit.id))
                | throw "registration within exchange"
              match argument : site.argument with
              | .obj a =>
                let .isTrue route := (inferInstance : Decidable (hostFallback atCall "register" a = true))
                  | throw "not host dispatch"
                match allocated : atCall.objAt a with
                | none => throw "missing callback"
                | some o =>
                  have src := (resumed.runUnit guardRun).reaches check
                  have dst := cut.reaches later src
                  match done : runProgram w d (n + 4) p with
                  | .ok () final =>
                    return ⟨by
                      refine ⟨first, guard, second, rest, atAsk, next, ask.1, ask.2, both, reply, ?_⟩
                      dsimp only
                      rw [ite_eq_left granted]
                      refine ⟨mid, site, a, o, final, guardRun, check, callee, argument, ?_, ?_⟩
                      · rintro _ (rfl | rfl)
                        · exact ⟨src, done⟩
                        · exact ⟨dst, by rw [dst.runProgram, ← src.runProgram]; exact done⟩
                      · exact matchedReaches_retainedReplies src dst (same rest) callee argument route allocated⟩
                  | _ => throw "registration did not complete"
              | _ => throw "missing handle"
          | _ => throw "grant did not reach registration"
        else
          match guardRun : DirectCallSchedule.run callFn (n + 4) [guard] start with
          | .throw (.str "denied") final =>
            return ⟨by
              refine ⟨first, guard, second, rest, atAsk, next, ask.1, ask.2, both, reply, ?_⟩
              dsimp only
              rw [ite_eq_right granted]
              refine ⟨final, guardRun, ?_⟩
              intro r side
              have denied := Bool.eq_false_iff.mpr granted
              cases denied
              exact ends (both r side) reply guardRun⟩
          | _ => throw "denial did not throw before registration"
      | _ => throw "earlier call did not return a Boolean"
  | _ => throw "missing two-call sequence"

/-- Both alternatives are mandatory, and use the same linked programs,
display, bound and first request position. -/
def check (cut : ExchangeCut.Checked p q) (world : Bool → World) (d : Display) (n count : Nat) :
    Except String (PLift (∀ b, Branch p q (world b) d n b)) := do
  let ⟨yes⟩ ← checkBranch cut (world true) d n count true
  let ⟨no⟩ ← checkBranch cut (world false) d n count false
  return ⟨fun b => by cases b; exact no; exact yes⟩

theorem installed {state : GraphState} {actual : Except String Program}
    (readback : state.Readback false actual) {output : Program}
    (installation : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    {world : Bool → World}
    (evidence : ∀ b, Branch state.installed state.layout.installed (world b) state.startupDisplay n b) :
    ∀ b, Branch state.installed output (world b) state.startupDisplay n b := by
  rw [Except.ok.inj (installation.symm.trans readback.installed)]
  exact evidence

end EsmSplit.Approaches.Operations.PrefixOutcomes

end
