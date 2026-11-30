data "observe_source_dataset" "logs" {
  label = "myapp/Logs"
}

output "logs_storage" {
  description = "Where the dataset's table is stored: Native or Iceberg."
  value       = data.observe_source_dataset.logs.storage
}

output "logs_retention_days" {
  description = "The data retention, in days, that applies to the dataset after inheritance."
  value       = data.observe_source_dataset.logs.effective_data_retention_days
}
