package cpaupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	OfficialLatestReleaseURL  = "https://api.github.com/repos/router-for-me/CLIProxyAPI/releases/latest"
	OfficialReleaseTagBaseURL = "https://github.com/router-for-me/CLIProxyAPI/releases/tag/"
)

const (
	officialReleaseTimeout        = 10 * time.Second
	officialReleaseMaxBodyBytes   = 256 << 10
	maxPersistedReleaseNotesBytes = 16 << 10
)

type stableReleaseMetadata struct {
	Version      string
	ReleaseNotes string
	ReleaseURL   string
	PublishedAt  *time.Time
}

type stableReleaseSource interface {
	LatestStable(context.Context) (stableReleaseMetadata, error)
}
// Keep hot updates within the CPA v8 floor qualified for this product release.
var (
	minimumSupportedCPAVersion  = stableVersion{parts: [3]string{"8", "0", "55"}}
	errUnsupportedCPAMajor      = errors.New("CPA hot updates require a v8 release >= 8.0.55")
	cpaAssetBoilerplateMarkerRE = regexp.MustCompile(`(?i)<!--\s*cliproxyapi-linux-release-assets:(start|end)\s*-->`)
	excessBlankLinesRE          = regexp.MustCompile(`\n{3,}`)
)

func parseSupportedUpdateVersion(version string) (stableVersion, error) {
	parsed, err := parseStableVersion(version)
	if err == nil && (parsed.parts[0] != "8" || compareStableVersions(parsed, minimumSupportedCPAVersion) < 0) {
		err = errUnsupportedCPAMajor
	}
	return parsed, err
}

type officialReleaseSource struct {
	client *http.Client
}

type officialReleaseResponse struct {
	TagName     string `json:"tag_name"`
	Draft       *bool  `json:"draft"`
	Prerelease  *bool  `json:"prerelease"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
}
func newOfficialReleaseSource() *officialReleaseSource {
	return &officialReleaseSource{client: &http.Client{
		Timeout: officialReleaseTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errors.New("official CPA release redirects are not allowed")
		},
	}}
}

func (s *officialReleaseSource) LatestStable(ctx context.Context) (stableReleaseMetadata, error) {
	endpoint, err := url.Parse(OfficialLatestReleaseURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.User != nil {
		return stableReleaseMetadata{}, errors.New("official CPA release source is invalid")
	}
	requestContext, cancel := context.WithTimeout(ctx, officialReleaseTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return stableReleaseMetadata{}, errors.New("create official CPA release request")
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("User-Agent", "CPAMP")

	client := s.client
	if client == nil {
		return stableReleaseMetadata{}, errors.New("official CPA release client is unavailable")
	}
	response, err := client.Do(request)
	if err != nil {
		return stableReleaseMetadata{}, errors.New("official CPA release request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return stableReleaseMetadata{}, fmt.Errorf("official CPA release source returned HTTP %d", response.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, officialReleaseMaxBodyBytes+1))
	if err != nil {
		return stableReleaseMetadata{}, errors.New("read official CPA release response")
	}
	if len(data) > officialReleaseMaxBodyBytes {
		return stableReleaseMetadata{}, errors.New("official CPA release response is too large")
	}
	var release officialReleaseResponse
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&release); err != nil {
		return stableReleaseMetadata{}, errors.New("invalid official CPA release JSON")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return stableReleaseMetadata{}, errors.New("official CPA release response contains trailing JSON")
	}
	if release.Draft == nil || *release.Draft {
		return stableReleaseMetadata{}, errors.New("official CPA release is draft or missing draft metadata")
	}
	if release.Prerelease == nil || *release.Prerelease {
		return stableReleaseMetadata{}, errors.New("official CPA release is prerelease or missing prerelease metadata")
	}
	version, err := parseStableReleaseTag(release.TagName)
	if err != nil {
		return stableReleaseMetadata{}, errors.New("official CPA release tag is not canonical stable semver")
	}
	if _, err := parseSupportedUpdateVersion(version); err != nil {
		return stableReleaseMetadata{}, err
	}
	releaseURL := canonicalOfficialCPAReleaseURL(version)
	if trimmed := strings.TrimSpace(release.HTMLURL); isSafeOfficialCPAReleaseURL(trimmed, version) {
		releaseURL = trimmed
	}
	return stableReleaseMetadata{
		Version:      version,
		ReleaseNotes: sanitizeReleaseNotes(release.Body),
		ReleaseURL:   releaseURL,
		PublishedAt:  parsePublishedAt(release.PublishedAt),
	}, nil
}

func canonicalOfficialCPAReleaseURL(version string) string {
	if version == "" {
		return ""
	}
	return OfficialReleaseTagBaseURL + "v" + version
}

func isSafeOfficialCPAReleaseURL(raw string, version string) bool {
	return version != "" && raw == canonicalOfficialCPAReleaseURL(version)
}

func parsePublishedAt(raw string) *time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil || parsed.IsZero() {
		return nil
	}
	utc := parsed.UTC()
	return &utc
}

func isDisallowedReleaseNotesRune(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t'
}

func validateReleaseNotes(notes string) error {
	if notes == "" {
		return nil
	}
	if notes != strings.TrimSpace(notes) ||
		!utf8.ValidString(notes) ||
		len([]byte(notes)) > maxPersistedReleaseNotesBytes {
		return errors.New("release_notes has invalid shape")
	}
	for _, r := range notes {
		if isDisallowedReleaseNotesRune(r) {
			return errors.New("release_notes contains disallowed control character")
		}
	}
	return nil
}

func sanitizeReleaseNotes(raw string) string {
	if raw == "" {
		return ""
	}
	normalized := strings.ToValidUTF8(raw, "")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var b strings.Builder
	b.Grow(min(len(normalized), maxPersistedReleaseNotesBytes))
	for _, r := range normalized {
		if isDisallowedReleaseNotesRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := stripCPAReleaseNotesBoilerplate(b.String())
	if len(cleaned) <= maxPersistedReleaseNotesBytes {
		return cleaned
	}
	const ellipsis = "…"
	budget := maxPersistedReleaseNotesBytes - len(ellipsis)
	truncated := cleaned
	for len(truncated) > budget {
		_, size := utf8.DecodeLastRuneInString(truncated)
		if size <= 0 {
			break
		}
		truncated = truncated[:len(truncated)-size]
	}
	truncated = strings.TrimSpace(truncated)
	if truncated == "" {
		return ""
	}
	return truncated + ellipsis
}

func stripCPAReleaseNotesBoilerplate(raw string) string {
	if raw == "" {
		return ""
	}
	matches := cpaAssetBoilerplateMarkerRE.FindAllStringSubmatchIndex(raw, -1)
	if len(matches) == 0 {
		return strings.TrimSpace(raw)
	}
	var out strings.Builder
	out.Grow(len(raw))
	cursor := 0
	pendingStartEnd := -1
	for _, m := range matches {
		mStart, mEnd := m[0], m[1]
		kind := strings.ToLower(raw[m[2]:m[3]])
		if kind == "start" {
			if pendingStartEnd >= 0 {
				out.WriteString(raw[pendingStartEnd:mStart])
			} else {
				out.WriteString(raw[cursor:mStart])
			}
			pendingStartEnd = mEnd
			cursor = mStart
			continue
		}
		if pendingStartEnd >= 0 {
			pendingStartEnd = -1
			cursor = mEnd
			continue
		}
		out.WriteString(raw[cursor:mStart])
		cursor = mEnd
	}
	if pendingStartEnd >= 0 {
		out.WriteString(raw[pendingStartEnd:])
	} else {
		out.WriteString(raw[cursor:])
	}
	stripped := excessBlankLinesRE.ReplaceAllString(out.String(), "\n\n")
	return strings.TrimSpace(stripped)
}
