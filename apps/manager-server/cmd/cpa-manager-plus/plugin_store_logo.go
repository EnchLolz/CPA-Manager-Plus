package main

import (
	"net/http"
	"strconv"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

const (
	pluginStoreLogoCSP          = "default-src 'none'; sandbox"
	pluginStoreLogoCacheControl = "private, max-age=1800"
)

func servePluginStoreLogo(w http.ResponseWriter, r *http.Request, token string, cache *pluginstore.LogoCache) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.EscapedPath() != r.URL.Path {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if cache == nil || !pluginstore.IsValidLogoToken(token) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	asset, ok := cache.Get(r.Context(), token)
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", pluginStoreLogoCSP)
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Vary", "Authorization")
	w.Header().Set("Cache-Control", pluginStoreLogoCacheControl)
	w.Header().Set("Content-Length", strconv.Itoa(len(asset.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.Data)
}

func (a *freshApplication) pluginStoreLogoCache() *pluginstore.LogoCache {
	if a == nil || a.legacyApp == nil || a.legacyApp.ProxyService == nil {
		return nil
	}
	return a.legacyApp.ProxyService.LogoCache()
}

func (u *upgradeCanonicalServer) pluginStoreLogoCache() *pluginstore.LogoCache {
	if u == nil || u.appCtx == nil || u.appCtx.ProxyService == nil {
		return nil
	}
	return u.appCtx.ProxyService.LogoCache()
}
