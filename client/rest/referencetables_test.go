package rest

import (
	"encoding/json"
	"testing"
)

func marshalReferenceTableMetadata(t *testing.T, metadata ReferenceTableMetadataInput) string {
	t.Helper()
	body, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestReferenceTableMetadataInputObjectTagsJSON(t *testing.T) {
	label := "hosts"
	tags := map[string][]string{"env": {"e2e"}, "team": {"ingest", "platform"}}
	noTags := map[string][]string{}

	for name, tc := range map[string]struct {
		metadata ReferenceTableMetadataInput
		want     string
	}{
		"omitted leaves tags unchanged": {
			metadata: ReferenceTableMetadataInput{Label: &label},
			want:     `{"label":"hosts"}`,
		},
		"tags replace the set": {
			metadata: ReferenceTableMetadataInput{ObjectTags: &tags},
			want:     `{"objectTags":{"env":["e2e"],"team":["ingest","platform"]}}`,
		},
		"empty map clears the set": {
			metadata: ReferenceTableMetadataInput{ObjectTags: &noTags},
			want:     `{"objectTags":{}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := marshalReferenceTableMetadata(t, tc.metadata); got != tc.want {
				t.Errorf("body = %s, want %s", got, tc.want)
			}
		})
	}
}
