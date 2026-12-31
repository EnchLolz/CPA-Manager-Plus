package httpapi

import (
	"bytes"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/fullweb"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

// FullWebHandler is the shared embed/static seam. Production has no verified
// effective snapshot yet and must not manufacture one to activate this mount.
func FullWebHandler(snapshot routing.RoutingSnapshot, api http.Handler) http.Handler {
	return FullWebHandlerWithEdgeAuth(snapshot, api, config.EdgeAuthSameOriginCookiesFromEnv())
}

func FullWebHandlerWithEdgeAuth(snapshot routing.RoutingSnapshot, api http.Handler, edgeAuthSameOriginCookies bool) http.Handler {
	dist, _ := fs.Sub(embeddedPanel, "web/fullweb")
	return fullweb.Handler{Snapshot: snapshot, Dist: dist, API: api, EdgeAuthSameOriginCookies: edgeAuthSameOriginCookies}
}

func BootstrapWebHandler() http.Handler {
	return BootstrapWebHandlerWithEdgeAuth(config.EdgeAuthSameOriginCookiesFromEnv())
}

func BootstrapWebHandlerWithEdgeAuth(edgeAuthSameOriginCookies bool) http.Handler {
	dist, _ := fs.Sub(embeddedPanel, "web/fullweb")
	return fullweb.BootstrapHandler{Dist: dist, EdgeAuthSameOriginCookies: edgeAuthSameOriginCookies}
}

func InitialFullWebHandler(target string, api http.Handler) http.Handler {
	return InitialFullWebHandlerWithEdgeAuth(target, api, config.EdgeAuthSameOriginCookiesFromEnv())
}

func InitialFullWebHandlerWithEdgeAuth(target string, api http.Handler, edgeAuthSameOriginCookies bool) http.Handler {
	dist, _ := fs.Sub(embeddedPanel, "web/fullweb")
	return fullweb.InitialHandler{Target: target, Dist: dist, API: api, EdgeAuthSameOriginCookies: edgeAuthSameOriginCookies}
}

// ProtectBrandResources also wraps the pre-ready listener: fixed immutable
// brand delivery needs no product/data initialization or authentication.
func ProtectBrandResources(next http.Handler) http.Handler {
	return routing.ProtectBrandResources(next, brandHandler(embeddedPanel))
}

func brandHandler(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		middleware.SetNoIndexHeader(w)
		w.Header().Set("Cache-Control", "no-cache")
		if !routing.ExactBrandResource(r) || assets == nil {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(assets, "web"+r.URL.Path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		contentType := "image/x-icon"
		if strings.HasSuffix(r.URL.Path, ".png") {
			contentType = "image/png"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(data))
	})
}
