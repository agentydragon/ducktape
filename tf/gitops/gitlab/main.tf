data "kubernetes_secret_v1" "bootstrap_token" {
  metadata {
    name      = "gitlab-bootstrap-token"
    namespace = "gitlab"
  }
}

data "kubernetes_secret_v1" "oidc" {
  metadata {
    name      = "gitlab-oidc"
    namespace = "gitlab"
  }
}

provider "gitlab" {
  base_url = "http://gitlab-webservice-default.gitlab.svc:8181/api/v4/"
  token    = data.kubernetes_secret_v1.bootstrap_token.data["token"]
}

resource "random_password" "agentydragon" {
  length  = 48
  special = false
}

resource "gitlab_group" "platform" {
  name             = "Platform"
  path             = "platform"
  description      = "GitLab platform projects"
  visibility_level = "private"
}

# GitLab uses a zero projects limit to disable personal-namespace project creation.
resource "gitlab_user" "agentydragon" {
  name              = data.kubernetes_secret_v1.oidc.data["name"]
  username          = data.kubernetes_secret_v1.oidc.data["username"]
  email             = data.kubernetes_secret_v1.oidc.data["email"]
  password          = random_password.agentydragon.result
  is_admin          = false
  can_create_group  = false
  skip_confirmation = true
  projects_limit    = 100
}

resource "gitlab_user_identity" "agentydragon" {
  user_id           = tonumber(gitlab_user.agentydragon.id)
  external_provider = "openid_connect"
  external_uid      = data.kubernetes_secret_v1.oidc.data["subject"]
}

resource "gitlab_group_membership" "agentydragon" {
  group_id     = tonumber(gitlab_group.platform.id)
  user_id      = tonumber(gitlab_user.agentydragon.id)
  access_level = "owner"
}

resource "gitlab_user_sshkey" "agentydragon" {
  for_each = var.human_ssh_keys

  user_id    = tonumber(gitlab_user.agentydragon.id)
  title      = each.key
  key        = each.value.key
  expires_at = each.value.expires_at
}

resource "gitlab_group" "datasets" {
  name             = "Datasets"
  path             = "datasets"
  visibility_level = "private"
}

resource "gitlab_group_membership" "datasets_agentydragon" {
  group_id     = tonumber(gitlab_group.datasets.id)
  user_id      = tonumber(gitlab_user.agentydragon.id)
  access_level = "owner"
}

# Seed main from Forgejo after reconciliation. A generated README would create
# unrelated history and require replacing the protected default branch.
resource "gitlab_project" "augur_evidence" {
  # checkov:skip=CKV_GLB_1:Required MR approvals are Premium. This parked data repository has no MR workflow.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. The source contains public evidence.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. Preserve the scraper's original commits.
  name                            = "augur-evidence"
  namespace_id                    = tonumber(gitlab_group.datasets.id)
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  merge_requests_access_level     = "private"
  builds_access_level             = "disabled"
  container_registry_access_level = "disabled"
}

# Seed from Forgejo after reconciliation, before switching the weekly scraper.
resource "gitlab_project" "thrive_scrape" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. The scraper pushes directly to protected main.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. Keep account and order history private.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. Preserve the scraper's original commits.
  name                            = "thrive-scrape"
  namespace_id                    = tonumber(gitlab_group.datasets.id)
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  merge_requests_access_level     = "private"
  builds_access_level             = "disabled"
  container_registry_access_level = "disabled"

  lifecycle {
    prevent_destroy = true
  }
}

resource "gitlab_branch_protection" "thrive_main" {
  project          = gitlab_project.thrive_scrape.id
  branch           = "main"
  allowed_to_push  = [{ access_level = "maintainer" }]
  allowed_to_merge = [{ access_level = "maintainer" }]
  allow_force_push = false
}

locals {
  thrive_clients = {
    writer = { namespace = "thrive-scraper", role = "maintainer", scope = "write_repository" }
    claude = { namespace = "claude-sandbox", role = "reporter", scope = "read_repository" }
    haku   = { namespace = "haku-sandbox", role = "reporter", scope = "read_repository" }
  }
}

# Only the writer needs the Maintainer role for protected main. All three
# credentials are project-scoped Git credentials without API access.
resource "gitlab_project_access_token" "thrive" {
  for_each = local.thrive_clients

  project      = gitlab_project.thrive_scrape.id
  name         = "thrive-scrape-gitlab-${each.key}"
  access_level = each.value.role
  scopes       = [each.value.scope]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }

  depends_on = [gitlab_branch_protection.thrive_main]
}

# Keep GitLab provisioning independent of the Gaffer-managed scraper namespace.
resource "kubernetes_secret_v1" "thrive" {
  for_each = local.thrive_clients

  metadata {
    name      = gitlab_project_access_token.thrive[each.key].name
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = each.value.namespace
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = each.value.namespace
    }
  }

  data = {
    username = "oauth2"
    password = gitlab_project_access_token.thrive[each.key].token
    repo_url = "https://gitlab.allegedly.works/datasets/thrive-scrape.git"
  }
}

resource "gitlab_project" "health_insurance" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. This private records repository has no MR workflow.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. Insurance records are intentionally private.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium.
  name                            = "health-insurance"
  description                     = "Health insurance explanations of benefits, reimbursements, and checks."
  namespace_id                    = gitlab_user.agentydragon.namespace_id
  visibility_level                = "private"
  initialize_with_readme          = true
  lfs_enabled                     = true
  repository_access_level         = "private"
  merge_requests_access_level     = "disabled"
  builds_access_level             = "disabled"
  container_registry_access_level = "disabled"

  lifecycle {
    prevent_destroy = true
  }
}

resource "gitlab_project_access_token" "health_insurance_finance" {
  project      = gitlab_project.health_insurance.id
  name         = "health-insurance-finance-agent"
  access_level = "reporter"
  scopes       = ["read_repository"]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }
}

# Agentplane's egress proxy copies only this token; the finance agent sees a placeholder.
resource "kubernetes_secret_v1" "health_insurance_finance" {
  metadata {
    name      = "health-insurance-finance-agent"
    namespace = "gitlab"
  }

  data = {
    username = "oauth2"
    password = gitlab_project_access_token.health_insurance_finance.token
    repo_url = gitlab_project.health_insurance.http_url_to_repo
  }
}

# Forgejo remains authoritative until the history and consumers move together.
resource "gitlab_project" "finance_agent" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. Agentplane and Haku push directly to protected main.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. Keep the finance repository private.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. Preserve existing history.
  name                            = "finance-agent"
  namespace_id                    = gitlab_user.agentydragon.namespace_id
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  merge_requests_access_level     = "private"
  builds_access_level             = "disabled"
  container_registry_access_level = "disabled"

  lifecycle {
    prevent_destroy = true
  }
}

resource "gitlab_branch_protection" "finance_main" {
  project          = gitlab_project.finance_agent.id
  branch           = "main"
  allowed_to_push  = [{ access_level = "developer" }]
  allowed_to_merge = [{ access_level = "maintainer" }]
  allow_force_push = false
}

locals {
  finance_clients = {
    agentplane = { role = "developer", scope = "write_repository" }
    haku       = { role = "developer", scope = "write_repository" }
    flux       = { role = "reporter", scope = "read_repository" }
  }
}

resource "gitlab_project_access_token" "finance" {
  for_each = local.finance_clients

  project      = gitlab_project.finance_agent.id
  name         = "finance-agent-${each.key}"
  access_level = each.value.role
  scopes       = [each.value.scope]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }

  depends_on = [gitlab_branch_protection.finance_main]
}

# Reflect only the read-only credential. Agentplane pulls writer credentials through ESO.
resource "kubernetes_secret_v1" "finance" {
  for_each = gitlab_project_access_token.finance

  metadata {
    name      = each.value.name
    namespace = "gitlab"
    annotations = each.key == "flux" ? {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = "ducktape-flux"
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = "ducktape-flux"
    } : null
  }

  data = {
    username = "oauth2"
    password = each.value.token
    repo_url = gitlab_project.finance_agent.http_url_to_repo
  }
}

resource "random_password" "finance_webhook" {
  length  = 40
  special = false
}

resource "kubernetes_secret_v1" "finance_webhook" {
  metadata {
    name      = "finance-agent-gitlab-webhook"
    namespace = "flux-system"
  }

  data = {
    token = random_password.finance_webhook.result
  }
}

resource "gitlab_project_hook" "finance" {
  project                   = gitlab_project.finance_agent.id
  url                       = "https://flux-webhook.allegedly.works/hook/${sha256(join("", [random_password.finance_webhook.result, "finance-agent", "flux-system"]))}"
  name                      = "Flux spending policy"
  token                     = random_password.finance_webhook.result
  push_events               = true
  push_events_branch_filter = "main"
  tag_push_events           = false
  enable_ssl_verification   = true
}

# Seed both repositories from Forgejo before switching any consumers.
resource "gitlab_project" "ledger_and_cpap" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. Both repositories accept direct writes.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. Keep the repositories private.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. Preserve the original histories.
  for_each = {
    ledger    = gitlab_user.agentydragon.namespace_id
    cpap-data = tonumber(gitlab_group.datasets.id)
  }

  name                            = each.key
  namespace_id                    = each.value
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  merge_requests_access_level     = "private"
  builds_access_level             = "disabled"
  container_registry_access_level = "disabled"

  lifecycle {
    prevent_destroy = true
  }
}

resource "gitlab_branch_protection" "ledger_and_cpap" {
  for_each = gitlab_project.ledger_and_cpap

  project          = each.value.id
  branch           = "main"
  allowed_to_push  = [{ access_level = each.key == "cpap-data" ? "developer" : "maintainer" }]
  allowed_to_merge = [{ access_level = "maintainer" }]
  allow_force_push = false
}

locals {
  # Defer the parked Ledger exporter's credential. CPAP's dedicated analysis
  # reader is independent of the Claude and Haku collaborator grants.
  ledger_and_cpap_clients = {
    ledger-gitlab-claude    = { project = "ledger", namespaces = "claude-sandbox", write = false }
    ledger-gitlab-haku      = { project = "ledger", namespaces = "haku-sandbox", write = false }
    cpap-data-gitlab-claude = { project = "cpap-data", namespaces = "claude-sandbox", write = false }
    cpap-data-gitlab-haku   = { project = "cpap-data", namespaces = "haku-sandbox", write = false }
    cpap-data-gitlab-reader = { project = "cpap-data", namespaces = "cpap-sync,claude-sandbox", write = false }
    cpap-data-gitlab-writer = { project = "cpap-data", namespaces = "cpap-sync", write = true }
  }
}

resource "gitlab_project_access_token" "ledger_and_cpap" {
  for_each = local.ledger_and_cpap_clients

  project      = gitlab_project.ledger_and_cpap[each.value.project].id
  name         = each.key
  access_level = each.value.write ? "developer" : "reporter"
  scopes       = [each.value.write ? "write_repository" : "read_repository"]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }

  depends_on = [gitlab_branch_protection.ledger_and_cpap]
}

# Keep the sync writer in cpap-sync. Only read credentials reach the agent sandboxes.
resource "kubernetes_secret_v1" "ledger_and_cpap" {
  for_each = local.ledger_and_cpap_clients

  metadata {
    name      = each.key
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = each.value.namespaces
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = each.value.namespaces
    }
  }

  data = {
    username = "oauth2"
    password = gitlab_project_access_token.ledger_and_cpap[each.key].token
    repo_url = gitlab_project.ledger_and_cpap[each.value.project].http_url_to_repo
  }
}

# Preserve the existing haku/haku-state path. The Ducktape mirror stays on Forgejo.
resource "gitlab_group" "haku" {
  name             = "Haku"
  path             = "haku"
  visibility_level = "private"
}

resource "gitlab_group_membership" "haku_agentydragon" {
  group_id     = tonumber(gitlab_group.haku.id)
  user_id      = tonumber(gitlab_user.agentydragon.id)
  access_level = "owner"
}

# Seed from Forgejo without an unrelated initial commit. Keep MRs off until the
# validate, image, linkcheck and lint gates in tf/gitops/haku-state pass on GitLab.
# CI runs only on the project's own runner (cluster/cdk8s/haku_gitlab_ci).
resource "gitlab_project" "haku_state" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. Haku's own merge requests auto-merge on a green pipeline.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. Keep the state repository private.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. Preserve existing history.
  name                            = "haku-state"
  namespace_id                    = tonumber(gitlab_group.haku.id)
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  builds_access_level             = "private"
  merge_requests_access_level     = "private"
  container_registry_access_level = "private"
  shared_runners_enabled          = false
  group_runners_enabled           = false
  # Pipelines take no caller-supplied variables, so a trigger cannot reshape a job.
  ci_pipeline_variables_minimum_override_role = "no_one_allowed"
  # Off (2026-12-16) so agentydragon can merge past a red pipeline; GitLab CE has no per-user bypass.
  # Any Maintainer, haku-agent included, can now merge red, skipped or missing pipelines. haku-state's
  # memory/procedures/code_changes.md names this setting as its merge gate.
  only_allow_merge_if_pipeline_succeeds = false

  lifecycle {
    prevent_destroy = true
  }
}

# haku-state's .gitlab-ci.yml publishes its images from `main` only when this is "true".
# Protected, so merge-request and branch pipelines never see it.
resource "gitlab_project_variable" "haku_state_image_publish" {
  project     = gitlab_project.haku_state.id
  key         = "HAKU_IMAGE_PUBLISH"
  value       = "true"
  protected   = true
  raw         = true
  description = "Publish images from main."
}

# Haku writes content directly to main. Flux also pushes image updates.
resource "gitlab_branch_protection" "haku_state_main" {
  project          = gitlab_project.haku_state.id
  branch           = "main"
  allowed_to_push  = [{ access_level = "developer" }]
  allowed_to_merge = [{ access_level = "maintainer" }]
  allow_force_push = false
}

# haku-state's images (ui, anki, jupyter) live in its own project registry. CI pushes them with
# its job token; haku-sandbox's Deployments and Flux ImageRepositories pull with this token.
resource "gitlab_project_access_token" "haku_state_registry_pull" {
  project      = gitlab_project.haku_state.id
  name         = "haku-state-gitlab-registry-pull"
  access_level = "reporter"
  scopes       = ["read_registry"]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }
}

data "gitlab_user" "haku_state_registry_pull" {
  user_id = gitlab_project_access_token.haku_state_registry_pull.user_id
}

resource "kubernetes_secret_v1" "haku_state_registry_pull" {
  metadata {
    name      = "haku-state-gitlab-registry-pull"
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = "haku-sandbox"
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = "haku-sandbox"
    }
  }

  type = "kubernetes.io/dockerconfigjson"

  data = {
    ".dockerconfigjson" = jsonencode({
      auths = {
        (local.registry_host) = {
          username = data.gitlab_user.haku_state_registry_pull.username
          password = gitlab_project_access_token.haku_state_registry_pull.token
          auth = base64encode(join(":", [
            data.gitlab_user.haku_state_registry_pull.username,
            gitlab_project_access_token.haku_state_registry_pull.token,
          ]))
        }
      }
    })
  }
}

# Reflector delivers each credential to its consumer namespace. Haku's own Git and API
# access is haku-agent's token (`haku-gitlab` below).
locals {
  haku_state_clients = {
    flux-write = { role = "developer", scope = "write_repository", namespace = "haku-sandbox" }
    flux-read  = { role = "reporter", scope = "read_repository", namespace = "flux-system" }
    claude     = { role = "reporter", scope = "read_repository", namespace = "claude-sandbox" }
  }
}

resource "gitlab_project_access_token" "haku_state" {
  for_each = local.haku_state_clients

  project      = gitlab_project.haku_state.id
  name         = "haku-state-gitlab-${each.key}"
  access_level = each.value.role
  scopes       = [each.value.scope]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }

  depends_on = [gitlab_branch_protection.haku_state_main]
}

resource "kubernetes_secret_v1" "haku_state" {
  for_each = gitlab_project_access_token.haku_state

  metadata {
    name      = each.value.name
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = local.haku_state_clients[each.key].namespace
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = local.haku_state_clients[each.key].namespace
    }
  }

  data = {
    username = "oauth2"
    password = each.value.token
    repo_url = gitlab_project.haku_state.http_url_to_repo
  }
}

resource "random_password" "haku_state_webhook" {
  length  = 40
  special = false
}

# Read by the haku-state-gitlab Receiver (cluster/cdk8s/haku/ui_image_webhook.py).
resource "kubernetes_secret_v1" "haku_state_webhook" {
  metadata {
    name      = "haku-state-gitlab-webhook"
    namespace = "flux-system"
  }

  data = {
    token = random_password.haku_state_webhook.result
  }
}

# Push events only. The Forgejo package webhook (tf/gitops/haku-state) still
# reports Haku's image publishes, since the registry stays on Forgejo.
resource "gitlab_project_hook" "haku_state" {
  project                   = gitlab_project.haku_state.id
  url                       = "https://flux-webhook.allegedly.works/hook/${sha256(join("", [random_password.haku_state_webhook.result, "haku-state-gitlab", "flux-system"]))}"
  name                      = "Flux haku-state"
  token                     = random_password.haku_state_webhook.result
  push_events               = true
  push_events_branch_filter = "main"
  tag_push_events           = false
  enable_ssl_verification   = true
}

# Haku-authored jobs run only here, never on another project's runner. Branch
# pipelines need it too, so it is not limited to protected refs.
resource "gitlab_user_runner" "haku_state" {
  runner_type     = "project_type"
  project_id      = tonumber(gitlab_project.haku_state.id)
  description     = "haku-state in-cluster runner"
  locked          = true
  access_level    = "not_protected"
  untagged        = false
  tag_list        = ["haku-ci"]
  maximum_timeout = 3600
}

# Reflected into the runner namespace, which cluster/cdk8s/haku_gitlab_ci owns.
resource "kubernetes_secret_v1" "haku_state_runner" {
  metadata {
    name      = "haku-gitlab-runner"
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = "haku-gitlab-ci"
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = "haku-gitlab-ci"
    }
  }

  data = {
    "runner-token"              = gitlab_user_runner.haku_state.token
    "runner-registration-token" = ""
  }
}

# Haku's account-wide identity, the counterpart of the Forgejo `haku` user.
# Service accounts cannot sign in through the UI. As external users they reach
# only projects they are members of. Consumers still use the per-project tokens.
resource "gitlab_instance_service_account" "haku" {
  name        = "Haku"
  username    = "haku-agent" # `haku` is the group path; users and groups share one namespace.
  is_external = true
}

# Roles match the per-project Haku tokens. Maintainer on haku-state stands in
# for Forgejo repository ownership: it manages CI/CD variables and pipeline
# schedules, while Terraform keeps project settings and deletion.
locals {
  haku_memberships = {
    haku-state       = { project = gitlab_project.haku_state.id, role = "maintainer" }
    finance-agent    = { project = gitlab_project.finance_agent.id, role = "developer" }
    health-insurance = { project = gitlab_project.health_insurance.id, role = "reporter" }
    ledger           = { project = gitlab_project.ledger_and_cpap["ledger"].id, role = "reporter" }
    cpap-data        = { project = gitlab_project.ledger_and_cpap["cpap-data"].id, role = "reporter" }
    thrive-scrape    = { project = gitlab_project.thrive_scrape.id, role = "reporter" }
  }
}

resource "gitlab_project_membership" "haku" {
  for_each = local.haku_memberships

  project      = each.value.project
  user_id      = tonumber(gitlab_instance_service_account.haku.service_account_id)
  access_level = each.value.role
}

# `api` covers pipelines, merge requests, files and registries. `api` does not
# document Git-over-HTTP, so `write_repository` grants clone and push.
resource "gitlab_personal_access_token" "haku" {
  user_id     = tonumber(gitlab_instance_service_account.haku.service_account_id)
  name        = "haku"
  description = "Haku's account-wide API and Git token"
  scopes      = ["api", "write_repository"]

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }
}

locals {
  gitlab_host = "gitlab.allegedly.works"
}

# `config.yml` is a glab config for ~/.config/glab-cli/config.yml; the other keys serve
# raw API and Git use (username + token as Basic auth).
resource "kubernetes_secret_v1" "haku" {
  metadata {
    name      = "haku-gitlab"
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = "haku-sandbox"
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = "haku-sandbox"
    }
  }

  data = {
    username = gitlab_instance_service_account.haku.username
    token    = gitlab_personal_access_token.haku.token
    url      = "https://${local.gitlab_host}"
    "config.yml" = yamlencode({
      host = local.gitlab_host
      hosts = {
        (local.gitlab_host) = {
          api_host     = local.gitlab_host
          api_protocol = "https"
          git_protocol = "https"
          token        = gitlab_personal_access_token.haku.token
          user         = gitlab_instance_service_account.haku.username
        }
      }
    })
  }
}

# Container images built by Ducktape CI. Ducktape's source stays on GitHub; this project holds only
# the registry. GitLab refuses to delete, rename or move a project whose registry holds tags.
resource "gitlab_project" "ducktape_images" {
  # checkov:skip=CKV_GLB_1:Required approvals are Premium. The repository stays empty.
  # checkov:skip=CKV_GLB_3:Secret-file push rules are Premium. The repository stays empty.
  # checkov:skip=CKV_GLB_4:Signed-commit push rules are Premium. The repository stays empty.
  name                            = "ducktape"
  description                     = "Container images built by Ducktape CI. The source is on GitHub; this repository stays empty."
  namespace_id                    = gitlab_user.agentydragon.namespace_id
  visibility_level                = "private"
  initialize_with_readme          = false
  repository_access_level         = "private"
  merge_requests_access_level     = "disabled"
  builds_access_level             = "disabled"
  container_registry_access_level = "private"

  lifecycle {
    prevent_destroy = true
  }
}

locals {
  registry_host = "registry-gitlab.allegedly.works"
  # ci: read by github-secrets-sync for GitHub Actions pushes. pull: kubelet pulls and Flux tag scans.
  ducktape_images_clients = {
    ci   = { role = "developer", scopes = ["read_registry", "write_registry"] }
    pull = { role = "reporter", scopes = ["read_registry"] }
  }
  # Namespaces pulling from this project: workloads, flux-system tag scans and crossplane-system
  # Provider packages. Parked manifests (props, cluster/parked) are not listed.
  ducktape_images_pull_namespaces = join(",", [
    "activitywatch",
    "agentplane-staging",
    "agents-infra",
    "airlock",
    "attendant",
    "buildbuddy-executor",
    "claude-session-sync",
    "cli-proxy-api",
    "cpap-sync",
    "crossplane-system",
    "flux-system",
    "google-mcp",
    "grocy-sf",
    "grocy-vallejo",
    "ha-mcp",
    "haku-console",
    "haku-gitlab-ci",
    "haku-mailbox",
    "haku-sandbox",
    "home-assistant",
    "langfuse",
    "litellm",
    "loki-read-proxy",
    "matrix",
    "monitoring",
    "nix-cache",
    "ollama",
    "plaid-mcp",
    "platform-sessions",
    "roaming-node-controller",
    "session-backup",
    "ssh-mcp",
    "study-casino",
    "tana-mcp",
    "thrive-scraper", # gaffer-private
    "website",
  ])
}

resource "gitlab_project_access_token" "ducktape_images" {
  for_each = local.ducktape_images_clients

  project      = gitlab_project.ducktape_images.id
  name         = "ducktape-images-${each.key}"
  access_level = each.value.role
  scopes       = each.value.scopes

  rotation_configuration = {
    expiration_days    = 90
    rotate_before_days = 14
  }
}

data "gitlab_user" "ducktape_images" {
  for_each = gitlab_project_access_token.ducktape_images

  user_id = each.value.user_id
}

resource "kubernetes_secret_v1" "ducktape_images_ci" {
  metadata {
    name      = "ducktape-images-gitlab-ci"
    namespace = "gitlab"
  }

  data = {
    username = data.gitlab_user.ducktape_images["ci"].username
    password = gitlab_project_access_token.ducktape_images["ci"].token
  }
}

resource "kubernetes_secret_v1" "ducktape_images_pull" {
  metadata {
    name      = "ducktape-images-gitlab"
    namespace = "gitlab"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = local.ducktape_images_pull_namespaces
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = local.ducktape_images_pull_namespaces
    }
  }

  type = "kubernetes.io/dockerconfigjson"

  data = {
    ".dockerconfigjson" = jsonencode({
      auths = {
        (local.registry_host) = {
          username = data.gitlab_user.ducktape_images["pull"].username
          password = gitlab_project_access_token.ducktape_images["pull"].token
          auth = base64encode(join(":", [
            data.gitlab_user.ducktape_images["pull"].username,
            gitlab_project_access_token.ducktape_images["pull"].token,
          ]))
        }
      }
    })
  }
}

# Registry push notifications go to the generic `registry` Receiver in `gitlab`
# (cluster/cdk8s/gitlab/app.py), which rescans that image's ImageRepository. The URL path,
# sha256(token, receiver name, namespace), is the Receiver's only secret, so the GitLab
# HelmRelease reads the endpoint from this Secret instead of committed values.
resource "random_password" "registry_webhook" {
  length  = 40
  special = false
}

resource "kubernetes_secret_v1" "registry_webhook" {
  metadata {
    name      = "gitlab-registry-webhook"
    namespace = "gitlab"
  }

  data = {
    token = random_password.registry_webhook.result
  }
}

resource "kubernetes_secret_v1" "registry_notifications" {
  metadata {
    name      = "gitlab-registry-notifications"
    namespace = "gitlab"
    # Lets helm-controller upgrade the release as soon as this Secret changes.
    labels = {
      "reconcile.fluxcd.io/watch" = "Enabled"
    }
  }

  data = {
    "values.yaml" = yamlencode({
      global = {
        registry = {
          notifications = {
            endpoints = [{
              name       = "flux"
              url        = "https://flux-webhook.allegedly.works/hook/${sha256(join("", [random_password.registry_webhook.result, "registry", "gitlab"]))}"
              timeout    = "2s"
              maxretries = 3
              backoff    = "1s"
              ignore     = { actions = ["pull"] }
            }]
          }
        }
      }
    })
  }
}
