variable "forgejo_url" {
  description = "Forgejo internal cluster API URL"
  type        = string
  default     = "http://forgejo-http.forgejo:3000"
}

variable "public_keys" {
  description = "Per-workstation SSH public key lines (ssh_keys/<host>-forgejo.pub), keyed by host"
  type        = map(string)
}
