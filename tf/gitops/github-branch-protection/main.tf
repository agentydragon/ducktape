# Branch protection for agentydragon/ducktape's default branches.
#
# Implemented as a `github_repository_ruleset` on `refs/heads/devel` and
# `refs/heads/main`. Rulesets are GitHub's modern API and support
# Integration-actor bypass — the ducktape-automation App is wired in below so
# direct-push workflows that mint installation tokens (sync-pins,
# container-images pin-digests) keep working. Both already push as the App, so
# they are covered by the Integration bypass; the
# admin RepositoryRole bypass covers owner/PAT pushes (Flux image automation,
# rotation CronJobs, the owner's own pushes).
#
# `enforcement = "active"`. NOTE: this account's plan does not support
# "evaluate" (dry-run) enforcement — GitHub returns 422 "Enforcement evaluate
# option is not supported on this plan. Please upgrade to Enterprise" — so we
# go straight to active. The required check contexts were verified as
# exact matches against real PR heads (`bazel-ci / Test & Build`,
# `Lint and syntax checks`, `Build artifacts + imports check`, and
# `rendered-manifests / Result`),
# and the bypass actors match the previously-active main-only ruleset, so the
# active config is proven.
#
# Gaffer-private has NO branch protection from this module. GitHub Free
# does not include any branch protection (rulesets or classic) on private
# repositories. Both `github_repository_ruleset` and
# `github_branch_protection` apply attempts on gaffer-private have been
# verified to fail with `403 Upgrade to GitHub Pro or make this repository
# public to enable this feature`. Closing that gap requires a Pro upgrade
# (~$4/mo). See README.md.
#
# Auth: github-secrets-sync-pat (Administration:R/W on ducktape; deployed
# by cluster/k8s/github-secrets-sync-secrets/).

provider "github" {
  owner = "agentydragon"
  token = data.kubernetes_secret.ducktape_pat.data["token"]
}

data "kubernetes_secret" "ducktape_pat" {
  metadata {
    name      = "github-secrets-sync-pat"
    namespace = "flux-system"
  }
}

locals {
  # GitHub built-in "Admin" RepositoryRole — covers in-cluster automations
  # that push as the owner via PAT (Flux ImageUpdateAutomation,
  # claude-token-rotation, attic-jwt-rotation CronJobs).
  admin_repo_role_id = 5

  # ducktape-automation GitHub App; see secrets/ducktape_automation.README.md.
  # Used as the Integration bypass actor so workflows authenticated via
  # actions/create-github-app-token bypass the ruleset — github-actions
  # cannot be a bypass actor on personal-account repos, which is why we
  # registered a dedicated App.
  automation_app_id = 3590331
}

resource "github_repository_ruleset" "default_branch_protection" {
  name        = "default-branch-protection"
  repository  = "ducktape"
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/devel", "refs/heads/main"]
      exclude = []
    }
  }

  bypass_actors {
    actor_id    = local.admin_repo_role_id
    actor_type  = "RepositoryRole"
    bypass_mode = "always"
  }

  bypass_actors {
    actor_id    = local.automation_app_id
    actor_type  = "Integration"
    bypass_mode = "always"
  }

  rules {
    # Block branch deletion + force-push + non-linear merge commits.
    deletion                = true
    non_fast_forward        = true
    required_linear_history = true

    pull_request {
      # Solo repo — no review gate, just force commits through PRs so
      # required_status_checks gets a chance to run.
      required_approving_review_count = 0
    }

    required_status_checks {
      # ducktape's bazel-ci is a reusable workflow invoked from ci.yml's
      # `bazel-ci:` job, so the check name is `<caller_job_id> /
      # <called_job_name>` = `bazel-ci / Test & Build`.
      required_check {
        context = "bazel-ci / Test & Build"
      }
      required_check {
        context = "Lint and syntax checks"
      }
      required_check {
        context = "Build artifacts + imports check"
      }
      # render-manifests.yml's gate job, named `rendered-manifests` by both of its
      # callers (rendered-manifests.yml and trusted-fork-pr-ci.yml).
      required_check {
        context = "rendered-manifests / Result"
      }
      strict_required_status_checks_policy = false
    }
  }
}

# The rendered-manifests branch (cluster/rendered/README.md). Its two writers, the CI
# publisher and Flux image automation, both push fast-forward, so nobody bypasses this:
# a force push or a deletion would discard image pins that live only on this branch.
# `rendered-pr/<n>` branches are force-pushed and deleted by design and stay unprotected.
resource "github_repository_ruleset" "rendered_branch_protection" {
  name        = "rendered-branch-protection"
  repository  = "ducktape"
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/heads/rendered"]
      exclude = []
    }
  }

  rules {
    deletion         = true
    non_fast_forward = true
  }
}
