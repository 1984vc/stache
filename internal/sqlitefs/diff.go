package sqlitefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultMaxChanges = 200
	hardMaxChanges    = 2000
	diffTimeout       = 15 * time.Second
)

type DiffOptions struct {
	// Tables optionally restricts row and schema diffing to these table names.
	Tables []string `json:"tables,omitempty"`
	// MaxChanges caps stored row changes (default 200, max 2000). Counts always
	// reflect the full diff even when the change list is truncated.
	MaxChanges int `json:"max_changes,omitempty"`
	// IncludeSchema controls whether sqlite_master DDL changes are reported.
	// Nil means true.
	IncludeSchema *bool `json:"include_schema,omitempty"`
}

type SchemaChange struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	Table  string `json:"table,omitempty"`
	Change string `json:"change"` // added | removed | modified
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type ValueChange struct {
	From any `json:"from"`
	To   any `json:"to"`
}

type RowChange struct {
	Type    string                 `json:"type"` // inserted | updated | deleted
	PK      map[string]any         `json:"pk,omitempty"`
	Row     map[string]any         `json:"row,omitempty"`
	Changes map[string]ValueChange `json:"changes,omitempty"`
}

type TableDiff struct {
	Name           string      `json:"name"`
	AddedColumns   []string    `json:"addedColumns,omitempty"`
	RemovedColumns []string    `json:"removedColumns,omitempty"`
	InsertedCount  int         `json:"insertedCount"`
	UpdatedCount   int         `json:"updatedCount"`
	DeletedCount   int         `json:"deletedCount"`
	Changes        []RowChange `json:"changes"`
	Truncated      bool        `json:"truncated"`
}

type DiffResult struct {
	Path          string         `json:"path,omitempty"`
	FromSHA       string         `json:"fromSha,omitempty"`
	ToSHA         string         `json:"toSha,omitempty"`
	BeforeSHA256  string         `json:"beforeSha256,omitempty"`
	AfterSHA256   string         `json:"afterSha256,omitempty"`
	SchemaChanged bool           `json:"schemaChanged"`
	Schema        []SchemaChange `json:"schema,omitempty"`
	Tables        []TableDiff    `json:"tables"`
	TotalChanges  int            `json:"totalChanges"`
	Truncated     bool           `json:"truncated"`
}

// DiffBytes computes a semantic schema + row diff between two SQLite database
// snapshots supplied as bytes. A nil/empty snapshot is treated as an empty DB.
func DiffBytes(ctx context.Context, before, after []byte, opts DiffOptions) (DiffResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := diffTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	maxChanges := opts.MaxChanges
	if maxChanges <= 0 {
		maxChanges = defaultMaxChanges
	}
	if maxChanges > hardMaxChanges {
		maxChanges = hardMaxChanges
	}
	includeSchema := opts.IncludeSchema == nil || *opts.IncludeSchema

	res := DiffResult{
		Schema: []SchemaChange{},
		Tables: []TableDiff{},
	}
	if before == nil {
		before = []byte{}
	}
	if after == nil {
		after = []byte{}
	}
	bSum := sha256.Sum256(before)
	aSum := sha256.Sum256(after)
	if len(before) > 0 {
		res.BeforeSHA256 = hex.EncodeToString(bSum[:])
	}
	if len(after) > 0 {
		res.AfterSHA256 = hex.EncodeToString(aSum[:])
	}

	dir, err := os.MkdirTemp("", "stache-sqlite-diff-*")
	if err != nil {
		return DiffResult{}, err
	}
	defer os.RemoveAll(dir)

	var beforeDB, afterDB *sql.DB
	if len(before) > 0 {
		abs := filepath.Join(dir, "before.sqlite")
		if err := os.WriteFile(abs, before, 0o600); err != nil {
			return DiffResult{}, err
		}
		beforeDB, err = openInspectDB(abs)
		if err != nil {
			return DiffResult{}, err
		}
		defer beforeDB.Close()
	}
	if len(after) > 0 {
		abs := filepath.Join(dir, "after.sqlite")
		if err := os.WriteFile(abs, after, 0o600); err != nil {
			return DiffResult{}, err
		}
		afterDB, err = openInspectDB(abs)
		if err != nil {
			return DiffResult{}, err
		}
		defer afterDB.Close()
	}
	// Force SQLite to parse the file even when it is empty/corrupt before any
	// schema queries short-circuit.
	for _, db := range []*sql.DB{beforeDB, afterDB} {
		if db != nil {
			if _, err := queryRawRows(dctx, db, "SELECT count(*) FROM sqlite_master"); err != nil {
				return DiffResult{}, fmt.Errorf("invalid sqlite database: %w", err)
			}
		}
	}

	filter := newTableFilter(opts.Tables)
	beforeSchema, err := readSchemaObjects(dctx, beforeDB)
	if err != nil {
		return DiffResult{}, err
	}
	afterSchema, err := readSchemaObjects(dctx, afterDB)
	if err != nil {
		return DiffResult{}, err
	}
	if includeSchema {
		res.Schema = diffSchema(beforeSchema, afterSchema, filter)
		res.SchemaChanged = len(res.Schema) > 0
	}

	beforeTables := schemaTableNames(beforeSchema)
	afterTables := schemaTableNames(afterSchema)
	union := map[string]bool{}
	for _, n := range beforeTables {
		union[n] = true
	}
	for _, n := range afterTables {
		union[n] = true
	}
	names := make([]string, 0, len(union))
	for n := range union {
		if filter.matches(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)

	remaining := maxChanges
	for _, name := range names {
		inBefore := containsString(beforeTables, name)
		inAfter := containsString(afterTables, name)
		td := TableDiff{Name: name, Changes: []RowChange{}}
		switch {
		case !inBefore && inAfter:
			td, err = diffAddedTable(dctx, afterDB, name, &remaining)
		case inBefore && !inAfter:
			td, err = diffRemovedTable(dctx, beforeDB, name, &remaining)
		case inBefore && inAfter:
			td, err = diffCommonTable(dctx, beforeDB, afterDB, name, &remaining)
		}
		if err != nil {
			return DiffResult{}, fmt.Errorf("table %s: %w", name, err)
		}
		res.TotalChanges += td.InsertedCount + td.UpdatedCount + td.DeletedCount
		if td.Truncated {
			res.Truncated = true
		}
		if td.InsertedCount > 0 || td.UpdatedCount > 0 || td.DeletedCount > 0 || len(td.AddedColumns) > 0 || len(td.RemovedColumns) > 0 || len(td.Changes) > 0 {
			res.Tables = append(res.Tables, td)
		}
	}
	return res, nil
}

// DiffFiles is a convenience wrapper around DiffBytes that reads two files
// on disk. A missing before file is treated as an empty database.
func DiffFiles(ctx context.Context, beforePath, afterPath string, opts DiffOptions) (DiffResult, error) {
	before, err := os.ReadFile(beforePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return DiffResult{}, err
	}
	after, err := os.ReadFile(afterPath)
	if err != nil {
		return DiffResult{}, err
	}
	return DiffBytes(ctx, before, after, opts)
}

func openInspectDB(abs string) (*sql.DB, error) {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("_busy_timeout", strconv.Itoa(queryBusyTimeoutMS))
	q.Set("_query_only", "1")
	q.Set("_defensive", "1")
	q.Set("_pragma", "trusted_schema = OFF")
	db, err := openDB(abs, q, true, Actor{})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type schemaObject struct {
	Type  string
	Name  string
	Table string
	SQL   string
}

type rawRow struct {
	cols []string
	raw  []any
	norm []any
}

func queryRawRows(ctx context.Context, db *sql.DB, query string, args ...any) ([]rawRow, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []rawRow
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		norm := make([]any, len(cols))
		for i, v := range raw {
			if b, ok := v.([]byte); ok {
				cp := make([]byte, len(b))
				copy(cp, b)
				raw[i] = cp
			}
			norm[i] = normalizeValue(v)
		}
		out = append(out, rawRow{cols: cols, raw: raw, norm: norm})
	}
	return out, rows.Err()
}

func readSchemaObjects(ctx context.Context, db *sql.DB) ([]schemaObject, error) {
	if db == nil {
		return []schemaObject{}, nil
	}
	rows, err := queryRawRows(ctx, db,
		`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		return nil, err
	}
	out := make([]schemaObject, 0, len(rows))
	for _, r := range rows {
		if len(r.norm) < 4 {
			continue
		}
		out = append(out, schemaObject{
			Type:  asString(r.norm[0]),
			Name:  asString(r.norm[1]),
			Table: asString(r.norm[2]),
			SQL:   asString(r.norm[3]),
		})
	}
	return out, nil
}

func schemaTableNames(objs []schemaObject) []string {
	var out []string
	for _, o := range objs {
		if strings.EqualFold(o.Type, "table") && o.Name != "" {
			out = append(out, o.Name)
		}
	}
	sort.Strings(out)
	return out
}

func diffSchema(before, after []schemaObject, filter tableFilter) []SchemaChange {
	key := func(o schemaObject) string { return strings.ToLower(o.Type) + "\x00" + o.Name }
	bmap := make(map[string]schemaObject, len(before))
	for _, o := range before {
		bmap[key(o)] = o
	}
	amap := make(map[string]schemaObject, len(after))
	for _, o := range after {
		amap[key(o)] = o
	}
	keys := map[string]bool{}
	for k := range bmap {
		keys[k] = true
	}
	for k := range amap {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	out := []SchemaChange{}
	for _, k := range sorted {
		b, bok := bmap[k]
		a, aok := amap[k]
		obj := a
		if !aok {
			obj = b
		}
		if filter.active() && !filter.matches(obj.Name) && !filter.matches(obj.Table) {
			continue
		}
		switch {
		case !bok && aok:
			out = append(out, SchemaChange{Type: a.Type, Name: a.Name, Table: a.Table, Change: "added", After: a.SQL})
		case bok && !aok:
			out = append(out, SchemaChange{Type: b.Type, Name: b.Name, Table: b.Table, Change: "removed", Before: b.SQL})
		case b.SQL != a.SQL:
			out = append(out, SchemaChange{Type: a.Type, Name: a.Name, Table: a.Table, Change: "modified", Before: b.SQL, After: a.SQL})
		}
	}
	return out
}

type tableFilter struct {
	set map[string]bool
}

func newTableFilter(tables []string) tableFilter {
	f := tableFilter{set: map[string]bool{}}
	for _, t := range tables {
		if v := strings.ToLower(strings.TrimSpace(t)); v != "" {
			f.set[v] = true
		}
	}
	return f
}

func (f tableFilter) active() bool { return len(f.set) > 0 }
func (f tableFilter) matches(name string) bool {
	if !f.active() {
		return true
	}
	return f.set[strings.ToLower(strings.TrimSpace(name))]
}

type columnInfo struct {
	Name    string
	Type    string
	NotNull bool
	Default any
	PK      int
}

type tableInfo struct {
	Name    string
	Columns []columnInfo
	PKCols  []string
	RowID   bool
}

func inspectTable(ctx context.Context, db *sql.DB, name string) (tableInfo, error) {
	ti := tableInfo{Name: name}
	if db == nil {
		return ti, nil
	}
	rows, err := queryRawRows(ctx, db, "PRAGMA table_info("+quoteIdent(name)+")")
	if err != nil {
		return ti, err
	}
	type pkPair struct {
		ord  int
		name string
	}
	var pks []pkPair
	for _, r := range rows {
		if len(r.norm) < 6 {
			continue
		}
		ci := columnInfo{
			Name:    asString(r.norm[1]),
			Type:    asString(r.norm[2]),
			NotNull: asInt(r.norm[3]) != 0,
			Default: r.norm[4],
			PK:      int(asInt(r.norm[5])),
		}
		ti.Columns = append(ti.Columns, ci)
		if ci.PK > 0 {
			pks = append(pks, pkPair{ord: ci.PK, name: ci.Name})
		}
	}
	sort.Slice(pks, func(i, j int) bool { return pks[i].ord < pks[j].ord })
	for _, p := range pks {
		ti.PKCols = append(ti.PKCols, p.name)
	}
	// WITHOUT ROWID tables reject selecting rowid; ordinary tables accept it.
	if rrows, err := queryRawRows(ctx, db, "SELECT rowid FROM "+quoteIdent(name)+" LIMIT 0"); err == nil {
		_ = rrows
		ti.RowID = true
	}
	return ti, nil
}

type loadedTable struct {
	cols      []string
	rows      map[string]loadedRow
	rowid     bool
	keyCol    []string
	rowidNorm map[string]any
}

type loadedRow struct {
	raw  []any
	norm []any
}

func loadTableRows(ctx context.Context, db *sql.DB, ti tableInfo, pkCols []string, useRowid bool) (*loadedTable, error) {
	lt := &loadedTable{
		cols:      make([]string, len(ti.Columns)),
		rows:      map[string]loadedRow{},
		rowid:     useRowid,
		keyCol:    append([]string(nil), pkCols...),
		rowidNorm: map[string]any{},
	}
	for i, c := range ti.Columns {
		lt.cols[i] = c.Name
	}
	if db == nil {
		return lt, nil
	}
	colIndex := map[string]int{}
	for i, c := range ti.Columns {
		colIndex[c.Name] = i
	}
	sel := make([]string, 0, len(ti.Columns)+1)
	for _, c := range ti.Columns {
		sel = append(sel, quoteIdent(c.Name))
	}
	rowidIdx := -1
	if useRowid {
		rowidIdx = len(sel)
		sel = append(sel, "rowid AS "+quoteIdent("__stache_rowid__"))
	}
	query := "SELECT " + strings.Join(sel, ", ") + " FROM " + quoteIdent(ti.Name)
	rows, err := queryRawRows(ctx, db, query)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		raw := append([]any(nil), r.raw[:len(ti.Columns)]...)
		norm := append([]any(nil), r.norm[:len(ti.Columns)]...)
		var keyParts []string
		if useRowid {
			if rowidIdx >= len(r.raw) {
				continue
			}
			keyParts = []string{canonicalKeyPart(r.raw[rowidIdx])}
		} else {
			for _, kc := range pkCols {
				idx, ok := colIndex[kc]
				if !ok {
					return nil, fmt.Errorf("key column %q missing", kc)
				}
				keyParts = append(keyParts, canonicalKeyPart(raw[idx]))
			}
		}
		key := strings.Join(keyParts, "\x1f")
		lt.rows[key] = loadedRow{raw: raw, norm: norm}
		if useRowid && rowidIdx < len(r.norm) {
			lt.rowidNorm[key] = r.norm[rowidIdx]
		}
	}
	return lt, nil
}

func keyMapFor(ti tableInfo, lt *loadedTable, row loadedRow, useRowid bool, rowidNorm any) map[string]any {
	out := map[string]any{}
	if useRowid {
		out["rowid"] = rowidNorm
		return out
	}
	idx := map[string]int{}
	for i, c := range ti.Columns {
		idx[c.Name] = i
	}
	for _, kc := range lt.keyCol {
		if i, ok := idx[kc]; ok && i < len(row.norm) {
			out[kc] = row.norm[i]
		}
	}
	return out
}

func diffAddedTable(ctx context.Context, db *sql.DB, name string, remaining *int) (TableDiff, error) {
	td := TableDiff{Name: name, Changes: []RowChange{}}
	ti, err := inspectTable(ctx, db, name)
	if err != nil {
		return td, err
	}
	useRowid, keyCols := keyChoice(ti)
	if !useRowid && len(keyCols) == 0 {
		keyCols = allColumnNames(ti)
		useRowid = false
	}
	lt, err := loadTableRows(ctx, db, ti, keyCols, useRowid)
	if err != nil {
		return td, err
	}
	keys := sortedKeys(lt.rows)
	td.InsertedCount = len(keys)
	for _, k := range keys {
		if *remaining <= 0 {
			td.Truncated = true
			break
		}
		r := lt.rows[k]
		row := rowMap(lt.cols, r.norm)
		td.Changes = append(td.Changes, RowChange{
			Type: "inserted",
			PK:   keyMapFor(ti, lt, r, useRowid, lt.rowidNorm[k]),
			Row:  row,
		})
		*remaining--
	}
	return td, nil
}

func diffRemovedTable(ctx context.Context, db *sql.DB, name string, remaining *int) (TableDiff, error) {
	td := TableDiff{Name: name, Changes: []RowChange{}}
	ti, err := inspectTable(ctx, db, name)
	if err != nil {
		return td, err
	}
	useRowid, keyCols := keyChoice(ti)
	if !useRowid && len(keyCols) == 0 {
		keyCols = allColumnNames(ti)
	}
	lt, err := loadTableRows(ctx, db, ti, keyCols, useRowid)
	if err != nil {
		return td, err
	}
	keys := sortedKeys(lt.rows)
	td.DeletedCount = len(keys)
	for _, k := range keys {
		if *remaining <= 0 {
			td.Truncated = true
			break
		}
		r := lt.rows[k]
		td.Changes = append(td.Changes, RowChange{
			Type: "deleted",
			PK:   keyMapFor(ti, lt, r, useRowid, lt.rowidNorm[k]),
			Row:  rowMap(lt.cols, r.norm),
		})
		*remaining--
	}
	return td, nil
}

func diffCommonTable(ctx context.Context, beforeDB, afterDB *sql.DB, name string, remaining *int) (TableDiff, error) {
	td := TableDiff{Name: name, Changes: []RowChange{}}
	bti, err := inspectTable(ctx, beforeDB, name)
	if err != nil {
		return td, err
	}
	ati, err := inspectTable(ctx, afterDB, name)
	if err != nil {
		return td, err
	}
	bcols := columnNameSet(bti)
	acols := columnNameSet(ati)
	for _, c := range ati.Columns {
		if !bcols[c.Name] {
			td.AddedColumns = append(td.AddedColumns, c.Name)
		}
	}
	for _, c := range bti.Columns {
		if !acols[c.Name] {
			td.RemovedColumns = append(td.RemovedColumns, c.Name)
		}
	}

	var useRowid bool
	var keyCols []string
	commonPK := len(bti.PKCols) > 0 && len(bti.PKCols) == len(ati.PKCols)
	if commonPK {
		for i := range bti.PKCols {
			if bti.PKCols[i] != ati.PKCols[i] || !acols[bti.PKCols[i]] {
				commonPK = false
				break
			}
		}
	}
	if commonPK {
		keyCols = append([]string(nil), bti.PKCols...)
	} else if bti.RowID && ati.RowID {
		useRowid = true
	} else {
		// Incompatible keys and no rowid fallback (WITHOUT ROWID table whose
		// PK changed): schema diff still reports the DDL/column changes.
		return td, nil
	}

	blt, err := loadTableRows(ctx, beforeDB, bti, keyCols, useRowid)
	if err != nil {
		return td, err
	}
	alt, err := loadTableRows(ctx, afterDB, ati, keyCols, useRowid)
	if err != nil {
		return td, err
	}

	bIdx := columnIndex(bti)
	type commonCol struct {
		name string
		bi   int
		ai   int
	}
	var common []commonCol
	for i, c := range ati.Columns {
		if bi, ok := bIdx[c.Name]; ok {
			common = append(common, commonCol{name: c.Name, bi: bi, ai: i})
		}
	}

	keySet := map[string]bool{}
	for k := range blt.rows {
		keySet[k] = true
	}
	for k := range alt.rows {
		keySet[k] = true
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		br, bok := blt.rows[k]
		ar, aok := alt.rows[k]
		switch {
		case !bok && aok:
			td.InsertedCount++
			if *remaining > 0 {
				td.Changes = append(td.Changes, RowChange{
					Type: "inserted",
					PK:   keyMapFor(ati, alt, ar, useRowid, alt.rowidNorm[k]),
					Row:  rowMap(alt.cols, ar.norm),
				})
				*remaining--
			} else {
				td.Truncated = true
			}
		case bok && !aok:
			td.DeletedCount++
			if *remaining > 0 {
				td.Changes = append(td.Changes, RowChange{
					Type: "deleted",
					PK:   keyMapFor(bti, blt, br, useRowid, blt.rowidNorm[k]),
					Row:  rowMap(blt.cols, br.norm),
				})
				*remaining--
			} else {
				td.Truncated = true
			}
		case bok && aok:
			changes := map[string]ValueChange{}
			for _, c := range common {
				if !sameSQLiteValue(br.raw[c.bi], ar.raw[c.ai]) {
					changes[c.name] = ValueChange{From: br.norm[c.bi], To: ar.norm[c.ai]}
				}
			}
			if len(changes) == 0 {
				continue
			}
			td.UpdatedCount++
			if *remaining > 0 {
				td.Changes = append(td.Changes, RowChange{
					Type:    "updated",
					PK:      keyMapFor(ati, alt, ar, useRowid, alt.rowidNorm[k]),
					Changes: changes,
				})
				*remaining--
			} else {
				td.Truncated = true
			}
		}
	}
	return td, nil
}

func keyChoice(ti tableInfo) (useRowid bool, keyCols []string) {
	if len(ti.PKCols) > 0 {
		return false, append([]string(nil), ti.PKCols...)
	}
	if ti.RowID {
		return true, nil
	}
	return false, nil
}

func allColumnNames(ti tableInfo) []string {
	out := make([]string, 0, len(ti.Columns))
	for _, c := range ti.Columns {
		out = append(out, c.Name)
	}
	return out
}

func columnNameSet(ti tableInfo) map[string]bool {
	out := map[string]bool{}
	for _, c := range ti.Columns {
		out[c.Name] = true
	}
	return out
}

func columnIndex(ti tableInfo) map[string]int {
	out := map[string]int{}
	for i, c := range ti.Columns {
		out[c.Name] = i
	}
	return out
}

func sortedKeys(m map[string]loadedRow) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func rowMap(cols []string, norm []any) map[string]any {
	out := make(map[string]any, len(cols))
	for i, c := range cols {
		if i < len(norm) {
			out[c] = norm[i]
		}
	}
	return out
}

func canonicalKeyPart(v any) string {
	switch x := v.(type) {
	case nil:
		return "n"
	case int64:
		return "i:" + strconv.FormatInt(x, 10)
	case float64:
		return "f:" + strconv.FormatUint(math.Float64bits(x), 16)
	case string:
		return "s:" + strconv.Itoa(len(x)) + ":" + x
	case []byte:
		return "b:" + hex.EncodeToString(x)
	case time.Time:
		return "t:" + x.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprintf("%T:%v", v, v)
	}
}

func sameSQLiteValue(a, b any) bool {
	return canonicalKeyPart(a) == canonicalKeyPart(b)
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func asInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

// FormatDiffMarkdown renders a compact human-readable summary of a diff.
func FormatDiffMarkdown(res DiffResult) string {
	var b strings.Builder
	if res.Path != "" {
		fmt.Fprintf(&b, "SQLite diff: %s\n", res.Path)
	}
	if res.FromSHA != "" || res.ToSHA != "" {
		fmt.Fprintf(&b, "From %s to %s\n", shortOrWorking(res.FromSHA), shortOrWorking(res.ToSHA))
	}
	fmt.Fprintf(&b, "Changes: %d rows across %d table(s)%s\n", res.TotalChanges, len(res.Tables), truncNote(res.Truncated))
	if len(res.Schema) > 0 {
		b.WriteString("\nSchema:\n")
		for _, sc := range res.Schema {
			fmt.Fprintf(&b, "- %s %s %s\n", sc.Change, sc.Type, sc.Name)
		}
	}
	for _, td := range res.Tables {
		fmt.Fprintf(&b, "\nTable %s: +%d ~%d -%d%s\n", td.Name, td.InsertedCount, td.UpdatedCount, td.DeletedCount, truncNote(td.Truncated))
		if len(td.AddedColumns) > 0 {
			fmt.Fprintf(&b, "  added columns: %s\n", strings.Join(td.AddedColumns, ", "))
		}
		if len(td.RemovedColumns) > 0 {
			fmt.Fprintf(&b, "  removed columns: %s\n", strings.Join(td.RemovedColumns, ", "))
		}
		for _, ch := range td.Changes {
			switch ch.Type {
			case "inserted":
				fmt.Fprintf(&b, "  + %v\n", ch.Row)
			case "deleted":
				fmt.Fprintf(&b, "  - %v\n", ch.Row)
			case "updated":
				fmt.Fprintf(&b, "  ~ %v:", ch.PK)
				cols := make([]string, 0, len(ch.Changes))
				for c := range ch.Changes {
					cols = append(cols, c)
				}
				sort.Strings(cols)
				for _, c := range cols {
					v := ch.Changes[c]
					fmt.Fprintf(&b, " %s=%v→%v", c, v.From, v.To)
				}
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

func shortOrWorking(sha string) string {
	if sha == "" {
		return "working tree"
	}
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func truncNote(t bool) string {
	if t {
		return " (truncated)"
	}
	return ""
}
