output "kubeconfig_path" {
  description = "Point KUBECONFIG here to use the cluster with kubectl."
  value       = kind_cluster.this.kubeconfig_path
}

output "cluster_name" {
  description = "Use with: kind load docker-image <image> --name <cluster_name>"
  value       = kind_cluster.this.name
}
