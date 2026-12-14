module

public import WindowClock.Replay
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.StableIntrinsic

@[expose] public section

namespace WindowClock

open CoreJS EsmSplit.Approaches.Operations

def now : Expr := .callMethod (.prim (.globalRef "Date") []) (.str "now") []

variable {w : World}

/-- These are observations throughout initialization, not descriptor evidence. -/
structure Reads (w : World) : Prop where
  binding : w.StableRead (.binding "Date") (.identity "Date")
  member : w.StableRead (.property "Date" "now") (.identity IntrinsicName.dateNow)

private theorem resolve (reads : Reads w) (s : State w) :
    hostMember "Date" "now" s = .ok (.host IntrinsicName.dateNow) s := by
  have read := reads.member.readObservedRef_eq_pure (by rfl)
  by_cases obs : observedHostProperty "Date" "now" = true
  · simp only [hostMember, obs, ↓reduceIte, read]
    rfl
  rw [hostMember, ite_eq_right obs]
  change readHostMember "Date" "now" s = _
  have err : errorOwnString "Date" (.str "now") s = .ok none s := by
    unfold errorOwnString
    cases w.errorInstance "Date" s.world.state <;> rfl
  simp only [readHostMember, M.bind_apply, err, read]
  rfl

private theorem call (env : Env) (n : Nat) (s : State w) (reads : Reads w)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false) :
    evalExpr (n + 3) env now s = converse (n + 1) hostCode [] message s := by
  change ((readObservedRef (.binding "Date") >>= fun base =>
    getProp (callFn (n + 2)) base (.str "now") >>= fun callee =>
      callFn (n + 2) callee base []) : M w Val) s = _
  rw [reads.binding.readObservedRef_eq_pure (by rfl), pure_bind]
  change ((hostMember "Date" "now" >>= fun callee =>
    callFn (n + 2) callee (.host "Date") []) : M w Val) s = _
  simp only [M.bind_apply, resolve reads]
  change hostInvoke (fun run => run) (converse (n + 1)) IntrinsicName.dateNow (.host "Date") [] s = _
  simp only [hostInvoke, show CollectionCall.local? IntrinsicName.dateNow (.host "Date") [] = none from rfl,
    show (IntrinsicName.dateNow == Object.getOwnPropertyDescriptorsHandle) = false from rfl,
    show (IntrinsicName.dateNow == Object.hasOwnHandle) = false from rfl,
    M.bind_apply, getState, route, State.programGenerator, Bool.false_and, Bool.false_eq_true, ↓reduceIte]
  rfl

private theorem finish (env : Env) (n : Nat) (s : State w) (reads : Reads w)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false)
    (entry : Option Nat) (next : w.σ)
    (reply : w.talk message s.world.state = match entry with
      | some ms => (.done (.prim (.num (Float.ofNat ms))), next)
      | none => (.unknown "Date.now exhausted the deployment input", s.world.state)) :
    evalExpr (n + 3) env now s = match (generalizing := false) entry with
      | some ms => .ok (.num (Float.ofNat ms)) {s with world := {s.world with state := next}}
      | none => .unknown (.world "Date.now exhausted the deployment input") s := by
  rw [call env n s reads route]
  cases entry <;> simp only [converse, conversationStep, M.bind_apply, talk, reply] <;> rfl

theorem evaluate (d : WindowDeployment) (env : Env) (n : Nat) (s : State d.world)
    (reads : Reads d.world)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false)
    (declined : Startup.startFunction d.startup message s.world.state.toWindow = none) :
    evalExpr (n + 3) env now s = match d.replay.now[s.world.state.input.nowConsumed]? with
      | some ms => .ok (.num (Float.ofNat ms)) {s with world := {s.world with state := advanced s.world.state}}
      | none => .unknown (.world "Date.now exhausted the deployment input") s :=
  finish env n s reads route _ _ (dispatch d s.world.state declined)

/-- DeploymentStartup uses the profile-specialized world. Only an admitted
ECMAScript promise supplies these reads; no descriptor inference is needed. -/
theorem profile (d : WindowDeployment) (ps : List HostPromise) (env : Env) (n : Nat)
    (s : State ((HostPromise.premisesFor ps).specialize d.world))
    (admitted : HostPromise.Worlds ps ((HostPromise.premisesFor ps).specialize d.world))
    (included : HostPromise.ecmascript ∈ ps)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false)
    (declined : Startup.startFunction d.startup message s.world.state.toWindow = none) :
    evalExpr (n + 3) env now s = match d.replay.now[s.world.state.input.nowConsumed]? with
      | some ms => .ok (.num (Float.ofNat ms)) {s with world := {s.world with state := advanced s.world.state}}
      | none => .unknown (.world "Date.now exhausted the deployment input") s := by
  have h : HostPremises.ecmascript.Satisfied ((HostPromise.premisesFor ps).specialize d.world) :=
    admitted _ included
  exact finish env n s ⟨h.2.1 _ _ (by rfl), h.2.1 _ _ (by rfl)⟩ route _ _
    (dispatch d s.world.state declined)

end WindowClock

end
