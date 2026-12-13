variable "cluster_name" {
  description = "Name of the local kind cluster."
  type        = string
  default     = "canary-lab"
}

variable "argo_rollouts_chart_version" {
  description = "argo-rollouts Helm chart version. Null installs the latest; pin it once you've tested one."
  type        = string
  default     = null
}

variable "kube_prometheus_stack_chart_version" {
  description = "kube-prometheus-stack Helm chart version. Null installs the latest; pin it once you've tested one."
  type        = string
  default     = null
}
