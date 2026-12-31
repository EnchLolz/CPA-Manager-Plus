package cpa

import (
	"context"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// This file is the Adopt half of the destination proof. An adopted destination is
// a Manager-owned installation — the Supervisor staged it from this Manager's own
// template and wrote the install-derived management credential into it — but its
// client keys, provider catalogue and gateway configuration belong to the source
// the operator adopted. The new_managed posture describes a template this Manager
// wrote whole, so it refuses exactly the parts an adoption is allowed to carry:
// more than two client keys and extra root sections. The plugin switch is not one
// of them: the plugin page opens for an adoption too, so the operator's own
// decision there must not invalidate the proof.
//
// The two postures therefore differ only in the rules the two strategies differ
// in. The proof itself is shared and unchanged: the authenticated read succeeded
// with the install-derived credential, and CPA rewrote that credential into its
// own bcrypt digest.

// adoptProofPosture is the adopted destination: the Supervisor template keyed by
// the install-derived management credential, carrying the adopted client list and
// whatever root sections the source carried.
func adoptProofPosture() proofPosture {
	return proofPosture{managed: true, adopt: true, host: "0.0.0.0", allowRemote: true, usageStatistics: true}
}

// DestinationPosture is the per-install posture of the destination CPA. It names
// the fact that is not a package constant: which strategy staged the destination.
// The recorded plugin opt-in is not part of it — that switch is the operator's to
// change on the plugin page, so it is not a proof of this Manager.
type DestinationPosture struct {
	// Adopt marks a destination staged by an adoption, selecting the adopted rules
	// instead of the new_managed template.
	Adopt bool
	// SupervisorRoots, when non-nil, binds directory posture validation to this
	// installation's canonical Runtime Supervisor root(s).
	SupervisorRoots []string
}

// PostureFor resolves the destination posture of one strategy. Only the
// strategies this Manager stages a destination for are answered, so a caller can
// never widen a posture it does not own: Connect External and every unknown
// strategy are refused.
func PostureFor(strategy string) (DestinationPosture, bool) {
	switch strategy {
	case "new_managed":
		return DestinationPosture{}, true
	case "adopt_existing", "upgrade_managed":
		return DestinationPosture{Adopt: true}, true
	default:
		return DestinationPosture{}, false
	}
}

// PostureForWithSupervisorRoots resolves the destination posture of one
// strategy bound to the installation's canonical Runtime Supervisor root(s).
func PostureForWithSupervisorRoots(strategy string, roots []string) (DestinationPosture, bool) {
	posture, ok := PostureFor(strategy)
	if !ok {
		return DestinationPosture{}, false
	}
	if roots == nil {
		posture.SupervisorRoots = []string{}
	} else {
		posture.SupervisorRoots = append([]string{}, roots...)
	}
	return posture, true
}

// PostureSelector resolves the posture of the installation this transport serves.
// It is installed once, at construction, and re-read on every request, so a
// checkpoint that changed underneath fails closed instead of holding a stale
// posture.
type PostureSelector func() (DestinationPosture, bool)

// SetPostureSelector installs the per-install posture of a profile whose strategy
// is known only after construction. The private profile and the External profile
// never call it: their posture is fixed, and a selector would be a second answer.
func (t *Transport) SetPostureSelector(select_ PostureSelector) {
	if t == nil {
		return
	}
	t.postureFor = select_
}

// postureOf resolves the posture of this request. A selector that cannot answer
// refuses; it never degrades to the loosest posture.
func (t *Transport) postureOf() proofPosture {
	if t == nil {
		return proofPosture{deny: true}
	}
	if t.postureFor == nil {
		return t.posture
	}
	v, ok := t.postureFor()
	if !ok {
		return proofPosture{deny: true}
	}
	base := managedProofPosture
	if v.Adopt {
		base = adoptProofPosture()
	}
	if v.SupervisorRoots != nil {
		return base.withSupervisorRoots(v.SupervisorRoots)
	}
	if t.supervisorRootsConfigured {
		base.supervisorRoots = t.supervisorRoots
		base.supervisorRootsConfigured = true
	}
	return base
}

// diagnoseAdopt validates the adopted destination posture against the 5 core
// managed invariants while accepting the adopted client key list shape.
func (p proofPosture) diagnoseAdopt(data []byte) (bool, string, string) {
	return p.diagnoseManagedCore(data, false)
}

// validKeys is the client-key policy of one posture. An adopted destination
// carries the source's opaque list plus any keys added afterwards: any
// non-empty duplicate-free set of printable keys. A Manager-owned New Managed
// destination carries any non-empty duplicate-free set of canonical or valid
// custom client keys. Only the private loopback S1/S2 fixture retains its
// intentional two-key bound.
func (p proofPosture) validKeys(keys []string) bool {
	if p.deny {
		return false
	}
	if p.adopt {
		if len(keys) < 1 {
			return false
		}
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			if !validExternalKey(key) || seen[key] {
				return false
			}
			seen[key] = true
		}
		return true
	}
	if !p.managed {
		if len(keys) < 1 || len(keys) > 2 {
			return false
		}
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			if !model.ValidCanonicalClientKey(key) || seen[key] {
				return false
			}
			seen[key] = true
		}
		return true
	}
	if len(keys) < 1 {
		return false
	}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !model.ValidManagedClientKey(key) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// ProveAdoptedDestination proves one adopted destination with the
// install-derived management credential and returns its client keys.
//
// It runs the production proof rather than a subset of it: the adopted posture on
// a transport of its own, then `KeySnapshot`, which is the same function gateway
// admission and the Adopt completion path call. Every core invariant of the
// adopted destination is therefore exercised here — config-version 8, listener
// host/port and disabled TLS, management authority (bcrypt secret, disabled
// panels, and allow-remote bind mode), the access api-keys list and client-key
// policy, and the three sandboxed paths (oauth.auth-dir, plugins.dir, and empty
// server.kv-store.path) — and a document that fails one of them is refused
// exactly as the product refuses it.
//
// The posture is a package constant of this proof, not a caller input: this
// function has no record to read, and the whole point is that the document alone
// must prove the Supervisor template. It is exported because the real-CPA harness
// runs it after a migration; nothing here grants a write.
func ProveAdoptedDestination(ctx context.Context, endpoint, managementKey string, supervisorRoots ...string) ([]string, error) {
	transport := NewTransportForEndpoint(endpoint)
	// The transport's default is the New Managed template, whose exact root count
	// an adopted document never carries.
	posture := adoptProofPosture()
	if len(supervisorRoots) > 0 {
		posture = posture.withSupervisorRoots(supervisorRoots)
	}
	transport.posture = posture
	snapshot, err := transport.KeySnapshot(ctx, managementKey)
	if err != nil {
		return nil, err
	}
	return snapshot.Keys, nil
}
