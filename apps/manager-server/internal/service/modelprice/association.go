package modelprice

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// LookupCandidates is independent of sync feedback: even a saved model may
// need a different provider entry or a catalog ID unrelated to its local alias.
func (s *Service) fetchModelsDevCatalog(ctx context.Context) (fetchedModelPriceSource, error) {
	for _, source := range s.syncSources {
		if source.Source != SyncSourceModelsDev || source.currentURL() == "" {
			continue
		}
		client, _, err := s.syncHTTPClient(ctx)
		if err != nil {
			return fetchedModelPriceSource{}, err
		}
		fetchCtx := ctx
		cancel := func() {}
		if s.syncSourceTimeout > 0 {
			fetchCtx, cancel = context.WithTimeout(ctx, s.syncSourceTimeout)
		}
		defer cancel()
		fetched, _, err := source.Fetch(fetchCtx, source.currentURL(), client)
		if err != nil {
			return fetchedModelPriceSource{}, err
		}
		return fetched, nil
	}
	return fetchedModelPriceSource{}, errors.New("model price sync failed: models.dev source is not configured")
}

func (s *Service) LookupCandidates(ctx context.Context, modelID, query string) (SyncCandidateSet, error) {
	result := SyncCandidateSet{Model: modelID, Candidates: []SyncCandidate{}}
	fetched, err := s.fetchModelsDevCatalog(ctx)
	if err != nil {
		return result, err
	}
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		collection := modelPriceCollection{Metadata: fetched.Metadata}
		for _, id := range sortedPriceKeys(fetched.Prices) {
			collection.Entries = append(collection.Entries, modelPriceSourceEntry{Key: id, Price: fetched.Prices[id]})
		}
		result.Candidates = append(result.Candidates, newModelPriceCollectionMatcher(collection).findCandidateModelPrices(modelID)...)
		return result, nil
	}
	ids := make([]string, 0)
	for id := range fetched.Prices {
		if matchesCatalogQuery(id, terms) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	const limit = 40
	for _, id := range ids[:min(len(ids), limit)] {
		price := fetched.Prices[id]
		result.Candidates = append(result.Candidates, SyncCandidate{SourceModelID: price.SourceModelID, Price: price})
	}
	return result, nil
}

func matchesCatalogQuery(id string, terms []string) bool {
	id = strings.ToLower(id)
	for _, term := range terms {
		if !strings.Contains(id, term) {
			return false
		}
	}
	return true
}

// refreshPinnedPrices replaces any automatic selection for a pinned model.
// Absence (including a source failure) leaves the stored row untouched.
func refreshPinnedPrices(selection priceSelectionResult, catalog modelPriceCollection, existing map[string]store.ModelPrice, requested []string) []string {
	scope := requestedModelScope(requested)
	var byID map[string]store.ModelPrice
	var preserved []string
	for id, previous := range existing {
		if previous.AssociationMode != model.ModelPriceAssociationPinned || (scope != nil && !scope[id]) {
			continue
		}
		if byID == nil {
			byID = make(map[string]store.ModelPrice, len(catalog.Entries))
			for _, entry := range catalog.Entries {
				if entry.Price.Source == SyncSourceModelsDev {
					byID[entry.Price.SourceModelID] = entry.Price
				}
			}
		}
		delete(selection.MatchReasons, id)
		targetID := strings.TrimSpace(previous.SourceModelID)
		if candidate, ok := byID[targetID]; ok && strings.EqualFold(strings.TrimSpace(candidate.Source), strings.TrimSpace(previous.Source)) {
			candidate.AssociationMode = model.ModelPriceAssociationPinned
			selection.Prices[id], selection.Matched[id] = candidate, candidate
		} else {
			delete(selection.Prices, id)
			delete(selection.Matched, id)
			preserved = append(preserved, id)
		}
	}
	return preserved
}

func (s *Service) UpdateAssociation(ctx context.Context, req UpdateAssociationRequest) (map[string]store.ModelPrice, error) {
	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		return nil, errors.New("model is required")
	}
	if req.Expected == nil {
		return nil, errors.New("expected row snapshot is required")
	}
	if err := model.ValidateModelPrice(modelID, req.Price); err != nil {
		return nil, err
	}
	nextPrice := req.Price
	nextPrice.Source = model.CanonicalizeModelPriceSource(nextPrice.Source)
	nextPrice.SourceModelID = strings.TrimSpace(nextPrice.SourceModelID)
	nextPrice.AssociationMode = model.NormalizeModelPriceAssociationMode(nextPrice.Source, nextPrice.SourceModelID, nextPrice.AssociationMode)

	if nextPrice.AssociationMode == model.ModelPriceAssociationPinned {
		fetched, err := s.fetchModelsDevCatalog(ctx)
		if err != nil {
			return nil, err
		}
		liveEntry, ok := fetched.Prices[nextPrice.SourceModelID]
		if !ok || model.ModelPriceCatalogSnapshotDigest(liveEntry) != model.ModelPriceCatalogSnapshotDigest(nextPrice) {
			return nil, ErrCandidateStale
		}
		liveEntry.AssociationMode = model.ModelPriceAssociationPinned
		nextPrice = liveEntry
	}
	if err := s.store.UpdateModelPriceAssociation(ctx, modelID, nextPrice, req.Expected); err != nil {
		return nil, err
	}
	s.notifyPricesChanged()
	return s.store.LoadModelPrices(ctx)
}

func uniqueSortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}
