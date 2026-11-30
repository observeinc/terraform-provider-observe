resource "observe_ingest_route" "logs" {
  type           = "otellogs"
  pipeline       = "filter string(resource_attributes.\"service.name\") = \"api\""
  destination_id = "41007777"
  enabled        = true
}

resource "observe_ingest_route" "logs_copy" {
  type                     = "otellogs"
  pipeline                 = "filter string(resource_attributes.\"service.name\") = \"billing\""
  destination_id           = "41007777"
  secondary_destination_id = "41008888"
}

resource "observe_ingest_token" "app" {
  name = "app"
}

resource "observe_ingest_route" "logs_by_token" {
  type           = "otellogs"
  pipeline       = "filter meta.token_id = \"${observe_ingest_token.app.token_id}\""
  destination_id = "41007777"
}
