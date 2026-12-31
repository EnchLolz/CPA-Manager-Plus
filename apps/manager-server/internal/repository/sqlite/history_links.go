package sqlite

// The candidate row contains only graph locators, a reference to the binding
// (never a copy of its filename or account), bounded evidence and counters.
const createHistoryCandidates = `create table if not exists upgrade_credential_autolink_candidates (
	id text not null primary key,
	pair_key text not null unique,
	provider text not null,
	scope_provider text not null,
	file_key text not null,
	old_auth_index text not null,
	new_auth_index text not null,
	binding_id integer not null,
	binding_first_ms integer not null,
	account_mask text not null,
	state text not null check (state in ('auto_eligible', 'needs_review', 'blocked', 'deferred', 'already_linked', 'revoked')),
	reason text not null,
	old_calls integer not null,
	new_calls integer not null,
	old_tokens integer not null,
	new_tokens integer not null,
	old_first_ms integer not null,
	old_last_ms integer not null,
	new_first_ms integer not null,
	new_last_ms integer not null,
	evidence text not null,
	revision integer not null unique check (revision between 1 and 9007199254740991)
)`

const createHistoryCandidateScopeIndex = `create index if not exists idx_credential_autolink_candidate_scope
	on upgrade_credential_autolink_candidates(scope_provider, file_key)`

// This lane cannot change what is eligible for runtime rebind. Non-active
// rows are retained so revocation and supersession survive retries.
const createHistoryLinks = `create table if not exists upgrade_credential_history_links (
	candidate_id text not null primary key references upgrade_credential_autolink_candidates(id),
	provenance_kind text not null check (provenance_kind in ('history_auto', 'history_manual')),
	status text not null check (status in ('active', 'revoked', 'inactive')),
	created_at_ms integer not null,
	updated_at_ms integer not null
)`

const createHistoryActiveLinksIndex = `create index if not exists idx_credential_history_links_active
	on upgrade_credential_history_links(candidate_id) where status = 'active'`
