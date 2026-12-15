#!/usr/bin/env bash
# Check the playbooks selected by the required CI workflow.
# The separate Ansible-lint workflow runs broader lint checks.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# Change to ansible directory (parent of scripts)
cd "$SCRIPT_DIR/.."

# Syntax check each playbook passed by pre-commit.
# The workflow passes repository-relative paths such as ansible/atlas.yaml.
exit_code=0
for arg in "$@"; do
  playbook="${arg#ansible/}"
  echo "Syntax checking: $playbook"
  if ! ansible-playbook --syntax-check "$playbook"; then
    exit_code=1
  fi
done

exit $exit_code
