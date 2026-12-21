# Bring a table created by POST /v1/referencetable-loads under Terraform.
import {
  to = observe_reference_table.hosts
  id = "41000001" // the load's referenceTable.id
}

resource "observe_reference_table" "hosts" {
  label               = "hosts"          // the load's name
  description         = "Owners by host" // the load's description, if any
  primary_key         = ["host"]         // the load's primaryKey, if any
  initial_source_file = "hosts.csv"      // any CSV file: it is not uploaded
}
