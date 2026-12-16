package sqlitefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1984vc/1984-stache/internal/filehash"
	"github.com/1984vc/1984-stache/internal/store"
)

type ColumnSchema struct {
	CID     int    `json:"cid"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	NotNull bool   `json:"notNull"`
	Default any    `json:"default"`
	PK      int    `json:"pk"`
}

type ForeignKeySchema struct {
	ID       int    `json:"id"`
	Seq      int    `json:"seq"`
	Table    string `json:"table"`
	From     string `json:"from"`
	To       any    `json:"to"`
	OnUpdate string `json:"onUpdate"`
	OnDelete string `json:"onDelete"`
	Match    string `json:"match"`
}

type IndexSchema struct {
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Origin  string   `json:"origin"`
	Partial bool     `json:"partial"`
	Columns []string `json:"columns"`
	SQL     string   `json:"sql,omitempty"`
}

type TableSchema struct {
	Name         string             `json:"name"`
	SQL          string             `json:"sql"`
	WithoutRowID bool               `json:"withoutRowId"`
	Columns      []ColumnSchema     `json:"columns"`
	PrimaryKey   []string           `json:"primaryKey"`
	ForeignKeys  []ForeignKeySchema `json:"foreignKeys"`
	Indexes      []IndexSchema      `json:"indexes"`
	RowCount     int64              `json:"rowCount"`
}

type ObjectSchema struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
}

type SchemaResult struct {
	Path        string         `json:"path,omitempty"`
	SHA256      string         `json:"sha256,omitempty"`
	UserVersion int64          `json:"userVersion"`
	Tables      []TableSchema  `json:"tables"`
	Views       []ObjectSchema `json:"views"`
	Triggers    []ObjectSchema `json:"triggers"`
}

// Schema returns structured SQLite schema metadata for a database file in the
// store: tables, columns, PKs, FKs, indexes, row counts, views, triggers and
// PRAGMA user_version.
func Schema(ctx context.Context, st *store.Store, rawPath string) (SchemaResult, error) {
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return SchemaResult{}, err
	}
	abs, err := st.AbsPath(rel)
	if err != nil {
		return SchemaResult{}, err
	}
	info, err := os.Stat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return SchemaResult{}, store.ErrNotFound
	}
	if err != nil {
		return SchemaResult{}, err
	}
	if info.IsDir() {
		return SchemaResult{}, fmt.Errorf("%w: path is a directory", store.ErrBadRequest)
	}
	res, err := schemaFile(ctx, abs)
	if err != nil {
		return SchemaResult{}, err
	}
	if sha, exists, err := filehash.FileSHA256(abs); err == nil && exists {
		res.SHA256 = sha
	}
	res.Path = "/" + rel
	return res, nil
}

// SchemaBytes returns structured schema metadata for a SQLite snapshot supplied
// as bytes (used by the transactional JavaScript runtime and historical reads).
func SchemaBytes(ctx context.Context, data []byte) (SchemaResult, error) {
	if len(data) == 0 {
		return SchemaResult{}, store.ErrNotFound
	}
	dir, err := os.MkdirTemp("", "stache-sqlite-schema-*")
	if err != nil {
		return SchemaResult{}, err
	}
	defer os.RemoveAll(dir)
	abs := filepath.Join(dir, "db.sqlite")
	if err := os.WriteFile(abs, data, 0o600); err != nil {
		return SchemaResult{}, err
	}
	res, err := schemaFile(ctx, abs)
	if err != nil {
		return SchemaResult{}, err
	}
	sum := sha256.Sum256(data)
	res.SHA256 = hex.EncodeToString(sum[:])
	return res, nil
}

// schemaFile inspects an existing SQLite file directly (read-only) without
// copying the whole database into memory or a temp file.
func schemaFile(ctx context.Context, abs string) (SchemaResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	db, err := openInspectDB(abs)
	if err != nil {
		return SchemaResult{}, err
	}
	defer db.Close()

	if _, err := queryRawRows(sctx, db, "SELECT count(*) FROM sqlite_master"); err != nil {
		return SchemaResult{}, fmt.Errorf("invalid sqlite database: %w", err)
	}
	res := SchemaResult{
		Tables:   []TableSchema{},
		Views:    []ObjectSchema{},
		Triggers: []ObjectSchema{},
	}

	uvRows, err := queryRawRows(sctx, db, "PRAGMA user_version")
	if err != nil {
		return SchemaResult{}, err
	}
	if len(uvRows) > 0 && len(uvRows[0].norm) > 0 {
		res.UserVersion = asInt(uvRows[0].norm[0])
	}

	objs, err := readSchemaObjects(sctx, db)
	if err != nil {
		return SchemaResult{}, err
	}
	indexSQL := map[string]string{}
	for _, o := range objs {
		switch strings.ToLower(o.Type) {
		case "index":
			indexSQL[o.Name] = o.SQL
		case "view":
			res.Views = append(res.Views, ObjectSchema{Name: o.Name, SQL: o.SQL})
		case "trigger":
			res.Triggers = append(res.Triggers, ObjectSchema{Name: o.Name, SQL: o.SQL})
		}
	}
	sort.Slice(res.Views, func(i, j int) bool { return res.Views[i].Name < res.Views[j].Name })
	sort.Slice(res.Triggers, func(i, j int) bool { return res.Triggers[i].Name < res.Triggers[j].Name })

	tableNames := schemaTableNames(objs)
	tableSQL := map[string]string{}
	for _, o := range objs {
		if strings.EqualFold(o.Type, "table") {
			tableSQL[o.Name] = o.SQL
		}
	}
	for _, name := range tableNames {
		ti, err := inspectTable(sctx, db, name)
		if err != nil {
			return SchemaResult{}, err
		}
		ts := TableSchema{
			Name:         name,
			SQL:          tableSQL[name],
			WithoutRowID: !ti.RowID && len(ti.PKCols) > 0,
			Columns:      make([]ColumnSchema, 0, len(ti.Columns)),
			PrimaryKey:   append([]string{}, ti.PKCols...),
			ForeignKeys:  []ForeignKeySchema{},
			Indexes:      []IndexSchema{},
		}
		for i, c := range ti.Columns {
			ts.Columns = append(ts.Columns, ColumnSchema{
				CID:     i,
				Name:    c.Name,
				Type:    c.Type,
				NotNull: c.NotNull,
				Default: c.Default,
				PK:      c.PK,
			})
		}
		fkRows, err := queryRawRows(sctx, db, "PRAGMA foreign_key_list("+quoteIdent(name)+")")
		if err != nil {
			return SchemaResult{}, err
		}
		for _, r := range fkRows {
			if len(r.norm) < 8 {
				continue
			}
			ts.ForeignKeys = append(ts.ForeignKeys, ForeignKeySchema{
				ID:       int(asInt(r.norm[0])),
				Seq:      int(asInt(r.norm[1])),
				Table:    asString(r.norm[2]),
				From:     asString(r.norm[3]),
				To:       r.norm[4],
				OnUpdate: asString(r.norm[5]),
				OnDelete: asString(r.norm[6]),
				Match:    asString(r.norm[7]),
			})
		}
		idxRows, err := queryRawRows(sctx, db, "PRAGMA index_list("+quoteIdent(name)+")")
		if err != nil {
			return SchemaResult{}, err
		}
		for _, r := range idxRows {
			if len(r.norm) < 5 {
				continue
			}
			idx := IndexSchema{
				Name:    asString(r.norm[1]),
				Unique:  asInt(r.norm[2]) != 0,
				Origin:  asString(r.norm[3]),
				Partial: asInt(r.norm[4]) != 0,
				Columns: []string{},
				SQL:     indexSQL[asString(r.norm[1])],
			}
			infoRows, err := queryRawRows(sctx, db, "PRAGMA index_info("+quoteIdent(idx.Name)+")")
			if err != nil {
				return SchemaResult{}, err
			}
			for _, ir := range infoRows {
				if len(ir.norm) >= 3 && ir.norm[2] != nil {
					idx.Columns = append(idx.Columns, asString(ir.norm[2]))
				}
			}
			ts.Indexes = append(ts.Indexes, idx)
		}
		countRows, err := queryRawRows(sctx, db, "SELECT count(*) FROM "+quoteIdent(name))
		if err != nil {
			return SchemaResult{}, err
		}
		if len(countRows) > 0 && len(countRows[0].norm) > 0 {
			ts.RowCount = asInt(countRows[0].norm[0])
		}
		res.Tables = append(res.Tables, ts)
	}
	return res, nil
}
