package pluginstore

import (
	"bytes"
	"encoding/json"
	"io"
)

type projectedAdaptation struct {
	Tier            string   `json:"tier"`
	Capabilities    []string `json:"capabilities"`
	VerifiedVersion string   `json:"verified_version,omitempty"`
	MinCPAMPVersion string   `json:"min_cpamp_version,omitempty"`
	MinCPAVersion   string   `json:"min_cpa_version,omitempty"`
	VerifiedAt      string   `json:"verified_at,omitempty"`
	Notes           string   `json:"notes,omitempty"`
}

func (e AdaptedEntry) toProjection() projectedAdaptation {
	return projectedAdaptation{
		Tier:            e.Tier,
		Capabilities:    e.Capabilities,
		VerifiedVersion: e.VerifiedVersion,
		MinCPAMPVersion: e.MinCPAMPVersion,
		MinCPAVersion:   e.MinCPAVersion,
		VerifiedAt:      e.VerifiedAt,
		Notes:           e.Notes,
	}
}

// ProjectStoreResponseBody projects CPAMP Plugins Store metadata onto a CPA
// plugin store listing JSON response while preserving all existing CPA fields
// verbatim (including integer precision via json.Number).
//
// Returns (projectedBytes, true) when body is a valid JSON object; returns
// (body, false) untouched when body is invalid JSON or not a JSON object.
func ProjectStoreResponseBody(body []byte, adapted *AdaptedIndex) ([]byte, bool) {
	return ProjectStoreResponseBodyWithLogos(body, adapted, nil)
}

// ProjectStoreResponseBodyWithLogos behaves like ProjectStoreResponseBody and
// also replaces any upstream logo_token/logoToken fields with a registered
// LogoCache token when the plugin's logo URL passes validation.
func ProjectStoreResponseBodyWithLogos(body []byte, adapted *AdaptedIndex, logos *LogoCache) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return body, false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return body, false
	}

	if sources, ok := doc["sources"].([]any); ok {
		for _, item := range sources {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			isCPAMP := IsCPAMPStoreSourceURL(stringField(m, "url"))
			m["is_cpamp"] = isCPAMP
			if isCPAMP {
				m["name"] = CPAMPStoreSourceDisplayName
			}
		}
	}

	if sourceErrors, ok := doc["source_errors"].([]any); ok {
		for _, item := range sourceErrors {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			isCPAMP := IsCPAMPStoreSourceURL(stringField(m, "source_url"))
			m["is_cpamp"] = isCPAMP
			if isCPAMP {
				m["source_name"] = CPAMPStoreSourceDisplayName
			}
		}
	}

	if plugins, ok := doc["plugins"].([]any); ok {
		for _, item := range plugins {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			sourceURL := stringField(m, "source_url")
			repository := stringField(m, "repository")
			pluginID := stringField(m, "id")

			isCPAMP := IsCPAMPStoreSourceURL(sourceURL)
			isCPAMPRepo := IsCPAMPRepository(repository)

			m["is_cpamp"] = isCPAMP
			m["is_cpamp_repository"] = isCPAMPRepo
			if isCPAMP {
				m["source_name"] = CPAMPStoreSourceDisplayName
			}

			// Never allow untrusted upstream sources to pre-populate adaptation metadata.
			delete(m, "cpamp_adaptation")
			delete(m, "cpampAdaptation")

			if adapted != nil {
				if entry, matched := adapted.Lookup(pluginID, repository); matched {
					m["cpamp_adaptation"] = entry.toProjection()
				}
			}

			// Always strip upstream logo_token keys and derive tokens locally from logo.
			delete(m, "logo_token")
			delete(m, "logoToken")
			if logos != nil {
				if token, matched := logos.Register(stringField(m, "logo")); matched {
					m["logo_token"] = token
				}
			}
		}
	}

	projected, err := json.Marshal(doc)
	if err != nil {
		return body, false
	}
	return projected, true
}

func stringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}
