module

public import EsmSplit.CoreJS.GlobalResolution

@[expose] public section

namespace CoreJS.Startup

/-- Startup may supply declarative bindings while the Window object is still
host-owned. Only a complete ordinary global record can establish absence. -/
inductive Bindings where
  | ambient (declarative : List (Name × Addr) := [])
  | complete (global : GlobalEnv)

namespace Bindings

variable {W : World}

def read (bindings : Bindings) (call : Call W) (env : Env) (name : Name) : M W Val :=
  match bindings with
  | .complete global => GlobalResolution.readBinding call env name (some global)
  | .ambient cells =>
    match env.declarativeCell? cells name with
    | some cell => readGlobal call name (.declarative cell)
    | none => GlobalResolution.readBinding call env name none

theorem ambient_miss (call : Call W) (env : Env) (cells : List (Name × Addr)) (name : Name)
    (localMiss : env.vars.lookup name = none) (globalMiss : cells.lookup name = none) :
    (ambient cells).read call env name = readObservedRef (.binding name) := by
  simp [read, Env.declarativeCell?, localMiss, globalMiss, GlobalResolution.readBinding]

theorem complete_miss (call : Call W) (env : Env) (global : GlobalEnv) (name : Name)
    (s resolved : State W) (miss : resolveGlobal env global name s = .ok .unresolvable resolved) :
    (complete global).read call env name s =
      .throw (.error .reference s!"{name} is not defined") resolved :=
  GlobalResolution.readBinding_unresolvable call env name global s resolved miss

end Bindings
end CoreJS.Startup

end
