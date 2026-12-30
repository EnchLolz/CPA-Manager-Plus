package fullweb

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"time"
)

const (
	webAppManifestFilename = "manifest.webmanifest"
	webAppManifestName     = "CPAMP"
	webAppManifestIconPath = "/apple-touch-icon.png"
	webAppManifestIconSize = "180x180"
	webAppManifestIconType = "image/png"
)

var manifestLinkTagPattern = regexp.MustCompile(`(?is)<link\b[^>]*\brel\s*=\s*(?:"manifest"[^>]*|'manifest'[^>]*|manifest(?:\s[^>]*|/?))>`)

type webAppManifestIcon struct {
	Src   string `json:"src"`
	Sizes string `json:"sizes"`
	Type  string `json:"type"`
}

type webAppManifest struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	ShortName string               `json:"short_name"`
	Display   string               `json:"display"`
	Scope     string               `json:"scope"`
	StartURL  string               `json:"start_url"`
	Icons     []webAppManifestIcon `json:"icons"`
}

// marshalWebAppManifest builds the Web App Manifest scoped to the active
// control prefix. Scope and start_url omit a trailing slash so both the
// canonical control entry (<prefix>) and every nested console route
// (<prefix>/<route>) stay within the standalone Web App scope.
func marshalWebAppManifest(prefix string) ([]byte, error) {
	return json.Marshal(webAppManifest{
		ID:        prefix,
		Name:      webAppManifestName,
		ShortName: webAppManifestName,
		Display:   "standalone",
		Scope:     prefix,
		StartURL:  prefix,
		Icons: []webAppManifestIcon{
			{
				Src:   webAppManifestIconPath,
				Sizes: webAppManifestIconSize,
				Type:  webAppManifestIconType,
			},
		},
	})
}

func serveWebAppManifest(w http.ResponseWriter, r *http.Request, prefix string) {
	payload, err := marshalWebAppManifest(prefix)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	http.ServeContent(w, r, webAppManifestFilename, time.Time{}, bytes.NewReader(payload))
}

func applyWebAppManifestLink(document []byte, prefix string, includeCredentials bool) []byte {
	if prefix == "" {
		if !manifestLinkTagPattern.Match(document) {
			return document
		}
		return manifestLinkTagPattern.ReplaceAll(document, nil)
	}
	cleaned := manifestLinkTagPattern.ReplaceAll(document, nil)
	href := html.EscapeString(prefix) + "/" + webAppManifestFilename
	var tag []byte
	if includeCredentials {
		tag = []byte(`<link rel="manifest" href="` + href + `" crossorigin="use-credentials">`)
	} else {
		tag = []byte(`<link rel="manifest" href="` + href + `">`)
	}
	if loc := headCloseTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[0], tag)
	}
	if loc := headOpenTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[1], tag)
	}
	if loc := htmlOpenTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[1], tag)
	}
	return insertBytesAt(cleaned, 0, tag)
}
