"""The PolicySet `test_egress` grants a running Environment. The k3s fixture creates it, so the scenario
binds no policy an operator's Environments use; the scenario reads what it admits off the PolicySet."""

POLICY_SET = "test-runtime-grant"
