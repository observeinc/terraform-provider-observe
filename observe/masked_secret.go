package observe

import "encoding/json"

// maskedSecretPlaceholder is what the Observe API returns in place of a stored
// secret: the webhook url, every header value, and for Slack and PagerDuty
// actions the body and each value of the fragments object. It replaces the
// whole value. Sending it back leaves the stored value unchanged.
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
