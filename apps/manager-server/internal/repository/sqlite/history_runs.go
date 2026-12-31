package sqlite

// The scan retains one row ID per distinct destination evidence shape; use
// those primary-key lookups rather than copying raw identities into the watch
// or scanning raw usage on each live append. Keep these values aligned with
// historyEventColumns (in particular, ignore non-identity raw JSON changes).
func historyUsageShapeSQL(row string) string {
	return `(trim(coalesce(` + row + `.account_snapshot,'')),
		trim(coalesce(` + row + `.auth_account_id_snapshot,'')),
		trim(coalesce(` + row + `.auth_project_id_snapshot,'')),
		case when json_type(case when json_valid(` + row + `.raw_json) then ` + row + `.raw_json else '{}' end,'$.auth_id') in ('text','integer','real')
			then trim(cast(json_extract(` + row + `.raw_json,'$.auth_id') as text)) else '' end,
		trim(coalesce(` + row + `.raw_json,''),char(9,10,13,32)) <> '' and not json_valid(` + row + `.raw_json),
		lower(trim(coalesce(` + row + `.auth_type,''))))`
}

const historyUsageProvider = `coalesce(nullif(trim(new.auth_provider_snapshot),''),new.provider,'')`
const historyUsageProviderASCII = `lower(replace(trim(` + historyUsageProvider + `,char(9,10,11,12,13,32)), '_', '-'))`

var historyUsageInsert = `create trigger if not exists cred_history_usage_insert
	after insert on usage_events when new.auth_file_snapshot is not null and new.auth_file_snapshot <> '' begin
		-- While a file is being scanned, remember only its latest append.
		-- Completed (non-pending) jobs are not dirtied on ordinary requests.
		update upgrade_credential_autolink_runs set last_append_id=max(last_append_id,new.id)
		where file=new.auth_file_snapshot collate binary and pending=1;
		update upgrade_credential_autolink_runs set pending = 1, waiting_index = '', usage_revision = usage_revision + 1
		where file = new.auth_file_snapshot collate binary and case
			when new.id <= coalesce((select seq from sqlite_sequence where name='usage_events'),0)
				or new.id < (select max(id) from usage_events) then 1
			when waiting_index <> '' and lower(trim(new.auth_index)) = waiting_index then 1
			-- Newly imported old rows can create their first pair, including
			-- files for which the previous scan emitted no candidate at all.
			when new.timestamp_ms < (select created_at_ms from upgrade_operations where id=1) then 1
			else exists (
				select 1 from gateway_credential_source_bindings b
				join upgrade_credential_autolink_candidates c on c.binding_id=b.binding_id
				where b.physical_name=new.auth_file_snapshot collate binary and b.retired_at_ms is null
				and c.state in ('auto_eligible','needs_review')
				-- Mirror scan normalization for ASCII; conservatively watch
				-- non-ASCII inputs (Go also trims Unicode whitespace).
				and (c.provider=case ` + historyUsageProviderASCII + ` when 'x-ai' then 'xai' when 'grok' then 'xai' else ` + historyUsageProviderASCII + ` end
					or length(cast(` + historyUsageProvider + ` as blob))<>length(` + historyUsageProvider + `))
				and json_extract(c.evidence,'$.Version')=1
				and json_extract(c.evidence,'$.UsageRevision')=upgrade_credential_autolink_runs.usage_revision
				and json_extract(c.evidence,'$.BindingRevision')=upgrade_credential_autolink_runs.binding_revision
				and (lower(trim(coalesce(new.auth_index,'')))<>c.new_auth_index or new.timestamp_ms<c.new_first_ms
					or not exists (
						select 1 from json_each(c.evidence,'$.NewShapeIDs') s join usage_events rep on rep.id=s.value
						where ` + historyUsageShapeSQL("new") + ` = ` + historyUsageShapeSQL("rep") + `
					))
			) end;
	end;`

// Install after usage_events and the gateway credential binding table. The
// empty-file row holds the global discovery cursor and operator request epoch;
// other rows hold independent, restartable physical-file jobs.
// The full migration otherwise creates the candidate table after this batch.
var createHistoryRuns = createHistoryCandidates + `;
create table if not exists upgrade_credential_autolink_runs (
	file text primary key collate binary,
	epoch integer not null default 0,
	binding_cursor integer not null default 0,
	last_file text not null default '',
	binding_revision integer not null default 0,
	usage_revision integer not null default 0,
	pending integer not null default 1,
	last_append_id integer not null default 0,
	waiting_index text not null default '',
	checkpoint text not null default ''
);
create index if not exists idx_cred_history_pending
	on upgrade_credential_autolink_runs(file) where pending = 1;
create index if not exists idx_cred_history_waiting
	on upgrade_credential_autolink_runs(file) where waiting_index <> '';
create index if not exists idx_cred_history_candidate_binding
	on upgrade_credential_autolink_candidates(binding_id) where state in ('auto_eligible','needs_review');
create index if not exists idx_cred_history_active_file
	on gateway_credential_source_bindings(physical_name, binding_id) where retired_at_ms is null;
create index if not exists idx_cred_history_lineage_old
	on upgrade_credential_lineage_links(old_file_name);
create index if not exists idx_cred_history_lineage_new
	on upgrade_credential_lineage_links(new_file_name);
create trigger if not exists cred_history_binding_insert
	after insert on gateway_credential_source_bindings
	when new.retired_at_ms is null and new.physical_name <> '' and exists (
		select 1 from upgrade_operations where id=1 and source_kind='upgraded-legacy' and stage='complete') begin
		insert into upgrade_credential_autolink_runs(file, binding_revision) values(new.physical_name, 1)
		on conflict(file) do update set binding_revision = binding_revision + 1, pending = 1, waiting_index = '';
	end;
create trigger if not exists cred_history_binding_update
	after update on gateway_credential_source_bindings
	when (old.retired_at_ms is null or new.retired_at_ms is null) and (
		old.binding_id is not new.binding_id or
		old.credential_id is not new.credential_id or old.runtime_identity is not new.runtime_identity or
		old.provider is not new.provider or old.physical_name is not new.physical_name or
		old.source_auth_id is not new.source_auth_id or old.auth_index is not new.auth_index or
		old.account_snapshot is not new.account_snapshot or old.account_id_snapshot is not new.account_id_snapshot or
		old.first_seen_at_ms is not new.first_seen_at_ms or old.retired_at_ms is not new.retired_at_ms
	) and exists (select 1 from upgrade_operations where id=1 and source_kind='upgraded-legacy' and stage='complete') begin
		insert into upgrade_credential_autolink_runs(file, binding_revision) select old.physical_name, 1
		where old.retired_at_ms is null and old.physical_name <> ''
		on conflict(file) do update set binding_revision = binding_revision + 1, pending = 1, waiting_index = '';
		insert into upgrade_credential_autolink_runs(file, binding_revision) select new.physical_name, 1
		where new.retired_at_ms is null and new.physical_name <> '' and
			(old.physical_name <> new.physical_name or old.retired_at_ms is not null)
		on conflict(file) do update set binding_revision = binding_revision + 1, pending = 1, waiting_index = '';
	end;
create trigger if not exists cred_history_binding_delete
	after delete on gateway_credential_source_bindings
	when old.retired_at_ms is null and old.physical_name <> '' and exists (
		select 1 from upgrade_operations where id=1 and source_kind='upgraded-legacy' and stage='complete') begin
		insert into upgrade_credential_autolink_runs(file, binding_revision) values(old.physical_name, 1)
		on conflict(file) do update set binding_revision = binding_revision + 1, pending = 1, waiting_index = '';
	end;
` + historyUsageInsert + `
create trigger if not exists cred_history_usage_update
	after update on usage_events
	when (coalesce(old.auth_file_snapshot,'') <> '' or coalesce(new.auth_file_snapshot,'') <> '') and (
		old.id is not new.id or old.timestamp_ms is not new.timestamp_ms or old.provider is not new.provider or
		old.auth_provider_snapshot is not new.auth_provider_snapshot or old.auth_file_snapshot is not new.auth_file_snapshot or
		old.auth_index is not new.auth_index or old.account_snapshot is not new.account_snapshot or
		old.auth_account_id_snapshot is not new.auth_account_id_snapshot or old.auth_project_id_snapshot is not new.auth_project_id_snapshot or
		old.total_tokens is not new.total_tokens or old.raw_json is not new.raw_json or old.auth_type is not new.auth_type
	) begin
		update upgrade_credential_autolink_runs set pending=1, waiting_index='', usage_revision=usage_revision+1
		where file <> '' and file collate binary in (old.auth_file_snapshot, new.auth_file_snapshot);
	end;
create trigger if not exists cred_history_usage_delete
	after delete on usage_events when old.auth_file_snapshot is not null and old.auth_file_snapshot <> '' begin
		update upgrade_credential_autolink_runs set pending=1, waiting_index='', usage_revision=usage_revision+1
		where file = old.auth_file_snapshot collate binary;
	end;`
