package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

const (
	cpaV0PluginStorePath        = "/v0/management/plugin-store"
	maxPluginStoreResponseBytes = 8 << 20
)

var (
	errPluginStoreResponseTooLarge           = errors.New("plugin store response exceeds size limit")
	errPluginStoreUnsupportedContentEncoding = errors.New("plugin store returned unsupported content encoding")
)

type pluginStoreContentEncoding uint8

const (
	pluginStoreEncodingIdentity pluginStoreContentEncoding = iota
	pluginStoreEncodingGzip
	pluginStoreEncodingUnsupported
)

func classifyPluginStoreContentEncoding(header http.Header) pluginStoreContentEncoding {
	if header == nil {
		return pluginStoreEncodingIdentity
	}
	gzipCount := 0
	for k, vals := range header {
		if !strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		if len(vals) == 0 {
			return pluginStoreEncodingUnsupported
		}
		for _, raw := range vals {
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" {
					return pluginStoreEncodingUnsupported
				}
				switch strings.ToLower(token) {
				case "identity":
					continue
				case "gzip":
					gzipCount++
					if gzipCount > 1 {
						return pluginStoreEncodingUnsupported
					}
				default:
					return pluginStoreEncodingUnsupported
				}
			}
		}
	}
	if gzipCount == 1 {
		return pluginStoreEncodingGzip
	}
	return pluginStoreEncodingIdentity
}

// SetBeforePluginStoreRead registers a best-effort pre-read hook invoked before
// proxying plugin store listing requests (for example, reconciling the managed
// CPAMP Plugins Store source entry in CPA configuration).
func (s *Service) SetBeforePluginStoreRead(fn func(context.Context)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.beforePluginStoreRead.Store(nil)
		return
	}
	s.beforePluginStoreRead.Store(&fn)
}

// SetAdaptedCache overrides the adapted.json cache used when projecting plugin
// store listing responses. Passing nil disables remote adaptation lookup.
func (s *Service) SetAdaptedCache(cache *pluginstore.AdaptedCache) {
	if s == nil {
		return
	}
	s.adaptedCache.Store(cache)
}

// LogoCache returns the LogoCache used when projecting plugin store listing
// responses.
func (s *Service) LogoCache() *pluginstore.LogoCache {
	if s == nil {
		return nil
	}
	return s.logoCache.Load()
}

// SetLogoCache overrides the LogoCache used when projecting plugin store
// listing responses. Passing nil disables logo token registration.
func (s *Service) SetLogoCache(cache *pluginstore.LogoCache) {
	if s == nil {
		return
	}
	s.logoCache.Store(cache)
}

func isPluginStoreListPath(method, requestPath string) bool {
	if method != http.MethodGet {
		return false
	}
	return requestPath == cpaV8PluginsStorePath || requestPath == cpaV0PluginStorePath
}

func isPluginStoreListRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	return isPluginStoreListPath(r.Method, r.URL.Path)
}

func (s *Service) proxyPluginStoreList(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if hookPtr := s.beforePluginStoreRead.Load(); hookPtr != nil && *hookPtr != nil {
		(*hookPtr)(r.Context())
	}
	proxiedReq := r.Clone(r.Context())
	proxiedReq.Header.Set("Accept-Encoding", "identity")
	s.proxyWithResponseHook(w, proxiedReq, writeError, true, false, false, s.rewritePluginStoreResponse)
}

func (s *Service) rewritePluginStoreResponse(resp *http.Response) error {
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Body == nil || resp.Body == http.NoBody {
		return nil
	}
	encoding := classifyPluginStoreContentEncoding(resp.Header)
	if encoding == pluginStoreEncodingUnsupported {
		_ = resp.Body.Close()
		return errPluginStoreUnsupportedContentEncoding
	}
	if resp.ContentLength > maxPluginStoreResponseBytes {
		_ = resp.Body.Close()
		return errPluginStoreResponseTooLarge
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxPluginStoreResponseBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if int64(len(rawBody)) > maxPluginStoreResponseBytes {
		return errPluginStoreResponseTooLarge
	}

	body := rawBody
	if encoding == pluginStoreEncodingGzip {
		gzReader, gzErr := gzip.NewReader(bytes.NewReader(rawBody))
		if gzErr != nil {
			return gzErr
		}
		decompressed, readErr := io.ReadAll(io.LimitReader(gzReader, maxPluginStoreResponseBytes+1))
		closeErr := gzReader.Close()
		if readErr != nil {
			return readErr
		}
		if int64(len(decompressed)) > maxPluginStoreResponseBytes {
			return errPluginStoreResponseTooLarge
		}
		if closeErr != nil {
			return closeErr
		}
		body = decompressed
		deleteProxyHeaderCaseInsensitive(resp.Header, "Content-Encoding")
	}

	var adapted *pluginstore.AdaptedIndex
	if cache := s.adaptedCache.Load(); cache != nil && pluginStoreBodyHasPlugins(body) {
		ctx := context.Background()
		if resp.Request != nil {
			ctx = resp.Request.Context()
		}
		adapted = cache.Get(ctx)
	}

	projected, ok := pluginstore.ProjectStoreResponseBodyWithLogos(body, adapted, s.logoCache.Load())
	if !ok {
		projected = body
	}

	resp.Body = io.NopCloser(bytes.NewReader(projected))
	resp.ContentLength = int64(len(projected))
	resp.TransferEncoding = nil
	deleteProxyHeaderCaseInsensitive(resp.Header, "Transfer-Encoding")
	deleteProxyHeaderCaseInsensitive(resp.Header, "Content-Length")
	resp.Header.Set("Content-Length", strconv.Itoa(len(projected)))
	return nil
}

func pluginStoreBodyHasPlugins(body []byte) bool {
	var envelope struct {
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	return len(envelope.Plugins) > 0
}
