# Retire run-once Environment bootstrap scripts

An Environment used to accept a script to run once before admitting work. That promise
survived Pod replacement. The Runtime had to remember which script it selected, its
output and its terminal result, and the controller had to coordinate readiness with it.
The records belonged to the Environment even when its workspace and harness storage
moved elsewhere. On Pods this was the only reason to keep a dedicated Runtime PVC.

We removed the feature because the convenience of running setup commands at launch
did not justify maintaining that state and its recovery protocol. For interactive work,
give the agent the setup commands and let it check the workspace before running them.
Use Session setup when preparation should happen for each Session.

If a future workflow really requires once-per-Environment execution, first define what
happens when a script changes external state and the Runtime crashes before recording
success. Retrying can repeat the effect; skipping can leave setup unfinished.

See the [upgrade and rollback notes](../controlplane/environments/README.md#upgrading-environments-with-legacy-launch-scripts).
