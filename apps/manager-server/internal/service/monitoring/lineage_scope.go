package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

// LineageScopeAliases reports the historical selectors included in analytics.
type LineageScopeAliases struct {
	AuthIndices []string `json:"auth_indices,omitempty"`
	AuthFiles   []string `json:"auth_files,omitempty"`
	Revision    string   `json:"revision,omitempty"`
}

func lineageTarget(fields usageidentity.Fields, file string) credentiallineage.ScopeTarget {
	return credentiallineage.ScopeTarget{
		Provider: fields.AuthProviderSnapshot, AuthIndex: fields.AuthIndex, FileName: file,
		AccountSnapshot: fields.AccountSnapshot, AccountIDSnapshot: fields.AuthAccountIDSnapshot,
		ProjectIDSnapshot: fields.AuthProjectIDSnapshot,
	}
}

func (s *Service) resolveAccountLineageScopes(ctx context.Context, targets []credentiallineage.ScopeTarget) ([]credentiallineage.CredentialHistoryScope, error) {
	var providers []string
	needsGraph, providerLookup := false, false
	for _, target := range targets {
		if strings.TrimSpace(target.AuthIndex) == "" || (strings.TrimSpace(target.Provider) == "" && strings.TrimSpace(target.FileName) == "") {
			continue
		}
		needsGraph = true
		if strings.TrimSpace(target.Provider) == "" {
			providerLookup = true
			break
		}
		providers = append(providers, target.Provider)
	}
	if !needsGraph {
		return nil, nil
	}
	if providerLookup {
		providers = nil
	}
	graph, err := s.store.LoadActiveCredentialLineageGraph(ctx, providers...)
	if err != nil || graph.Empty() {
		return nil, err
	}
	return graph.ResolveUsageScopesBatch(targets), nil
}

func historyEvidenceScope(loc credentiallineage.ScopeLocator) usageeventrepo.CredentialScopeLocator {
	return usageeventrepo.CredentialScopeLocator{Provider: loc.ExactProvider, AuthFile: loc.FileName, AuthIndex: loc.AuthIndex,
		MinTimestampMS: loc.ValidFromMS, MaxTimestampMS: loc.ValidUntilMS, HistoryKey: loc.LineageKey}
}

type historyLineageAlias struct {
	owner  string
	legacy bool
	eras   []credentiallineage.ScopeLocator
}

func (s *Service) historyLineageAliases(ctx context.Context, keys []string, valid []bool, scopes []credentiallineage.CredentialHistoryScope, canonicalLegacy map[string]string, legacyConflicts map[string]struct{}) (map[string]historyLineageAlias, error) {
	canonical := make(map[string]struct{}, len(keys))
	for index, key := range keys {
		if valid[index] {
			canonical[key] = struct{}{}
		}
	}
	aliases := make(map[string]historyLineageAlias)
	conflicts := make(map[string]struct{})
	claim := func(key, owner string, era credentiallineage.ScopeLocator, legacy bool) {
		if _, reserved := canonical[key]; reserved || key == "" {
			return
		}
		if _, conflicted := conflicts[key]; conflicted {
			return
		}
		alias := aliases[key]
		if legacy {
			if _, conflicted := legacyConflicts[key]; conflicted {
				return
			}
			if current := canonicalLegacy[key]; current != "" && current != owner {
				delete(canonicalLegacy, key)
				legacyConflicts[key] = struct{}{}
				return
			}
		}
		if alias.owner != "" && alias.owner != owner {
			delete(aliases, key)
			delete(canonicalLegacy, key)
			conflicts[key] = struct{}{}
			return
		}
		if alias.owner == "" || (alias.legacy && !legacy) {
			alias = historyLineageAlias{owner: owner, legacy: legacy}
		}
		if legacy == alias.legacy {
			alias.eras = append(alias.eras, era)
		}
		aliases[key] = alias
	}
	for index, scope := range scopes {
		if !valid[index] {
			continue
		}
		for _, ancestor := range scope.Ancestors {
			if ancestor.ExactProvider != "" {
				continue // History-only eras must not be folded through account-key rollups.
			}
			if key, ok := ancestor.AccountKey(); ok {
				claim(key, keys[index], ancestor, false)
			}
			if ancestor.Provider != "codex" || ancestor.AccountIDSnapshot == "" {
				continue
			}
			key, allowed, err := s.store.UsageEvents.ResolveCodexLegacyAccountKey(ctx, ancestor.IdentityFields())
			if err != nil {
				return nil, err
			}
			if allowed {
				claim(key, keys[index], ancestor, true)
			}
		}
	}
	return aliases, nil
}

func (s *Service) foldLineageHistoryTotals(ctx context.Context, totals, core map[string]*accountHistoryTotal, prices map[string]store.ModelPrice, aliases map[string]historyLineageAlias, includeLegacy, rollupCaughtUp bool) (map[string]bool, error) {
	partial := make(map[string]bool)
	type interval struct{ from, to int64 }
	type rawCoverage struct{ incomplete, rawDeleted bool }
	coverageByRange := make(map[interval]rawCoverage)
	var queries []store.AccountWindowUsageQuery
	var owners []string
	for key, alias := range aliases {
		if alias.legacy && !includeLegacy {
			continue
		}
		whole, observed := totals[key], core[key]
		delete(totals, key)
		foldWhole := false
		aliasPartial := false
		var eras []interval
		for _, era := range alias.eras {
			if era.ValidFromMS == nil && era.ValidUntilMS == nil {
				foldWhole = true
				break
			}
			from, to, ok := era.IntersectsRange(0, math.MaxInt64)
			if !ok {
				continue
			}
			rangeKey := interval{from, to}
			coverage, checked := coverageByRange[rangeKey]
			if !checked && to > max(from, 1) {
				raw, err := s.store.UsageArchives.RawCoverageBounds(ctx, max(from, 1), to)
				if err != nil {
					return nil, err
				}
				coverage = rawCoverage{incomplete: raw.Incomplete, rawDeleted: raw.RawDeletedEventCount > 0}
				coverageByRange[rangeKey] = coverage
			}
			inside := func(total *accountHistoryTotal) bool {
				return total != nil && total.firstSeenMS > 0 && total.lastSeenMS > 0 &&
					era.ContainsTimestamp(total.firstSeenMS) && era.ContainsTimestamp(total.lastSeenMS)
			}
			if rollupCaughtUp && !coverage.incomplete {
				if whole == nil && observed == nil {
					continue // Complete rollups show this ancestor has no events.
				}
				// The extrema include archived events, so raw deletion does not
				// prevent folding a rollup proven to be entirely inside this era.
				if inside(whole) && (observed == nil || inside(observed)) {
					foldWhole = true
					break
				}
			}
			aliasPartial = aliasPartial || coverage.rawDeleted || coverage.incomplete
			eras = append(eras, rangeKey)
		}
		if foldWhole {
			if whole != nil {
				mergeAccountHistoryTotal(totals, alias.owner, whole)
			}
			continue
		}
		if len(eras) == 0 {
			continue
		}
		if aliasPartial {
			partial[alias.owner] = true
		}
		for _, era := range eras {
			queries = append(queries, store.AccountWindowUsageQuery{RequestIndex: len(owners), AccountKey: key,
				FromMS: era.from, ToMS: era.to, Lineage: true, IncludeRawFirstSeen: true})
		}
		owners = append(owners, alias.owner)
	}
	if len(queries) == 0 {
		return partial, nil
	}
	// Raw rows carry exact event timestamps and pricing bands. If archive
	// removed any rows, report partial coverage rather than fold an unbounded
	// rollup whose counts cannot be attributed to these eras.
	rows, err := s.store.AccountWindowModelStats(ctx, queries)
	if err != nil {
		return nil, err
	}
	for index, total := range buildAccountWindowUsageTotals(rows, prices) {
		total.costAvailable = true
		mergeAccountHistoryTotal(totals, owners[index], total)
	}
	return partial, nil
}

func (s *Service) foldHistoryEvidenceTotals(ctx context.Context, totals map[string]*accountHistoryTotal, prices map[string]store.ModelPrice,
	keys []string, scopes []credentiallineage.CredentialHistoryScope, legacy, apiKeys map[string]string) error {
	type historyCandidate struct {
		window     store.AccountWindowUsageQuery
		accountKey string
	}
	var candidates []historyCandidate
	owners := make(map[string]int)
	ownerCounts := make(map[int]int)
	var ownerKeys []string
	for i, scope := range scopes {
		if scope.Ambiguous {
			continue
		}
		owner := keys[i]
		for _, anc := range scope.Ancestors {
			if owner == "" || anc.ExactProvider == "" {
				continue
			}
			from, to, ok := anc.IntersectsRange(0, math.MaxInt64)
			if !ok {
				continue
			}
			n, found := owners[owner]
			if !found {
				n = len(ownerKeys)
				owners[owner] = n
				ownerKeys = append(ownerKeys, owner)
			}
			// Keys directly requested or already folded into this owner retain
			// their original accounting (notably a stable Codex member key).
			excluded := []string{owner}
			ancKey, ancKeyOK := anc.AccountKey()
			if ancKeyOK && ancKey != owner {
				for _, canonical := range keys {
					if canonical == ancKey {
						excluded = append(excluded, ancKey)
						break
					}
				}
			}
			for _, aliases := range []map[string]string{legacy, apiKeys} {
				for key, target := range aliases {
					if target == owner {
						excluded = append(excluded, key)
					}
				}
			}
			loc := historyEvidenceScope(anc)
			ownerCounts[n]++
			candidates = append(candidates, historyCandidate{
				window: store.AccountWindowUsageQuery{
					RequestIndex:        n,
					FromMS:              from,
					ToMS:                to,
					HistoryScope:        &loc,
					ExcludedAccountKeys: excluded,
					IncludeRawFirstSeen: true,
				},
				accountKey: ancKey,
			})
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	var rollupQueries []store.HistoryEvidenceRollupQuery
	var fallbackQueries []store.AccountWindowUsageQuery
	for idx, candidate := range candidates {
		loc := candidate.window.HistoryScope
		if ownerCounts[candidate.window.RequestIndex] == 1 &&
			candidate.accountKey != "" &&
			loc != nil && loc.MinTimestampMS != nil && loc.MaxTimestampMS != nil {
			rollupQueries = append(rollupQueries, store.HistoryEvidenceRollupQuery{
				QueryIndex:          idx,
				AccountKey:          candidate.accountKey,
				AuthFile:            loc.AuthFile,
				AuthIndex:           loc.AuthIndex,
				ExactProvider:       loc.Provider,
				HistoryKey:          loc.HistoryKey,
				OldFirstMS:          *loc.MinTimestampMS,
				OldLastMS:           *loc.MaxTimestampMS,
				ExcludedAccountKeys: candidate.window.ExcludedAccountKeys,
			})
		} else {
			fallbackQueries = append(fallbackQueries, candidate.window)
		}
	}

	if len(rollupQueries) > 0 {
		rollupRes, err := s.store.LoadHistoryEvidencePricingRows(ctx, rollupQueries)
		if err != nil {
			return err
		}
		for queryIdx, pricingRows := range rollupRes.RowsByQueryIndex {
			if len(pricingRows) == 0 {
				continue
			}
			owner := ownerKeys[candidates[queryIdx].window.RequestIndex]
			for _, total := range buildPricingAccountHistoryTotals(pricingRows, prices) {
				total.costAvailable = true
				mergeAccountHistoryTotal(totals, owner, total)
			}
		}
		for _, queryIdx := range rollupRes.FallbackIndices {
			fallbackQueries = append(fallbackQueries, candidates[queryIdx].window)
		}
	}
	if len(fallbackQueries) == 0 {
		return nil
	}
	rows, err := s.store.AccountWindowModelStats(ctx, fallbackQueries)
	if err != nil {
		return err
	}
	for n, total := range buildAccountWindowUsageTotals(rows, prices) {
		total.costAvailable = true
		mergeAccountHistoryTotal(totals, ownerKeys[n], total)
	}
	return nil
}

func (s *Service) buildAnalyticsFilter(ctx context.Context, filter store.AnalyticsFilter) (store.AnalyticsFilter, *LineageScopeAliases, error) {
	if len(filter.AuthFiles) == 0 || len(filter.AuthIndices) == 0 {
		return filter, nil, nil
	}
	files := uniqueAccountHistoryKeys(filter.AuthFiles)
	indices := uniqueAccountHistoryKeys(filter.AuthIndices)
	if len(files) == 0 || len(indices) == 0 {
		return filter, nil, nil
	}
	providers := uniqueAccountHistoryKeys(filter.Providers)
	graph, err := s.store.LoadActiveCredentialLineageGraph(ctx, providers...)
	if err != nil || graph.Empty() {
		return filter, nil, err
	}
	if len(providers) == 0 {
		// Let the graph infer a provider only when the file/index is unambiguous.
		providers = []string{""}
	}
	var targets []credentiallineage.ScopeTarget
	for _, file := range files {
		for _, index := range indices {
			for _, provider := range providers {
				targets = append(targets, credentiallineage.ScopeTarget{Provider: provider, FileName: file, AuthIndex: index})
			}
		}
	}

	aliasIndices, aliasFiles := map[string]struct{}{}, map[string]struct{}{}
	var locators usageeventrepo.CredentialScopeFilter
	type providerValue struct{ provider, value string }
	lineageFiles, lineageIndices := map[providerValue]struct{}{}, map[providerValue]struct{}{}
	hasExplicitProvider := providers[0] != ""
	// Use presence flags as well as bound values when coalescing identical tuples.
	type locatorKey struct {
		provider, file, index string
		from, to              int64
		minSet, maxSet        bool
		historyKey            string
		rawIndex              bool
	}
	seen := make(map[locatorKey]struct{})
	lineageTuples := make(map[locatorKey]struct{})
	add := func(locator credentiallineage.ScopeLocator, bridged bool) {
		if locator.ExactProvider != "" {
			key := locatorKey{provider: locator.ExactProvider, file: locator.FileName, index: locator.AuthIndex, historyKey: locator.LineageKey}
			if _, found := seen[key]; !found {
				seen[key] = struct{}{}
				locators = append(locators, historyEvidenceScope(locator))
			}
			return
		}
		if bridged {
			provider := locator.Provider
			if !hasExplicitProvider {
				provider = ""
			}
			lineageFiles[providerValue{provider, locator.FileName}] = struct{}{}
			lineageIndices[providerValue{provider, locator.AuthIndex}] = struct{}{}
			lineageTuples[locatorKey{provider: provider, file: locator.FileName, index: locator.AuthIndex}] = struct{}{}
		}
		key := locatorKey{provider: locator.Provider, file: locator.FileName, index: locator.AuthIndex}
		if locator.ValidFromMS != nil {
			key.minSet, key.from = true, *locator.ValidFromMS
		}
		if locator.ValidUntilMS != nil {
			key.maxSet, key.to = true, *locator.ValidUntilMS
		}
		if _, found := seen[key]; found {
			return
		}
		seen[key] = struct{}{}
		locators = append(locators, usageeventrepo.CredentialScopeLocator{
			Provider: locator.Provider, AuthFile: locator.FileName, AuthIndex: locator.AuthIndex,
			MinTimestampMS: locator.ValidFromMS, MaxTimestampMS: locator.ValidUntilMS, MatchLegacySource: bridged,
		})
	}
	addOriginal := func(locator credentiallineage.ScopeLocator) {
		key := locatorKey{file: locator.FileName, index: locator.RawAuthIndex, rawIndex: true}
		if _, found := seen[key]; !found {
			seen[key] = struct{}{}
			locators = append(locators, usageeventrepo.CredentialScopeLocator{AuthFile: key.file, AuthIndex: key.index, MatchRawIndex: true})
		}
	}
	// Analytics unions observations, rather than assigning totals to separate owners.
	scopes := make([]credentiallineage.CredentialHistoryScope, 0, len(targets))
	for _, target := range targets {
		scopes = append(scopes, graph.ResolveScope(target))
	}
	hasAuthoritative := false
	for _, scope := range scopes {
		if scope.Ambiguous || len(scope.Ancestors) == 0 {
			continue
		}
		authoritative := false
		for _, ancestor := range scope.Ancestors {
			authoritative = authoritative || ancestor.ExactProvider == ""
		}
		if authoritative {
			hasAuthoritative = true
			add(scope.Canonical, true)
		} else {
			addOriginal(scope.Canonical)
		}
		for _, ancestor := range scope.Ancestors {
			add(ancestor, true)
			aliasIndices[ancestor.AuthIndex] = struct{}{}
			aliasFiles[ancestor.FileName] = struct{}{}
		}
	}
	if len(aliasIndices) == 0 {
		return filter, nil, nil
	}
	// Preserve unrelated selections and explicitly selected ancestors. Skip
	// synthetic Cartesian pairs of lineage components that belong to different eras.
	for _, scope := range scopes {
		locator := scope.Canonical
		if !hasAuthoritative {
			addOriginal(locator)
			continue
		}
		if _, hasOriginal := seen[locatorKey{file: locator.FileName, index: locator.RawAuthIndex, rawIndex: true}]; hasOriginal {
			continue
		}
		key := locatorKey{provider: locator.Provider, file: locator.FileName, index: locator.AuthIndex}
		if _, alreadyUnbounded := seen[key]; alreadyUnbounded {
			continue
		}
		_, exactLineageTuple := lineageTuples[key]
		_, fileInLineage := lineageFiles[providerValue{locator.Provider, locator.FileName}]
		_, indexInLineage := lineageIndices[providerValue{locator.Provider, locator.AuthIndex}]
		if exactLineageTuple || !fileInLineage || !indexInLineage {
			add(locator, false)
		}
	}
	filter.CredentialScopes = locators
	filter.AuthFiles, filter.AuthIndices = nil, nil
	return filter, &LineageScopeAliases{
		AuthIndices: sortedSetValues(aliasIndices), AuthFiles: sortedSetValues(aliasFiles),
		Revision: lineageScopeRevision(locators),
	}, nil
}

func lineageScopeRevision(locators usageeventrepo.CredentialScopeFilter) string {
	tuples := make([]string, 0, len(locators))
	for _, locator := range locators {
		locator.MatchLegacySource = false   // Hash only the resolved identity and bounds.
		encoded, _ := json.Marshal(locator) // All fields are JSON primitives.
		tuples = append(tuples, string(encoded))
	}
	sort.Strings(tuples)
	digest := sha256.Sum256([]byte(strings.Join(tuples, "\n")))
	return hex.EncodeToString(digest[:8])
}

func (s *Service) lineageHeaderSnapshots(ctx context.Context, graph *credentiallineage.ActiveLineageGraph, sinceMS int64, limit int) ([]store.HeaderSnapshot, error) {
	fetchLimit := limit
	if !graph.Empty() {
		fetchLimit += min(limit, 100)
	}
	var scopedRows []store.HeaderSnapshot
	var verifiedRows []store.HeaderSnapshot
	readScopes := false
	for {
		rows, available := s.monitoringReader.HeaderSnapshots(ctx, sinceMS, fetchLimit)
		if !available {
			var err error
			rows, err = s.store.LatestHeaderSnapshots(ctx, sinceMS, fetchLimit)
			if err != nil {
				return nil, err
			}
		}
		if graph.Empty() {
			return rows, nil
		}
		if !readScopes {
			var err error
			scopes, history := missingLineageHeaderScopes(graph, rows, sinceMS)
			scopedRows, err = s.store.UsageEvents.LatestHeaderSnapshotsForScopes(ctx, sinceMS, scopes)
			if err != nil {
				return nil, err
			}
			verifiedRows, err = s.store.UsageEvents.LatestHeaderSnapshotsForScopes(ctx, sinceMS, history)
			if err != nil {
				return nil, err
			}
			readScopes = true
		}
		projected := projectLineageHeaders(graph, append(rows, scopedRows...), verifiedRows, limit)
		if len(rows) < fetchLimit || (len(projected) == limit && !newerLineageHeader(rows[len(rows)-1], projected[limit-1])) {
			return projected, nil
		}
		// Head precedence can move an item behind the original page boundary.
		// Widen until omitted ordinary snapshots cannot enter this page.
		fetchLimit *= 2
	}
}

type lineageHeaderKey struct{ provider, file, index string }

func headerLocator(row store.HeaderSnapshot) lineageHeaderKey {
	file := row.AuthFileSnapshot
	if file == "" && row.AuthIndex != "" {
		file = row.Source
	}
	return lineageHeaderKey{credentiallineage.CanonicalScopeProvider(row.AuthProviderSnapshot), file, strings.ToLower(strings.TrimSpace(row.AuthIndex))}
}

func missingLineageHeaderScopes(graph *credentiallineage.ActiveLineageGraph, rows []store.HeaderSnapshot, sinceMS int64) (scopes, history usageeventrepo.CredentialScopeFilter) {
	observed := make(map[lineageHeaderKey]bool, len(rows))
	for _, row := range rows {
		observed[headerLocator(row)] = true
	}
	seen := make(map[lineageHeaderKey]bool)
	add := func(loc credentiallineage.ScopeLocator) {
		key := lineageHeaderKey{loc.Provider, loc.FileName, loc.AuthIndex}
		if seen[key] || (loc.ValidUntilMS != nil && *loc.ValidUntilMS < sinceMS) {
			return
		}
		seen[key] = true
		scopes = append(scopes, usageeventrepo.CredentialScopeLocator{Provider: loc.Provider, AuthFile: loc.FileName,
			AuthIndex: loc.AuthIndex, MinTimestampMS: loc.ValidFromMS, MaxTimestampMS: loc.ValidUntilMS, MatchLegacySource: true})
	}
	for _, era := range graph.TerminalEras() {
		if era.Ancestor.ExactProvider != "" && era.Ancestor.ValidUntilMS != nil && *era.Ancestor.ValidUntilMS >= sinceMS {
			history = append(history, historyEvidenceScope(era.Ancestor))
		}
		if observed[lineageHeaderKey{era.Head.Provider, era.Head.FileName, era.Head.AuthIndex}] {
			continue
		}
		// The canonical row may exist outside the initial page or under a
		// colliding v1 projection key. Check it before using ancestor evidence.
		add(era.Head)
		if era.Ancestor.ExactProvider == "" {
			add(era.Ancestor)
		}
	}
	return scopes, history
}

func projectLineageHeaders(graph *credentiallineage.ActiveLineageGraph, rows, verifiedRows []store.HeaderSnapshot, limit int) []store.HeaderSnapshot {
	type observation struct {
		row       store.HeaderSnapshot
		projected bool
	}
	latest := make(map[lineageHeaderKey]observation, len(rows))
	out := make([]store.HeaderSnapshot, 0, len(rows))
	verifiedIDs := make(map[int64]bool, len(verifiedRows))
	add := func(row store.HeaderSnapshot, verified bool) {
		key := headerLocator(row)
		projected := false
		if head, ok := graph.ResolveUsageTerminalHead(row.AuthProviderSnapshot, key.index, row.AuthFileSnapshot,
			key.file, "", row.TimestampMS, verified); ok {
			row.AuthFileSnapshot, row.AuthIndex, row.AuthProviderSnapshot = head.FileName, head.AuthIndex, head.Provider
			key = headerLocator(row)
			projected = true
		}
		if key.file == "" {
			// Preserve the repository's own account/source-keyed observations.
			out = append(out, row)
			return
		}
		previous, exists := latest[key]
		if !exists || (previous.projected && !projected) ||
			(previous.projected == projected && newerLineageHeader(row, previous.row)) {
			latest[key] = observation{row, projected}
		}
	}
	for _, row := range verifiedRows {
		verifiedIDs[row.ID] = true
		add(row, true)
	}
	for _, row := range rows {
		if !verifiedIDs[row.ID] {
			add(row, false)
		}
	}
	for _, winner := range latest {
		out = append(out, winner.row)
	}
	sort.Slice(out, func(i, j int) bool { return newerLineageHeader(out[i], out[j]) })
	return out[:min(limit, len(out))]
}

func newerLineageHeader(left, right store.HeaderSnapshot) bool {
	return left.TimestampMS > right.TimestampMS || (left.TimestampMS == right.TimestampMS && left.ID > right.ID)
}
