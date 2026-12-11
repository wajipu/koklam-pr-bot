package main

import (
	"testing"
)

func TestClassifyMigrationSQL(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		wantHigh bool
	}{
		{
			name: "low_risk_create_table_and_add_column",
			sql: `
				BEGIN;
				SET LOCAL lock_timeout = '5s';
				SET ROLE koklam_owner;
				CREATE TABLE IF NOT EXISTS store.demo (id bigint primary key);
				ALTER TABLE store.demo ADD COLUMN IF NOT EXISTS code varchar(32);
				DROP INDEX IF EXISTS store.uk_old_idx;
				CREATE UNIQUE INDEX IF NOT EXISTS uk_new_idx ON store.demo(code);
				INSERT INTO platform.sys_menu (menu_id, menu_name) VALUES (9999, 'Demo') ON CONFLICT DO NOTHING;
				COMMIT;
			`,
			wantHigh: false,
		},
		{
			name: "comment_mentioning_drop_table_is_ignored",
			sql: `
				-- Note: do not DROP TABLE here, only add column
				/* old note: DELETE FROM store.orders */
				ALTER TABLE store.demo ADD COLUMN IF NOT EXISTS note text;
			`,
			wantHigh: false,
		},
		{
			name: "high_risk_drop_table",
			sql: `
				BEGIN;
				DROP TABLE IF EXISTS store.legacy_watchdog;
				COMMIT;
			`,
			wantHigh: true,
		},
		{
			name: "high_risk_delete_from",
			sql: `
				BEGIN;
				DELETE FROM tenant.sys_role_menu WHERE menu_id = 1090;
				COMMIT;
			`,
			wantHigh: true,
		},
		{
			name: "high_risk_alter_column_type",
			sql: `
				ALTER TABLE store.demo ALTER COLUMN code TYPE varchar(128);
			`,
			wantHigh: true,
		},
		{
			name: "high_risk_two_step_retire_comment",
			sql: `
				-- 两步退役（第二步：先发代码再清理）
				ALTER TABLE store.demo ADD COLUMN IF NOT EXISTS flag int;
			`,
			wantHigh: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotHigh, reasons, _ := classifyMigrationSQL("test.sql", tc.sql)
			if gotHigh != tc.wantHigh {
				t.Fatalf("classifyMigrationSQL(%s) = %v (reasons=%v), want %v", tc.name, gotHigh, reasons, tc.wantHigh)
			}
		})
	}
}
