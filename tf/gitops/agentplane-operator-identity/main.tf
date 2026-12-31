# Apply the Identity only after the staging namespace, Crossplane provider and
# the Workspace's named write grant are available.
terraform {
  required_version = ">= 1.0"

  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 3.0"
    }
  }
}

variable "identity_name" {
  type        = string
  description = "Identity name permitted by the Workspace's staging admission policy."
}

variable "identity_namespace" {
  type        = string
  description = "The staging namespace that grants this Workspace access to the Identity."
}

data "kubernetes_secret_v1" "actions_operator_login" {
  metadata {
    name      = "agentplane-actions-operator-login"
    namespace = "authentik"
  }
}

resource "kubernetes_manifest" "operator" {
  manifest = {
    apiVersion = "agentplane.m.allegedly.works/v1alpha1"
    kind       = "Identity"
    metadata = {
      name      = var.identity_name
      namespace = var.identity_namespace
    }
    spec = {
      forProvider = {
        description = "Rai's Authentik login for Action approvals"
        operatorLogin = {
          issuer  = data.kubernetes_secret_v1.actions_operator_login.data["issuer"]
          subject = data.kubernetes_secret_v1.actions_operator_login.data["subject"]
        }
      }
    }
  }
}
