//go:build integration

package integration

import (
	"reflect"
	"testing"
)

// domainTableSpecs фиксирует ожидаемое устройство таблиц раздела 1.
var domainTableSpecs = map[string]tableSpec{
	"spaces": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "state", Type: "text", NotNull: true},
			{Name: "owner_membership_id", Type: "uuid", NotNull: false},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "deletion_started_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "purge_not_before", Type: "timestamp with time zone", NotNull: false},
			{Name: "purge_effective_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "purge_started_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "purged_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "author_alias_seq", Type: "integer", NotNull: true},
		},
		Constraints: []string{
			"spaces_author_alias_seq_check",
			"spaces_owner_membership_fk",
			"spaces_pkey",
			"spaces_purge_effective_check",
			"spaces_purge_not_before_check",
			"spaces_purge_started_state_check",
			"spaces_purge_timeline_check",
			"spaces_purged_at_check",
			"spaces_purging_started_check",
			"spaces_state_check",
		},
		Indexes:  []string{"spaces_one_active_key", "spaces_pkey"},
		FKDelete: map[string]string{"spaces_owner_membership_fk": "a"},
	},
	"accounts": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "login", Type: "text", NotNull: true},
			{Name: "display_name", Type: "text", NotNull: true},
			{Name: "password_hash", Type: "bytea", NotNull: true},
			{Name: "password_changed_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "state", Type: "text", NotNull: true},
			{Name: "purge_due_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
		},
		Constraints: []string{
			"accounts_login_check",
			"accounts_login_key",
			"accounts_password_hash_check",
			"accounts_pkey",
			"accounts_purge_due_at_after_created_check",
			"accounts_purge_due_at_check",
			"accounts_state_check",
		},
		Indexes:  []string{"accounts_login_key", "accounts_pkey"},
		FKDelete: map[string]string{},
	},
	"memberships": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "space_id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "slot", Type: "smallint", NotNull: true},
			{Name: "state", Type: "text", NotNull: true},
			{Name: "author_alias", Type: "text", NotNull: true},
			{Name: "joined_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "ended_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "purge_due_at", Type: "timestamp with time zone", NotNull: false},
		},
		Constraints: []string{
			"memberships_account_id_fkey",
			"memberships_author_alias_check",
			"memberships_ended_at_check",
			"memberships_id_space_id_key",
			"memberships_pkey",
			"memberships_purge_due_at_check",
			"memberships_purge_due_timeline_check",
			"memberships_slot_check",
			"memberships_space_id_fkey",
			"memberships_state_check",
		},
		Indexes: []string{
			"memberships_account_active_key",
			"memberships_account_id_idx",
			"memberships_id_space_id_key",
			"memberships_pkey",
			"memberships_space_id_idx",
			"memberships_space_slot_active_key",
		},
		FKDelete: map[string]string{
			"memberships_account_id_fkey": "a",
			"memberships_space_id_fkey":   "a",
		},
	},
	"sessions": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "token_hash", Type: "bytea", NotNull: true},
			{Name: "csrf_token_hash", Type: "bytea", NotNull: true},
			{Name: "scope", Type: "text", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "last_seen_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "absolute_expires_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "revoked_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "revoked_reason", Type: "text", NotNull: false},
			{Name: "csrf_scheme", Type: "text", NotNull: true},
		},
		Constraints: []string{
			"sessions_account_id_fkey",
			"sessions_activity_check",
			"sessions_csrf_scheme_check",
			"sessions_csrf_token_hash_check",
			"sessions_expiry_check",
			"sessions_last_seen_check",
			"sessions_pkey",
			"sessions_revoked_check",
			"sessions_scope_check",
			"sessions_token_hash_check",
			"sessions_token_hash_key",
		},
		Indexes: []string{
			"sessions_absolute_expires_at_idx",
			"sessions_account_id_idx",
			"sessions_pkey",
			"sessions_token_hash_key",
		},
		FKDelete: map[string]string{"sessions_account_id_fkey": "c"},
	},
	"recovery_codes": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "code_hash", Type: "bytea", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "used_at", Type: "timestamp with time zone", NotNull: false},
		},
		Constraints: []string{
			"recovery_codes_account_id_fkey",
			"recovery_codes_code_hash_check",
			"recovery_codes_code_hash_key",
			"recovery_codes_pkey",
			"recovery_codes_used_at_check",
		},
		Indexes: []string{
			"recovery_codes_account_id_idx",
			"recovery_codes_code_hash_key",
			"recovery_codes_pkey",
		},
		FKDelete: map[string]string{"recovery_codes_account_id_fkey": "c"},
	},
	"recovery_grants": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "token_hash", Type: "bytea", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "expires_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "used_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "state", Type: "text", NotNull: true},
		},
		Constraints: []string{
			"recovery_grants_account_id_fkey",
			"recovery_grants_expiry_check",
			"recovery_grants_pkey",
			"recovery_grants_state_check",
			"recovery_grants_token_hash_check",
			"recovery_grants_token_hash_key",
			"recovery_grants_used_at_check",
			"recovery_grants_used_state_check",
		},
		Indexes: []string{
			"recovery_grants_account_id_idx",
			"recovery_grants_pkey",
			"recovery_grants_token_hash_key",
		},
		FKDelete: map[string]string{"recovery_grants_account_id_fkey": "c"},
	},
	"invitations": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "space_id", Type: "uuid", NotNull: true},
			{Name: "token_hash", Type: "bytea", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "expires_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "used_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "revoked_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "state", Type: "text", NotNull: true},
		},
		Constraints: []string{
			"invitations_expiry_check",
			"invitations_pkey",
			"invitations_space_id_fkey",
			"invitations_state_check",
			"invitations_state_timestamps_check",
			"invitations_token_hash_check",
			"invitations_token_hash_key",
		},
		Indexes: []string{
			"invitations_pkey",
			"invitations_space_active_key",
			"invitations_space_id_idx",
			"invitations_token_hash_key",
		},
		FKDelete: map[string]string{"invitations_space_id_fkey": "c"},
	},
	"notifications": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "space_id", Type: "uuid", NotNull: false},
			{Name: "kind", Type: "text", NotNull: true},
			{Name: "payload", Type: "jsonb", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
		},
		Constraints: []string{
			"notifications_account_id_fkey",
			"notifications_kind_check",
			"notifications_payload_object_check",
			"notifications_pkey",
			"notifications_space_id_fkey",
		},
		Indexes: []string{
			"notifications_account_created_idx",
			"notifications_pkey",
		},
		FKDelete: map[string]string{
			"notifications_account_id_fkey": "c",
			"notifications_space_id_fkey":   "n",
		},
	},
	"ownership_transfers": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "space_id", Type: "uuid", NotNull: true},
			{Name: "from_membership_id", Type: "uuid", NotNull: true},
			{Name: "to_membership_id", Type: "uuid", NotNull: true},
			{Name: "initiated_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "expires_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "confirmed_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "state", Type: "text", NotNull: true},
		},
		Constraints: []string{
			"ownership_transfers_confirmed_check",
			"ownership_transfers_confirmed_timeline_check",
			"ownership_transfers_expiry_check",
			"ownership_transfers_from_membership_fk",
			"ownership_transfers_members_check",
			"ownership_transfers_pkey",
			"ownership_transfers_space_id_fkey",
			"ownership_transfers_state_check",
			"ownership_transfers_to_membership_fk",
		},
		Indexes: []string{
			"ownership_transfers_pkey",
			"ownership_transfers_space_id_idx",
			"ownership_transfers_space_pending_key",
		},
		FKDelete: map[string]string{
			"ownership_transfers_space_id_fkey":      "c",
			"ownership_transfers_from_membership_fk": "c",
			"ownership_transfers_to_membership_fk":   "c",
		},
	},
	"export_artifacts": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "account_id", Type: "uuid", NotNull: true},
			{Name: "token_hash", Type: "bytea", NotNull: true},
			{Name: "object_key", Type: "text", NotNull: true},
			{Name: "created_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "expires_at", Type: "timestamp with time zone", NotNull: true},
			{Name: "downloaded_at", Type: "timestamp with time zone", NotNull: false},
			{Name: "state", Type: "text", NotNull: true},
		},
		Constraints: []string{
			"export_artifacts_account_id_fkey",
			"export_artifacts_downloaded_check",
			"export_artifacts_expiry_check",
			"export_artifacts_object_key_check",
			"export_artifacts_object_key_key",
			"export_artifacts_pkey",
			"export_artifacts_state_check",
			"export_artifacts_token_hash_check",
			"export_artifacts_token_hash_key",
		},
		Indexes: []string{
			"export_artifacts_account_id_idx",
			"export_artifacts_expires_at_idx",
			"export_artifacts_object_key_key",
			"export_artifacts_pkey",
			"export_artifacts_token_hash_key",
		},
		FKDelete: map[string]string{"export_artifacts_account_id_fkey": "c"},
	},
	"purge_objects": {
		Columns: []columnSpec{
			{Name: "space_id", Type: "uuid", NotNull: true},
			{Name: "object_key", Type: "text", NotNull: true},
			{Name: "deleted_at", Type: "timestamp with time zone", NotNull: false},
		},
		Constraints: []string{
			"purge_objects_object_key_check",
			"purge_objects_pkey",
			"purge_objects_space_id_fkey",
		},
		Indexes:  []string{"purge_objects_pkey"},
		FKDelete: map[string]string{"purge_objects_space_id_fkey": "c"},
	},
	"audit_events": {
		Columns: []columnSpec{
			{Name: "id", Type: "uuid", NotNull: true},
			{Name: "at", Type: "timestamp with time zone", NotNull: true},
			{Name: "event", Type: "text", NotNull: true},
			{Name: "space_id", Type: "uuid", NotNull: false},
			{Name: "actor_membership_id", Type: "uuid", NotNull: false},
			{Name: "outcome", Type: "text", NotNull: true},
			{Name: "metadata", Type: "jsonb", NotNull: false},
		},
		Constraints: []string{
			"audit_events_actor_membership_id_fkey",
			"audit_events_event_check",
			"audit_events_metadata_check",
			"audit_events_outcome_check",
			"audit_events_pkey",
			"audit_events_space_id_fkey",
		},
		Indexes: []string{
			"audit_events_actor_membership_id_idx",
			"audit_events_at_idx",
			"audit_events_pkey",
			"audit_events_space_id_idx",
		},
		FKDelete: map[string]string{
			"audit_events_actor_membership_id_fkey": "n",
			"audit_events_space_id_fkey":            "c",
		},
	},
}

// partialIndexPredicates — обязательные частичные уникальные индексы из design.
var partialIndexPredicates = map[string]map[string]string{
	"spaces": {
		"spaces_one_active_key": "(state <> 'purged'::text)",
	},
	"memberships": {
		"memberships_space_slot_active_key": "(state = 'active'::text)",
		"memberships_account_active_key":    "(state = 'active'::text)",
	},
	"invitations": {
		"invitations_space_active_key": "(state = 'active'::text)",
	},
	"ownership_transfers": {
		"ownership_transfers_space_pending_key": "(state = 'pending'::text)",
	},
}

// TestDomainSchemaCatalog проверяет фактическое устройство схемы через
// pg_catalog: столбцы, типы, NOT NULL, ограничения, внешние ключи, действия
// ON DELETE и частичные индексы.
func TestDomainSchemaCatalog(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	tables := schemaTables(t, ctx, schema.conn, schema.name)
	if !reflect.DeepEqual(tables, expectedDomainTables) {
		t.Fatalf("состав таблиц %v, ожидался %v", tables, expectedDomainTables)
	}

	for table, spec := range domainTableSpecs {
		table := table
		spec := spec
		t.Run(table, func(t *testing.T) {
			assertTableColumns(t, ctx, schema.conn, schema.name, table, spec.Columns)
			assertConstraints(t, ctx, schema.conn, schema.name, table, spec.Constraints)
			assertForeignKeys(t, ctx, schema.conn, schema.name, table, spec.FKDelete)
			assertTableIndexes(t, ctx, schema.conn, schema.name, table, spec.Indexes, partialIndexPredicates[table])
		})
	}

	var volatility string
	if err := schema.conn.QueryRow(ctx, `
		SELECT p.provolatile::text
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = $1 AND p.proname = 'fs_audit_metadata_is_safe'`, schema.name,
	).Scan(&volatility); err != nil {
		t.Fatalf("функция проверки metadata аудита отсутствует: %v", err)
	}
	if volatility != "i" {
		t.Fatalf("функция проверки metadata аудита имеет volatility %q, ожидалась immutable", volatility)
	}
}

// TestOwnerMembershipForeignKeyColumns проверяет, что единственный владелец
// реализован составным внешним ключом по (owner_membership_id, id), а не только
// прикладной проверкой.
func TestOwnerMembershipForeignKeyColumns(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	var definition string
	err := schema.conn.QueryRow(ctx, `
		SELECT pg_get_constraintdef(con.oid)
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = $1 AND con.conname = 'spaces_owner_membership_fk'`, schema.name,
	).Scan(&definition)
	if err != nil {
		t.Fatalf("составной внешний ключ владельца отсутствует: %v", err)
	}

	var columnCount int
	if err := schema.conn.QueryRow(ctx, `
		SELECT cardinality(con.conkey)
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = $1 AND con.conname = 'spaces_owner_membership_fk'`, schema.name,
	).Scan(&columnCount); err != nil {
		t.Fatalf("не удалось прочитать состав внешнего ключа владельца: %v", err)
	}
	if columnCount != 2 {
		t.Fatalf("внешний ключ владельца содержит %d столбцов, ожидалось 2: %s", columnCount, definition)
	}
}
