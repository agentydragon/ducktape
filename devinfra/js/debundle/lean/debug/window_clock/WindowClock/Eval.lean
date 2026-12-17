module

public import WindowClock.Replay
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.ExternalCall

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
  change readObservedRef (.property "Date" "now") s = _
  rw [read]
  rfl

/-- Evaluate the binding and property before starting the conversation.
The two final ticks enter the call and consume the deployment reply. -/
def readNow (env : Env) (n : Nat) : M w Val :=
  Machine.run (n + 11) (.expr env now, []) >>= Machine.Ret.val?

open Machine in
private theorem call (env : Env) (n : Nat) (s : State w) (reads : Reads w)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false) :
    readNow env n s =
      ((Next.over [] <$> guarded (do give (.val (← Machine.converse (n + 1) hostCode [] message)))) >>=
        Machine.run (n + 2) >>= Machine.Ret.val?) s := by
  let stack := [Frame.methodBase env (.str "now") []]
  change (((Next.over stack <$> guarded (do give (.val (← readObservedRef (.binding "Date"))))) >>=
    Machine.run (n + 7)) >>= Machine.Ret.val?) s = _
  rw [reads.binding.readObservedRef_eq_pure (by rfl)]
  change (((Next.over [] <$> guarded (do
      let callee ← hostMember "Date" "now"
      pure (.args env [], [.callArgs callee (.host "Date")]))) >>= Machine.run (n + 4)) >>= Machine.Ret.val?) s = _
  have read : (hostMember "Date" "now" : M w Val) = pure (.host IntrinsicName.dateNow) :=
    funext (resolve reads)
  rw [read]
  change (((Next.over [] <$> guarded (do give (.val (← Machine.call (n + 2)
      (.host IntrinsicName.dateNow) (.host "Date") [])))) >>= Machine.run (n + 2)) >>= Machine.Ret.val?) s = _
  have eligible : ExternalCall.eligible s IntrinsicName.dateNow (.host "Date") [] := by
    simp only [ExternalCall.eligible, route]
    rfl
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ExternalCall.machine eligible]
  rfl

private theorem finish (env : Env) (n : Nat) (s : State w) (reads : Reads w)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false)
    (entry : Option Nat) (next : w.σ)
    (reply : w.talk message s.world.state = match entry with
      | some ms => (.done (.prim (.num (Float.ofNat ms))), next)
      | none => (.unknown "Date.now exhausted the deployment input", s.world.state)) :
    readNow env n s = match (generalizing := false) entry with
      | some ms => .ok (.num (Float.ofNat ms)) {s with world := {s.world with state := next}}
      | none => .unknown (.world "Date.now exhausted the deployment input") s := by
  rw [call env n s reads route]
  cases entry <;>
    simp only [map_eq_pure_bind, Machine.guarded, attempt, Machine.converse, conversationStep,
      M.bind_apply, talk_apply, reply] <;> rfl

theorem evaluate (d : WindowDeployment) (env : Env) (n : Nat) (s : State d.world)
    (reads : Reads d.world)
    (route : hostAnswers s IntrinsicName.dateNow (.host "Date") [] = false)
    (declined : Startup.startFunction d.startup message s.world.state.toWindow = none) :
    readNow env n s = match d.replay.now[s.world.state.input.nowConsumed]? with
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
    readNow env n s = match d.replay.now[s.world.state.input.nowConsumed]? with
      | some ms => .ok (.num (Float.ofNat ms)) {s with world := {s.world with state := advanced s.world.state}}
      | none => .unknown (.world "Date.now exhausted the deployment input") s := by
  have h : HostPremises.ecmascript.Satisfied ((HostPromise.premisesFor ps).specialize d.world) :=
    admitted _ included
  exact finish env n s ⟨h.2.1 _ _ (by rfl), h.2.1 _ _ (by rfl)⟩ route _ _
    (dispatch d s.world.state declined)

end WindowClock

end
