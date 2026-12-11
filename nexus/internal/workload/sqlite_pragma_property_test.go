package workload

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkloadSQLiteConnectionPragmasProperty(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		query       string
		foreignKeys int
	}{
		{name: "plain_file"},
		{name: "preexisting_query", query: "?_pragma=foreign_keys(1)", foreignKeys: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mgr, err := NewManager(filepath.Join(t.TempDir(), "workload pragmas.db")+tc.query, nil, nil)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			t.Cleanup(func() {
				if err := mgr.Close(); err != nil {
					t.Errorf("close workload manager: %v", err)
				}
			})

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			const connectionCount = 4
			mgr.db.SetMaxOpenConns(connectionCount)
			connections := make([]*sql.Conn, 0, connectionCount)
			t.Cleanup(func() {
				for i, conn := range connections {
					if err := conn.Close(); err != nil {
						t.Errorf("close connection %d: %v", i, err)
					}
				}
			})
			// Hold every connection until cleanup so these checks cannot reuse a
			// single connection configured only during manager initialization.
			for i := 0; i < connectionCount; i++ {
				conn, err := mgr.db.Conn(ctx)
				if err != nil {
					t.Fatalf("open connection %d: %v", i, err)
				}
				connections = append(connections, conn)
			}

			for i, conn := range connections {
				var busyTimeout int
				if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
					t.Fatalf("connection %d busy_timeout: %v", i, err)
				}
				if busyTimeout != 5000 {
					t.Errorf("connection %d busy_timeout = %d, want 5000", i, busyTimeout)
				}

				var journalMode string
				if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
					t.Fatalf("connection %d journal_mode: %v", i, err)
				}
				if journalMode != "wal" {
					t.Errorf("connection %d journal_mode = %q, want wal", i, journalMode)
				}

				var foreignKeys int
				if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
					t.Fatalf("connection %d foreign_keys: %v", i, err)
				}
				if foreignKeys != tc.foreignKeys {
					t.Errorf("connection %d foreign_keys = %d, want %d (query %q)", i, foreignKeys, tc.foreignKeys, tc.query)
				}
			}
		})
	}
}
