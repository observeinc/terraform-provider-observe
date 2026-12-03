package observe

import (
	"encoding/json"
	"strconv"
	"strings"
)

// maskedSecretPlaceholder is what the Observe API returns in place of a stored
// secret: the webhook url and every header value, and for PagerDuty actions the
// routing_key inside the body and each fragment value that holds it. When the
// key cannot be found reliably the whole body and every fragment value are
// masked. Slack bodies and fragments are returned as stored. Sending the
// placeholder back leaves the stored value unchanged.
const maskedSecretPlaceholder = "***REDACTED***"

// keepIfMasked returns prior when the API masked the value, and the API value
// otherwise. Without a prior value (e.g. after import) the empty string is
// returned: the next plan shows a diff against config, and applying it sends
// the configured secret.
func keepIfMasked(fromAPI, prior string) string {
	if fromAPI == maskedSecretPlaceholder {
		return prior
	}
	return fromAPI
}

// keepMaskedBody handles a webhook body. It is either the placeholder, or a
// PagerDuty JSON body whose routing_key value is the placeholder. In the second
// case the routing key of prior is put back, leaving the rest of the body as the
// API returned it. Without a prior key the empty string is returned.
func keepMaskedBody(fromAPI, prior string) string {
	if fromAPI == maskedSecretPlaceholder {
		return prior
	}
	quoted := strconv.Quote(maskedSecretPlaceholder)
	if strings.Count(fromAPI, quoted) != 1 {
		return fromAPI
	}
	var api, old map[string]interface{}
	if json.Unmarshal([]byte(fromAPI), &api) != nil || api["routing_key"] != maskedSecretPlaceholder {
		return fromAPI
	}
	_ = json.Unmarshal([]byte(prior), &old)
	key, ok := old["routing_key"].(string)
	if !ok || key == maskedSecretPlaceholder {
		return ""
	}
	enc, err := json.Marshal(key)
	if err != nil {
		return ""
	}
	return strings.Replace(fromAPI, quoted, string(enc), 1)
}

// keepMaskedFragments handles a fragments JSON object, which the API masks
// per key: names stay and each value becomes the placeholder. A masked key
// takes its value from prior, or is dropped when prior has none (e.g. after
// import), so the placeholder never reaches state. Unmasked fragments are
// returned untouched.
func keepMaskedFragments(fromAPI, prior string) string {
	var api map[string]interface{}
	if err := json.Unmarshal([]byte(fromAPI), &api); err != nil {
		return fromAPI
	}
	var old map[string]interface{}
	_ = json.Unmarshal([]byte(prior), &old)

	masked := false
	for k, v := range api {
		if v != maskedSecretPlaceholder {
			continue
		}
		masked = true
		if pv, ok := old[k]; ok {
			api[k] = pv
		} else {
			delete(api, k)
		}
	}
	if !masked {
		return fromAPI
	}
	if len(api) == 0 {
		return ""
	}
	out, err := json.Marshal(api)
	if err != nil {
		return ""
	}
	return string(out)
}
