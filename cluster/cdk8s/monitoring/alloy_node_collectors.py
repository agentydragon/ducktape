"""Names of the node-local Alloy releases: one per OS, so each node runs exactly one.

Free of cdk8s imports, so dashboards can select on them.
"""

# Runs on the host network, because Talos streams its logs to host loopback.
TALOS_NAME = "alloy-talos"
# Runs on the pod network and reads the host journal.
NIXOS_NAME = "alloy-nixos"
# PromQL regex for either release's DaemonSet, Service and scrape job.
NAMES_PATTERN = f"{TALOS_NAME}|{NIXOS_NAME}"
