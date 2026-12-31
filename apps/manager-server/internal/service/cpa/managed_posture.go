package cpa

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// PostureMismatchError records which core managed posture invariant failed
// against the destination CPA configuration document. It unwraps to
// ErrSourceConflict so callers checking errors.Is(err, ErrSourceConflict)
// remain compatible.
type PostureMismatchError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

func (e *PostureMismatchError) Error() string {
	if e == nil {
		return ErrSourceConflict.Error()
	}
	return fmt.Sprintf("%s: %s (%s)", ErrSourceConflict.Error(), e.Field, e.Reason)
}

func (e *PostureMismatchError) Unwrap() error {
	return ErrSourceConflict
}

// diagnoseManaged validates a New Managed embedded CPA document (with
// access.api-keys blanked by KeySnapshot, or prior to initial key install)
// against ONLY the 5 core managed posture invariants.
func (p proofPosture) diagnoseManaged(data []byte) (bool, string, string) {
	return p.diagnoseManagedCore(data, true)
}

// diagnoseManagedCore enforces the 5 core invariants shared by New Managed and
// Adopt destinations while permitting all other valid JSON fields, future CPA
// v8.x sections/keys, unknown subkeys, and JSON null values:
//
//  1. config-version == 8 (and valid JSON object);
//  2. Listener contract: server is a JSON object with server.host matching the
//     expected managed bind mode (container/native), server.port == 8317, and
//     server.tls.enable != true (absent/null/false OK);
//  3. Management authority: management is a JSON object with a valid bcrypt
//     secret-key digest, disable-control-panel == true,
//     disable-auto-update-panel == true, and allow-remote matching bind mode;
//  4. Access auth: access is a JSON object with access.api-keys present
//     (empty list before initial key install / after KeySnapshot blanking for
//     new_managed; string list for adopt); benign extra access.* keys are OK;
//  5. Path sandbox (ONLY these 3 path fields): oauth.auth-dir under Supervisor
//     root, plugins.dir under Supervisor root, and server.kv-store.path (when
//     server.kv-store is a JSON object and path is present & non-null) == "".
func (p proofPosture) diagnoseManagedCore(data []byte, requireEmptyKeys bool) (bool, string, string) {
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil || root == nil {
		return false, "config-version", "configuration payload is not a JSON object"
	}

	// 1. Schema version contract.
	rawVersion, ok := root["config-version"]
	if !ok || !exactJSONInt(rawVersion, 8) {
		return false, "config-version", "expected config-version 8"
	}

	// 2. Listener contract.
	rawServer, ok := root["server"]
	if !ok {
		return false, "server", "missing server section"
	}
	var server map[string]json.RawMessage
	if json.Unmarshal(rawServer, &server) != nil || server == nil {
		return false, "server", "server must be a JSON object"
	}
	var boundHost string
	if rawHost, exists := server["host"]; !exists || json.Unmarshal(rawHost, &boundHost) != nil || !p.validDestinationHost(boundHost) {
		return false, "server.host", "server.host does not match managed bind mode"
	}
	if rawPort, exists := server["port"]; !exists || !exactJSONInt(rawPort, 8317) {
		return false, "server.port", "expected server.port 8317"
	}
	if rawTLS, hasTLS := server["tls"]; hasTLS && !isJSONNull(rawTLS) {
		var tlsCfg map[string]json.RawMessage
		if json.Unmarshal(rawTLS, &tlsCfg) != nil || tlsCfg == nil {
			return false, "server.tls.enable", "server.tls must be a JSON object or null"
		}
		if rawEnable, hasEnable := tlsCfg["enable"]; hasEnable && !isJSONNull(rawEnable) {
			enable, ok := parseExactJSONBool(rawEnable)
			if !ok || enable {
				return false, "server.tls.enable", "server.tls.enable must not be true"
			}
		}
	}

	// 3. Management authority.
	rawMgmt, ok := root["management"]
	if !ok {
		return false, "management", "missing management section"
	}
	var management map[string]json.RawMessage
	if json.Unmarshal(rawMgmt, &management) != nil || management == nil {
		return false, "management", "management must be a JSON object"
	}
	var secret string
	if rawSecret, exists := management["secret-key"]; !exists || json.Unmarshal(rawSecret, &secret) != nil || !looksLikeBcrypt(secret) {
		return false, "management.secret-key", "management.secret-key must be a valid bcrypt digest"
	}
	if !exactJSONBool(management["disable-control-panel"], true) {
		return false, "management.disable-control-panel", "management.disable-control-panel must be true"
	}
	if !exactJSONBool(management["disable-auto-update-panel"], true) {
		return false, "management.disable-auto-update-panel", "management.disable-auto-update-panel must be true"
	}
	allowRemote, ok := parseExactJSONBool(management["allow-remote"])
	if !ok || !p.validDestinationBind(boundHost, allowRemote) {
		return false, "management.allow-remote", "management.allow-remote does not match managed bind mode"
	}

	// 4. Access auth.
	rawAccess, ok := root["access"]
	if !ok {
		return false, "access", "missing access section"
	}
	var access map[string]json.RawMessage
	if json.Unmarshal(rawAccess, &access) != nil || access == nil {
		return false, "access", "access must be a JSON object"
	}
	rawKeys, hasKeys := access["api-keys"]
	if !hasKeys {
		return false, "access.api-keys", "missing access.api-keys"
	}
	if !isStringSlice(rawKeys) {
		return false, "access.api-keys", "access.api-keys must be a string list"
	}
	if requireEmptyKeys && !emptyStringList(rawKeys) {
		return false, "access.api-keys", "expected empty pre-install access.api-keys list"
	}

	// 5. Path sandbox (ONLY oauth.auth-dir, plugins.dir, and server.kv-store.path).
	rawOAuth, ok := root["oauth"]
	if !ok {
		return false, "oauth.auth-dir", "missing oauth section"
	}
	var oauth map[string]json.RawMessage
	if json.Unmarshal(rawOAuth, &oauth) != nil || oauth == nil {
		return false, "oauth.auth-dir", "oauth must be a JSON object"
	}
	var authDir string
	if rawAuthDir, exists := oauth["auth-dir"]; !exists || json.Unmarshal(rawAuthDir, &authDir) != nil || !p.validAuthDir(authDir) {
		return false, "oauth.auth-dir", "oauth.auth-dir is outside managed supervisor root"
	}

	rawPlugins, ok := root["plugins"]
	if !ok {
		return false, "plugins.dir", "missing plugins section"
	}
	var plugins map[string]json.RawMessage
	if json.Unmarshal(rawPlugins, &plugins) != nil || plugins == nil {
		return false, "plugins.dir", "plugins must be a JSON object"
	}
	var pluginDir string
	if rawPluginDir, exists := plugins["dir"]; !exists || json.Unmarshal(rawPluginDir, &pluginDir) != nil || !p.validPluginDir(pluginDir) {
		return false, "plugins.dir", "plugins.dir is outside managed supervisor root"
	}

	if rawKV, hasKV := server["kv-store"]; hasKV && !isJSONNull(rawKV) {
		var kv map[string]json.RawMessage
		if json.Unmarshal(rawKV, &kv) != nil || kv == nil {
			return false, "server.kv-store", "server.kv-store must be a JSON object or null"
		}
		if rawPath, hasPath := kv["path"]; hasPath && !isJSONNull(rawPath) {
			var kvPath string
			if json.Unmarshal(rawPath, &kvPath) != nil || kvPath != "" {
				return false, "server.kv-store.path", "server.kv-store.path must be empty"
			}
		}
	}

	return true, "", ""
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func isStringSlice(raw json.RawMessage) bool {
	var s []string
	return json.Unmarshal(raw, &s) == nil && s != nil
}

func parseExactJSONBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

func exactJSONBool(raw json.RawMessage, want bool) bool {
	got, ok := parseExactJSONBool(raw)
	return ok && got == want
}

func exactJSONInt(raw json.RawMessage, want int) bool {
	var got int
	if json.Unmarshal(raw, &got) != nil || got != want {
		return false
	}
	var rawNum json.Number
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	dec.UseNumber()
	if dec.Decode(&rawNum) != nil {
		return false
	}
	i, err := rawNum.Int64()
	return err == nil && int(i) == want
}
