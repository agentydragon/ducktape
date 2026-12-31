variable "identity_name" {
  type        = string
  description = "Identity name permitted by the Workspace's staging admission policy."
}

variable "identity_namespace" {
  type        = string
  description = "The staging namespace that grants this Workspace access to the Identity."
}
