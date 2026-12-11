package mount

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"strings"
	"time"
)

// DBProxyBackend exposes database tables as virtual files.
// Each table becomes a directory; rows become CSV/JSON files.
// Query results appear as virtual files too.
//
// This lets you "mount a database" as a filesystem — browse tables,
// export rows, run queries — all through standard file operations.
type DBProxyBackend struct {
	db     *sql.DB
	dbType string
	tables []string
}

// NewDBProxyBackend creates a DB proxy backend for a database connection.
// dbType: "postgres", "mysql", "sqlite3"
func NewDBProxyBackend(db *sql.DB, dbType string) *DBProxyBackend {
	return &DBProxyBackend{
		db:     db,
		dbType: dbType,
		tables: []string{"_tables", "_query", "_schemas"},
	}
}

func (b *DBProxyBackend) discoverTables() ([]string, error) {
	var query string
	switch b.dbType {
	case "sqlite3", "sqlite":
		query = "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name"
	case "postgres", "mysql":
		query = "SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' ORDER BY table_name"
	default:
		query = "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name"
	}

	rows, err := b.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tables, nil
}

func (b *DBProxyBackend) OpenRead(vpath string) (io.ReadCloser, error) {
	vpath = strings.TrimPrefix(vpath, "/")
	parts := strings.SplitN(vpath, "/", 2)
	resource := parts[0]

	switch resource {
	case "_tables":
		// Return list of tables as JSON
		tables, err := b.discoverTables()
		if err != nil {
			return nil, err
		}
		data, _ := json.MarshalIndent(tables, "", "  ")
		return io.NopCloser(strings.NewReader(string(data))), nil

	case "_schemas":
		// Return schema information
		return b.readSchema(parts)

	case "_query":
		// Execute a SQL query (query is in the filename or path)
		return b.readQuery(vpath)

	default:
		// It's a table name — read table contents
		return b.readTable(vpath)
	}
}

func (b *DBProxyBackend) readTable(vpath string) (io.ReadCloser, error) {
	vpath = strings.TrimPrefix(vpath, "/")
	parts := strings.SplitN(vpath, "/", 2)
	tableName := parts[0]
	format := "json"
	if len(parts) > 1 {
		switch parts[1] {
		case "csv", "json":
			format = parts[1]
		default:
			// Could be a specific query condition
		}
	}

	rows, err := b.db.Query(fmt.Sprintf("SELECT * FROM %s LIMIT 1000", quoteTable(tableName, b.dbType)))
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", tableName, err)
	}

	switch format {
	case "csv":
		return b.rowsToCSV(rows)
	default:
		return b.rowsToJSON(rows)
	}
}

func (b *DBProxyBackend) readSchema(parts []string) (io.ReadCloser, error) {
	if len(parts) < 2 || parts[1] == "" {
		// Return list of tables with their schemas
		tables, err := b.discoverTables()
		if err != nil {
			return nil, err
		}
		schemas := make(map[string][]columnInfo)
		for _, t := range tables {
			cols, _ := b.getColumns(t)
			schemas[t] = cols
		}
		data, _ := json.MarshalIndent(schemas, "", "  ")
		return io.NopCloser(strings.NewReader(string(data))), nil
	}

	// Schema for a specific table
	tableName := strings.TrimSuffix(parts[1], ".json")
	cols, err := b.getColumns(tableName)
	if err != nil {
		return nil, err
	}
	data, _ := json.MarshalIndent(cols, "", "  ")
	return io.NopCloser(strings.NewReader(string(data))), nil
}

func (b *DBProxyBackend) readQuery(vpath string) (io.ReadCloser, error) {
	// Support: /_query/<base64-encoded-sql>.json or /_query/<sql>.json
	// For simplicity: query is in the filename
	filename := strings.TrimPrefix(vpath, "/_query/")
	if filename == "" || filename == vpath {
		return nil, os.ErrNotExist
	}

	// Remove format extension
	filename = strings.TrimSuffix(filename, ".json")
	filename = strings.TrimSuffix(filename, ".csv")

	// URL-decode-ish: replace + with space
	query := strings.ReplaceAll(filename, "+", " ")
	if query == "" {
		return nil, os.ErrNotExist
	}

	rows, err := b.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("query error: %w", err)
	}

	if strings.HasSuffix(vpath, ".csv") {
		return b.rowsToCSV(rows)
	}
	return b.rowsToJSON(rows)
}

type columnInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func (b *DBProxyBackend) getColumns(tableName string) ([]columnInfo, error) {
	var query string
	switch b.dbType {
	case "sqlite3", "sqlite":
		query = fmt.Sprintf("PRAGMA table_info(%s)", quoteTable(tableName, b.dbType))
	case "postgres":
		query = fmt.Sprintf(`SELECT column_name, data_type FROM information_schema.columns WHERE table_name = '%s'`, tableName)
	case "mysql":
		query = fmt.Sprintf(`SHOW COLUMNS FROM %s`, quoteTable(tableName, b.dbType))
	default:
		query = fmt.Sprintf("PRAGMA table_info(%s)", quoteTable(tableName, b.dbType))
	}

	rows, err := b.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cols []columnInfo
	// PRAGMA returns: cid, name, type, notnull, dflt_value, pk
	// information_schema returns: column_name, data_type
	// SHOW COLUMNS returns: Field, Type, Null, Key, Default, Extra

	colNames, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	isPragma := len(colNames) >= 2 && colNames[0] == "cid"

	for rows.Next() {
		if isPragma {
			var cid, notnull, pk int
			var name, colType string
			var dflt interface{}
			if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
				return nil, err
			}
			cols = append(cols, columnInfo{Name: name, Type: colType})
		} else {
			var name, colType string
			if err := rows.Scan(&name, &colType); err != nil {
				return nil, err
			}
			cols = append(cols, columnInfo{Name: name, Type: colType})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

func (b *DBProxyBackend) rowsToJSON(rows *sql.Rows) (io.ReadCloser, error) {
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	var results []map[string]interface{}
	for rows.Next() {
		values := make([]interface{}, len(columns))
		ptrs := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			continue
		}

		row := make(map[string]interface{})
		for i, col := range columns {
			val := values[i]
			// Convert byte slices to strings for JSON
			if b, ok := val.([]byte); ok {
				val = string(b)
			}
			row[col] = val
		}
		results = append(results, row)
	}

	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader(string(data))), nil
}

func (b *DBProxyBackend) rowsToCSV(rows *sql.Rows) (io.ReadCloser, error) {
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	var buf strings.Builder
	writer := csv.NewWriter(&buf)
	if err := writer.Write(columns); err != nil {
		return nil, err
	}

	for rows.Next() {
		values := make([]interface{}, len(columns))
		ptrs := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		record := make([]string, len(columns))
		for i, val := range values {
			if val == nil {
				record[i] = ""
			} else if b, ok := val.([]byte); ok {
				record[i] = string(b)
			} else {
				record[i] = fmt.Sprintf("%v", val)
			}
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}

	return io.NopCloser(strings.NewReader(buf.String())), nil
}

func (b *DBProxyBackend) OpenWrite(vpath string) (io.WriteCloser, error) {
	// Writing to DB tables via file operations — execute INSERT from CSV/JSON
	parts := strings.SplitN(strings.TrimPrefix(vpath, "/"), "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		return nil, fmt.Errorf("invalid path for db write")
	}
	tableName := parts[0]
	format := "csv"
	if len(parts) == 2 {
		f := strings.ToLower(parts[1])
		if strings.HasSuffix(f, ".json") {
			format = "json"
		} else if strings.HasSuffix(f, ".csv") {
			format = "csv"
		}
	}

	pr, pw := io.Pipe()
	go b.dbWriteWorker(tableName, format, pr)
	return pw, nil
}

func (b *DBProxyBackend) dbWriteWorker(tableName, format string, r io.Reader) {
	data, err := io.ReadAll(r)
	if err != nil {
		slog.Error("DBProxy write read failed", "err", err)
		return
	}

	if len(data) == 0 {
		return
	}

	// Detect columns from table schema
	discovered, err := b.discoverTables()
	if err != nil {
		slog.Error("DBProxy write failed", "err", err)
		return
	}
	tableFound := false
	for _, t := range discovered {
		if t == tableName {
			tableFound = true
			break
		}
	}
	if !tableFound {
		slog.Error("DBProxy write failed: table not found", "table", tableName)
		return
	}

	// Get column names from table
	var colQuery string
	switch b.dbType {
	case "sqlite3", "sqlite":
		colQuery = fmt.Sprintf("PRAGMA table_info(%s)", tableName)
	default:
		colQuery = fmt.Sprintf("SELECT column_name FROM information_schema.columns WHERE table_name='%s' ORDER BY ordinal_position", tableName)
	}
	colRows, err := b.db.Query(colQuery)
	if err != nil {
		slog.Error("DBProxy write column query failed", "err", err)
		return
	}
	defer colRows.Close()

	var columns []string
	for colRows.Next() {
		if b.dbType == "sqlite3" || b.dbType == "sqlite" {
			var cid int
			var name, colType string
			var notnull, pk int
			var defVal *string
			if err := colRows.Scan(&cid, &name, &colType, &notnull, &defVal, &pk); err == nil {
				columns = append(columns, name)
			}
		} else {
			var name string
			if err := colRows.Scan(&name); err == nil {
				columns = append(columns, name)
			}
		}
	}

	if len(columns) == 0 {
		slog.Error("DBProxy write failed: no columns found", "table", tableName)
		return
	}

	// Build and execute INSERT
	placeholders := make([]string, len(columns))
	vals := make([]string, len(columns))
	valArgs := make([]interface{}, len(columns))
	for i, c := range columns {
		placeholders[i] = "?"
		vals[i] = fmt.Sprintf("{{%s}}", c)
	}

	// Parse data based on format
	var records []map[string]interface{}
	if format == "json" {
		err = json.Unmarshal(data, &records)
		if err != nil {
			// Try single object
			var single map[string]interface{}
			if e := json.Unmarshal(data, &single); e == nil {
				records = []map[string]interface{}{single}
			}
		}
	} else {
		// CSV
		reader := csv.NewReader(strings.NewReader(string(data)))
		csvRows, err := reader.ReadAll()
		if err == nil && len(csvRows) > 0 {
			header := csvRows[0]
			for _, row := range csvRows[1:] {
				rec := make(map[string]interface{})
				for i, val := range row {
					if i < len(header) {
						rec[header[i]] = val
					}
				}
				records = append(records, rec)
			}
		}
	}

	if len(records) == 0 {
		slog.Info("DBProxy write: no records to insert")
		return
	}

	// Execute inserts
	colList := make([]string, len(columns))
	for i, c := range columns {
		colList[i] = c
	}
	ph := make([]string, len(columns))
	for i := range ph {
		ph[i] = "?"
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", tableName, strings.Join(colList, ","), strings.Join(ph, ","))

	for _, rec := range records {
		for i, c := range columns {
			if v, ok := rec[c]; ok {
				valArgs[i] = v
			} else {
				valArgs[i] = nil
			}
		}
		if _, err := b.db.Exec(query, valArgs...); err != nil {
			slog.Error("DBProxy write insert failed", "err", err)
		}
	}

	slog.Info("DBProxy write complete", "records", len(records), "table", tableName)
}

func (b *DBProxyBackend) List(vpath string) ([]FileInfo, error) {
	vpath = strings.TrimPrefix(vpath, "/")
	if vpath == "" || vpath == "/" {
		// Root: show virtual dirs + tables
		tables, err := b.discoverTables()
		if err != nil {
			return nil, err
		}

		var entries []FileInfo
		// Virtual directories
		entries = append(entries, FileInfo{
			Name: "_tables", IsDir: true, ModTime: time.Now(),
		})
		entries = append(entries, FileInfo{
			Name: "_schemas", IsDir: true, ModTime: time.Now(),
		})
		entries = append(entries, FileInfo{
			Name: "_query", IsDir: true, ModTime: time.Now(),
		})
		// Tables
		for _, t := range tables {
			entries = append(entries, FileInfo{
				Name: t, IsDir: true, ModTime: time.Now(),
			})
		}
		return entries, nil
	}

	// Listing a table directory: show format options
	parts := strings.SplitN(vpath, "/", 2)
	if len(parts) == 1 || parts[1] == "" {
		return []FileInfo{
			{Name: "data.json", IsDir: false, ModTime: time.Now()},
			{Name: "data.csv", IsDir: false, ModTime: time.Now()},
			{Name: "schema.json", IsDir: false, ModTime: time.Now()},
		}, nil
	}

	return nil, os.ErrNotExist
}

func (b *DBProxyBackend) Stat(vpath string) (FileInfo, error) {
	vpath = strings.TrimPrefix(vpath, "/")
	if vpath == "" {
		return FileInfo{Name: "/", IsDir: true}, nil
	}
	if strings.HasSuffix(vpath, ".json") || strings.HasSuffix(vpath, ".csv") {
		return FileInfo{Name: path.Base(vpath), IsDir: false, Size: 0, ModTime: time.Now()}, nil
	}
	// Check if it's a table
	tables, err := b.discoverTables()
	if err == nil {
		for _, t := range tables {
			if vpath == t || strings.HasPrefix(vpath, t+"/") {
				return FileInfo{Name: path.Base(vpath), IsDir: !strings.HasPrefix(vpath, t+"/"), ModTime: time.Now()}, nil
			}
		}
	}
	// Virtual dirs
	for _, v := range []string{"_tables", "_schemas", "_query"} {
		if vpath == v || strings.HasPrefix(vpath, v+"/") {
			return FileInfo{Name: path.Base(vpath), IsDir: true, ModTime: time.Now()}, nil
		}
	}
	return FileInfo{}, os.ErrNotExist
}

func (b *DBProxyBackend) Mkdir(vpath string) error {
	return fmt.Errorf("mkdir on DB mount not supported")
}

func (b *DBProxyBackend) Remove(vpath string) error {
	return fmt.Errorf("remove on DB mount not supported")
}

func (b *DBProxyBackend) Rename(src, dst string) error {
	return fmt.Errorf("rename on DB mount not supported")
}

func (b *DBProxyBackend) Close() error {
	return b.db.Close()
}

func quoteTable(name, dbType string) string {
	// Sanitize: strip any character that isn't alphanumeric or underscore.
	// This prevents SQL injection via embedded quotes or semicolons.
	sanitized := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}
		return '_'
	}, name)
	if sanitized == "" {
		return `"unknown"`
	}
	switch dbType {
	case "postgres":
		return `"` + sanitized + `"`
	case "mysql":
		return "`" + sanitized + "`"
	default:
		return `"` + sanitized + `"`
	}
}
