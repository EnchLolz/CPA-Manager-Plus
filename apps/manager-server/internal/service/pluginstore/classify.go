package pluginstore

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	githubOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	githubRepoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// IsCPAMPStoreSourceURL reports whether rawURL matches any recognized CPAMP
// Plugins Store source URL (default aggregated registry or official/community
// sub-sources). Matching is trimmed, case-insensitive on scheme and host, exact
// on path, and rejects userinfo, query strings, fragments, ports, and escapes.
func IsCPAMPStoreSourceURL(rawURL string) bool {
	return sameExactHTTPSURL(rawURL, CPAMPStoreSourceURL) ||
		sameExactHTTPSURL(rawURL, CPAMPStoreOfficialSubSourceURL) ||
		sameExactHTTPSURL(rawURL, CPAMPStoreCommunitySubSourceURL)
}

// IsExactDefaultCPAMPStoreSourceURL reports whether rawURL matches the default
// aggregated CPAMP Plugins Store source URL specifically.
func IsExactDefaultCPAMPStoreSourceURL(rawURL string) bool {
	return sameExactHTTPSURL(rawURL, CPAMPStoreSourceURL)
}

// CanonicalGitHubRepository strictly parses a GitHub repository URL of the form
// https://github.com/{owner}/{repo}. It rejects non-HTTPS schemes, non-github.com
// hosts, ports, userinfo, query strings, fragments, backslashes, traversal
// segments, percent-encoded paths, trailing slashes, and .git suffixes.
func CanonicalGitHubRepository(rawURL string) (owner, repo, canonical string, ok bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" ||
		strings.Contains(trimmed, "\\") ||
		strings.Contains(trimmed, "..") ||
		strings.Contains(trimmed, "?") ||
		strings.Contains(trimmed, "#") {
		return "", "", "", false
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", "", "", false
	}
	if !strings.EqualFold(parsed.Scheme, "https") ||
		!strings.EqualFold(parsed.Host, "github.com") ||
		parsed.Opaque != "" ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" {
		return "", "", "", false
	}

	escapedPath := parsed.EscapedPath()
	if escapedPath != parsed.Path || strings.Contains(escapedPath, "%") {
		return "", "", "", false
	}
	if !strings.HasPrefix(escapedPath, "/") ||
		strings.HasPrefix(escapedPath, "//") ||
		strings.HasSuffix(escapedPath, "/") {
		return "", "", "", false
	}

	segments := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return "", "", "", false
	}

	rawOwner, rawRepo := segments[0], segments[1]
	if !githubOwnerPattern.MatchString(rawOwner) {
		return "", "", "", false
	}
	if strings.HasSuffix(strings.ToLower(rawRepo), ".git") ||
		!githubRepoPattern.MatchString(rawRepo) ||
		rawRepo == "." ||
		rawRepo == ".." ||
		strings.Contains(rawRepo, "..") {
		return "", "", "", false
	}

	owner = strings.ToLower(rawOwner)
	repo = strings.ToLower(rawRepo)
	canonical = "https://github.com/" + owner + "/" + repo
	return owner, repo, canonical, true
}

// IsCPAMPRepository reports whether rawURL is a canonical repository owned by
// the official CPAMP GitHub organization (cpamp-hq).
func IsCPAMPRepository(rawURL string) bool {
	owner, _, _, ok := CanonicalGitHubRepository(rawURL)
	return ok && owner == CPAMPStoreOfficialOrg
}

// IsOfficialRepository reports whether rawURL is a canonical repository owned
// by the official CPA GitHub organization (router-for-me).
func IsOfficialRepository(rawURL string) bool {
	owner, _, _, ok := CanonicalGitHubRepository(rawURL)
	return ok && owner == OfficialStoreOfficialOrg
}

func sameExactHTTPSURL(rawURL, targetURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	targetTrimmed := strings.TrimSpace(targetURL)
	if trimmed == "" || targetTrimmed == "" {
		return false
	}
	if strings.ContainsAny(trimmed, "\\?#") || strings.ContainsAny(targetTrimmed, "\\?#") {
		return false
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	target, err := url.Parse(targetTrimmed)
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(target.Scheme, "https") {
		return false
	}
	if parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return false
	}
	if !strings.EqualFold(parsed.Host, target.Host) {
		return false
	}
	if parsed.EscapedPath() != parsed.Path || strings.Contains(parsed.EscapedPath(), "%") {
		return false
	}
	return parsed.Path == target.Path
}
