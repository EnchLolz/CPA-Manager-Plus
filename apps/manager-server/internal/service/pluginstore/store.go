package pluginstore

import "strings"

const (
	CPAMPStoreSourceURL             = "https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json"
	CPAMPStoreOfficialSubSourceURL  = "https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json"
	CPAMPStoreCommunitySubSourceURL = "https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json"
	CPAMPAdaptedIndexURL            = "https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/adapted.json"

	CPAMPStoreSourceDisplayName = "CPAMP Plugins Store"
	CPAMPStoreOfficialOrg       = "cpamp-hq"
	OfficialStoreOfficialOrg    = "router-for-me"
)

// RetiredCPAMPStoreSourceURLs lists former CPAMP store source URLs that
// ReconcileStoreSources removes during reconciliation.
var RetiredCPAMPStoreSourceURLs []string

// ReconcileStoreSources normalizes the configured store source URLs and
// reconciles the default CPAMP Plugins Store entry against enabled.
//
// It trims whitespace, drops empty entries and retired CPAMP store URLs,
// preserves the relative order of remaining entries, and deduplicates
// CPAMPStoreSourceURL. When enabled is true, CPAMPStoreSourceURL is appended if
// absent; when enabled is false, CPAMPStoreSourceURL is removed while all other
// custom sources are preserved untouched.
func ReconcileStoreSources(current []string, enabled bool) ([]string, bool) {
	next := make([]string, 0, len(current)+1)
	seenCPAMP := false

	for _, raw := range current {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isRetiredCPAMPStoreSourceURL(trimmed) {
			continue
		}
		if IsExactDefaultCPAMPStoreSourceURL(trimmed) {
			if !enabled || seenCPAMP {
				continue
			}
			seenCPAMP = true
			next = append(next, CPAMPStoreSourceURL)
			continue
		}
		next = append(next, trimmed)
	}

	if enabled && !seenCPAMP {
		next = append(next, CPAMPStoreSourceURL)
	}

	return next, !stringSlicesEqual(current, next)
}

func isRetiredCPAMPStoreSourceURL(rawURL string) bool {
	for _, retired := range RetiredCPAMPStoreSourceURLs {
		if sameExactHTTPSURL(rawURL, retired) {
			return true
		}
	}
	return false
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
