package observe

import (
	"bytes"
	"encoding/json"
	"reflect"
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
// otherwise. A prior value that is itself the placeholder (state written by an
// older provider) counts as no prior value. Without a prior value (e.g. after
// import) the empty string is returned: the next plan shows a diff against
// config, and applying it sends the configured secret.
func keepIfMasked(fromAPI, prior string) string {
	if fromAPI != maskedSecretPlaceholder {
		return fromAPI
	}
	if prior == maskedSecretPlaceholder {
		return ""
	}
	return prior
}

// decodeJSON returns the decoded document, or nil when s is not valid JSON.
func decodeJSON(s string) interface{} {
	var v interface{}
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return v
}

// keepMaskedBody handles a webhook body. It is either the placeholder, or a
// JSON document with some string values, at any depth, replaced by the
// placeholder. Each masked value is taken from the same place in prior. When
// that is not possible the empty string is returned, so the placeholder never
// reaches state.
func keepMaskedBody(fromAPI, prior string) string {
	if fromAPI == maskedSecretPlaceholder {
		return keepIfMasked(fromAPI, prior)
	}
	if !strings.Contains(fromAPI, maskedSecretPlaceholder) {
		return fromAPI
	}
	api := decodeJSON(fromAPI)
	if api == nil {
		return fromAPI
	}
	old := decodeJSON(prior)
	if matchesMaskedJSON(api, old) {
		return prior
	}
	restored, ok := restoreMasked(api, old)
	if !ok {
		return ""
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(restored) != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// restoreMasked returns api with every placeholder string replaced by the
// string at the same path in prior. It fails when there is no such string.
func restoreMasked(api, prior interface{}) (interface{}, bool) {
	switch av := api.(type) {
	case string:
		if av != maskedSecretPlaceholder {
			return av, true
		}
		pv, ok := prior.(string)
		return pv, ok && pv != maskedSecretPlaceholder
	case map[string]interface{}:
		pv, _ := prior.(map[string]interface{})
		out := make(map[string]interface{}, len(av))
		for k, v := range av {
			r, ok := restoreMasked(v, pv[k])
			if !ok {
				return nil, false
			}
			out[k] = r
		}
		return out, true
	case []interface{}:
		pv, _ := prior.([]interface{})
		out := make([]interface{}, len(av))
		for i, v := range av {
			var p interface{}
			if i < len(pv) {
				p = pv[i]
			}
			r, ok := restoreMasked(v, p)
			if !ok {
				return nil, false
			}
			out[i] = r
		}
		return out, true
	}
	return api, true
}

// matchesMaskedJSON reports whether api, a decoded JSON document, is prior with
// some string values replaced by the placeholder. Everything else must be
// equal, so an out-of-band change to the body is not hidden. A prior value
// that is itself the placeholder does not match.
func matchesMaskedJSON(a, p interface{}) bool {
	switch av := a.(type) {
	case string:
		if av == maskedSecretPlaceholder {
			ps, ok := p.(string)
			return ok && ps != maskedSecretPlaceholder
		}
	case map[string]interface{}:
		pv, ok := p.(map[string]interface{})
		if !ok || len(av) != len(pv) {
			return false
		}
		for k, v := range av {
			if pk, ok := pv[k]; !ok || !matchesMaskedJSON(v, pk) {
				return false
			}
		}
		return true
	case []interface{}:
		pv, ok := p.([]interface{})
		if !ok || len(av) != len(pv) {
			return false
		}
		for i := range av {
			if !matchesMaskedJSON(av[i], pv[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, p)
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
		if pv, ok := old[k]; ok && pv != maskedSecretPlaceholder {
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
