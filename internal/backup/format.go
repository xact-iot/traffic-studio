// Package backup writes and restores database-neutral backups of the service:
// the database tables and the data directory in one .tar.gz archive. A backup
// taken from SQLite can be restored to PostgreSQL and the other way round.
//
// The database part uses the XACT backup format: database/schema.json plus
// one CSV file per table under database/tables/. The types, validation rules
// and CSV conventions in this file follow XACT's backups package; keep them in
// step with it. In CSV, NULL is an empty field, so a nullable column must not
// hold an empty string.
package backup

import (
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Schema describes the exported tables (XACT backup format).
type Schema struct {
	Tables map[string]Table `json:"tables"`
}

type Table struct {
	Columns    []Column `json:"columns"`
	PrimaryKey []string `json:"primary_key,omitempty"`
	Indexes    []Index  `json:"indexes,omitempty"`
}

type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
}

type Index struct {
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
}

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	columnTypePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_ ]*(\([0-9]+(\s*,\s*[0-9]+)?\))?(\[\])?$`)
)

func validateSchema(schema *Schema) error {
	if schema == nil || schema.Tables == nil {
		return fmt.Errorf("schema is missing")
	}
	for name, table := range schema.Tables {
		if err := validateIdentifier("table", name); err != nil {
			return err
		}
		if len(table.Columns) == 0 {
			return fmt.Errorf("table %q has no columns", name)
		}
		columns := map[string]bool{}
		for _, c := range table.Columns {
			if err := validateIdentifier("column", c.Name); err != nil {
				return fmt.Errorf("table %q: %w", name, err)
			}
			if columns[c.Name] {
				return fmt.Errorf("table %q has duplicate column %q", name, c.Name)
			}
			columns[c.Name] = true
			if !columnTypePattern.MatchString(strings.TrimSpace(c.Type)) {
				return fmt.Errorf("table %q column %q: invalid column type %q", name, c.Name, c.Type)
			}
		}
		for _, c := range table.PrimaryKey {
			if !columns[c] {
				return fmt.Errorf("table %q primary key references unknown column %q", name, c)
			}
		}
		for _, ix := range table.Indexes {
			for _, c := range ix.Columns {
				if !columns[c] {
					return fmt.Errorf("table %q index references unknown column %q", name, c)
				}
			}
		}
	}
	return nil
}

func validateIdentifier(kind, value string) error {
	if !identifierPattern.MatchString(value) {
		return fmt.Errorf("invalid %s identifier %q", kind, value)
	}
	return nil
}

func quoteIdent(value string) (string, error) {
	if err := validateIdentifier("SQL", value); err != nil {
		return "", err
	}
	return `"` + value + `"`, nil
}

// writeCSV writes rows with a header line. NULL becomes an empty field; an
// empty string in a nullable column is refused because restore would turn it
// into NULL.
func writeCSV(rows *sql.Rows, table Table, w io.Writer) (int, error) {
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	nullable := map[string]bool{}
	for _, c := range table.Columns {
		nullable[c.Name] = c.Nullable
	}
	cw := csv.NewWriter(w)
	if err := cw.Write(cols); err != nil {
		return 0, err
	}
	values := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}
		record := make([]string, len(cols))
		for i, v := range values {
			record[i] = csvValue(v)
			if v != nil && record[i] == "" && nullable[cols[i]] {
				return n, fmt.Errorf("column %q holds an empty string, which the backup format cannot tell apart from NULL", cols[i])
			}
		}
		if err := cw.Write(record); err != nil {
			return n, err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	cw.Flush()
	return n, cw.Error()
}

func csvValue(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(value)
	default:
		return fmt.Sprint(value)
	}
}
