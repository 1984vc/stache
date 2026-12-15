package lua

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
	glua "github.com/yuin/gopher-lua"
)

const (
	defaultTimeout = 5 * time.Second
	maxTimeout     = 15 * time.Second
	maxOutputBytes = 256 * 1024
)

type Options struct {
	Timeout time.Duration
	DryRun  bool
}

type Result struct {
	Output    string       `json:"output"`
	Result    any          `json:"result,omitempty"`
	Written   []store.Stat `json:"written,omitempty"`
	Committed bool         `json:"committed"`
	DryRun    bool         `json:"dryRun"`
}

// Run executes a sandboxed Lua script against a staged store.Tx transaction.
// If the script errors, times out, or hits a concurrent conflict on commit,
// no changes are written to disk.
func Run(ctx context.Context, st *store.Store, code string, opts Options) (Result, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if timeout > maxTimeout {
		timeout = maxTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tx := st.BeginTx()

	L := glua.NewState(glua.Options{
		SkipOpenLibs:    true,
		CallStackSize:   128,
		RegistryMaxSize: 64 * 1024,
	})
	defer L.Close()
	L.SetContext(runCtx)

	for _, pair := range []struct {
		name string
		fn   glua.LGFunction
	}{
		{glua.LoadLibName, glua.OpenBase},
		{glua.TabLibName, glua.OpenTable},
		{glua.StringLibName, glua.OpenString},
		{glua.MathLibName, glua.OpenMath},
	} {
		L.Push(L.NewFunction(pair.fn))
		L.Push(glua.LString(pair.name))
		L.Call(1, 0)
	}

	// Remove dynamic code loading and filesystem escape globals from base.
	for _, blocked := range []string{"dofile", "loadfile", "load", "loadstring", "module", "require"} {
		L.SetGlobal(blocked, glua.LNil)
	}

	var output bytes.Buffer
	L.SetGlobal("print", L.NewFunction(func(L *glua.LState) int {
		top := L.GetTop()
		parts := make([]string, 0, top)
		for i := 1; i <= top; i++ {
			parts = append(parts, L.ToStringMeta(L.Get(i)).String())
		}
		line := strings.Join(parts, "\t") + "\n"
		if output.Len()+len(line) <= maxOutputBytes {
			output.WriteString(line)
		}
		return 0
	}))

	registerFS(L, st, tx)
	registerJSON(L)
	registerCSV(L)
	registerSQLite(L, tx)

	if err := L.DoString(code); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return Result{Output: output.String()}, fmt.Errorf("script timed out after %s", timeout)
		}
		return Result{Output: output.String()}, err
	}

	var retVal any
	if L.GetTop() >= 1 {
		retVal = fromLua(L.Get(-1))
	}

	res := Result{
		Output: output.String(),
		Result: retVal,
		DryRun: opts.DryRun,
	}
	if opts.DryRun {
		return res, nil
	}

	written, err := tx.Commit()
	if err != nil {
		return res, err
	}
	res.Written = written
	res.Committed = true
	return res, nil
}

func registerFS(L *glua.LState, st *store.Store, tx *store.Tx) {
	mod := L.NewTable()

	L.SetField(mod, "read", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		data, err := tx.ReadFile(p)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(string(data)))
		return 1
	}))

	L.SetField(mod, "write", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		content := L.CheckString(2)
		if err := tx.WriteFile(p, []byte(content)); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))

	L.SetField(mod, "delete", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		if err := tx.Delete(p); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))

	L.SetField(mod, "mkdir", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		if err := tx.MkdirAll(p); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))

	L.SetField(mod, "exists", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		if _, err := tx.ReadFile(p); err == nil {
			L.Push(glua.LTrue)
			return 1
		}
		rel, err := store.CleanPath(p, true)
		if err != nil {
			L.Push(glua.LFalse)
			return 1
		}
		L.Push(glua.LBool(st.IsDir(rel)))
		return 1
	}))

	L.SetField(mod, "list", L.NewFunction(func(L *glua.LState) int {
		p := L.OptString(1, "/")
		entries, err := st.List(p)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		for i, e := range entries {
			row := L.NewTable()
			row.RawSetString("name", glua.LString(e.Name))
			row.RawSetString("path", glua.LString("/"+e.Path))
			row.RawSetString("type", glua.LString(e.Type))
			row.RawSetString("size", glua.LNumber(e.Size))
			tbl.RawSetInt(i+1, row)
		}
		L.Push(tbl)
		return 1
	}))

	L.SetField(mod, "stat", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		info, err := st.Stat(p)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		tbl.RawSetString("name", glua.LString(info.Name))
		tbl.RawSetString("path", glua.LString(info.Path))
		tbl.RawSetString("type", glua.LString(info.Type))
		tbl.RawSetString("size", glua.LNumber(info.Size))
		tbl.RawSetString("sha256", glua.LString(info.SHA256))
		L.Push(tbl)
		return 1
	}))

	L.SetGlobal("fs", mod)
}

func registerSQLite(L *glua.LState, tx *store.Tx) {
	mod := L.NewTable()

	L.SetField(mod, "query", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		sqlText := L.CheckString(2)
		params := luaSQLParams(L, 3)
		data, err := tx.ReadFile(p)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		res, err := sqlitefs.QueryBytes(L.Context(), data, sqlText, params, 500)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		cols := L.NewTable()
		for i, c := range res.Columns {
			cols.RawSetInt(i+1, glua.LString(c))
		}
		rows := L.NewTable()
		for i, row := range res.Rows {
			rowTbl := L.NewTable()
			for j, v := range row {
				rowTbl.RawSetInt(j+1, toLua(L, v))
			}
			rows.RawSetInt(i+1, rowTbl)
		}
		tbl.RawSetString("columns", cols)
		tbl.RawSetString("rows", rows)
		tbl.RawSetString("rowCount", glua.LNumber(res.RowCount))
		tbl.RawSetString("truncated", glua.LBool(res.Truncated))
		L.Push(tbl)
		return 1
	}))

	L.SetField(mod, "exec", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		sqlText := L.CheckString(2)
		params := luaSQLParams(L, 3)
		data, err := tx.ReadFile(p)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		updated, res, err := sqlitefs.ExecBytes(L.Context(), data, sqlText, params)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		if err := tx.WriteFile(p, updated); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		tbl.RawSetString("sha256", glua.LString(res.SHA256))
		tbl.RawSetString("size", glua.LNumber(res.Size))
		tbl.RawSetString("rowsAffected", glua.LNumber(res.RowsAffected))
		tbl.RawSetString("lastInsertRowid", glua.LNumber(res.LastInsertRowID))
		L.Push(tbl)
		return 1
	}))

	L.SetField(mod, "tables", L.NewFunction(func(L *glua.LState) int {
		p := L.CheckString(1)
		data, err := tx.ReadFile(p)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		res, err := sqlitefs.QueryBytes(L.Context(), data,
			"SELECT name, type FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name", nil, 1000)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		for i, row := range res.Rows {
			tbl.RawSetInt(i+1, glua.LString(fmt.Sprint(row[0])))
		}
		L.Push(tbl)
		return 1
	}))

	L.SetGlobal("sqlite", mod)
}

func luaSQLParams(L *glua.LState, index int) []any {
	if L.GetTop() < index || L.Get(index) == glua.LNil {
		return nil
	}
	tbl, ok := L.Get(index).(*glua.LTable)
	if !ok {
		return nil
	}
	n := tbl.Len()
	out := make([]any, 0, n)
	for i := 1; i <= n; i++ {
		v := tbl.RawGetInt(i)
		switch x := v.(type) {
		case *glua.LNilType:
			out = append(out, nil)
		case glua.LBool:
			if bool(x) {
				out = append(out, int64(1))
			} else {
				out = append(out, int64(0))
			}
		case glua.LNumber:
			if float64(int64(x)) == float64(x) {
				out = append(out, int64(x))
			} else {
				out = append(out, float64(x))
			}
		case glua.LString:
			out = append(out, string(x))
		default:
			out = append(out, v.String())
		}
	}
	return out
}

func registerJSON(L *glua.LState) {
	mod := L.NewTable()

	L.SetField(mod, "decode", L.NewFunction(func(L *glua.LState) int {
		raw := L.CheckString(1)
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(toLua(L, v))
		return 1
	}))

	L.SetField(mod, "encode", L.NewFunction(func(L *glua.LState) int {
		val := fromLua(L.CheckAny(1))
		pretty := L.OptBool(2, false)
		var out []byte
		var err error
		if pretty {
			out, err = json.MarshalIndent(val, "", "  ")
		} else {
			out, err = json.Marshal(val)
		}
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(string(out)))
		return 1
	}))

	L.SetGlobal("json", mod)
}

func registerCSV(L *glua.LState) {
	mod := L.NewTable()

	// csv.parse(text, hasHeader?) -> array of arrays (or array of maps if hasHeader == true)
	L.SetField(mod, "parse", L.NewFunction(func(L *glua.LState) int {
		raw := L.CheckString(1)
		hasHeader := L.OptBool(2, false)
		r := csv.NewReader(strings.NewReader(raw))
		r.FieldsPerRecord = -1
		records, err := r.ReadAll()
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		tbl := L.NewTable()
		if hasHeader && len(records) > 0 {
			headers := records[0]
			for i, rec := range records[1:] {
				row := L.NewTable()
				for c, h := range headers {
					if c < len(rec) {
						row.RawSetString(h, glua.LString(rec[c]))
					} else {
						row.RawSetString(h, glua.LString(""))
					}
				}
				tbl.RawSetInt(i+1, row)
			}
			L.Push(tbl)
			return 1
		}
		for i, rec := range records {
			row := L.NewTable()
			for c, cell := range rec {
				row.RawSetInt(c+1, glua.LString(cell))
			}
			tbl.RawSetInt(i+1, row)
		}
		L.Push(tbl)
		return 1
	}))

	// csv.stringify(rows, headers?) -> CSV string
	L.SetField(mod, "stringify", L.NewFunction(func(L *glua.LState) int {
		rowsTbl := L.CheckTable(1)
		var headers []string
		if L.GetTop() >= 2 && L.Get(2) != glua.LNil {
			hTbl := L.CheckTable(2)
			hTbl.ForEach(func(_, v glua.LValue) {
				headers = append(headers, v.String())
			})
		}
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		if len(headers) > 0 {
			_ = w.Write(headers)
			rowsTbl.ForEach(func(_, v glua.LValue) {
				rowTbl, ok := v.(*glua.LTable)
				if !ok {
					return
				}
				rec := make([]string, len(headers))
				for i, h := range headers {
					val := rowTbl.RawGetString(h)
					if val != glua.LNil {
						rec[i] = val.String()
					}
				}
				_ = w.Write(rec)
			})
		} else {
			rowsTbl.ForEach(func(_, v glua.LValue) {
				rowTbl, ok := v.(*glua.LTable)
				if !ok {
					return
				}
				var rec []string
				n := rowTbl.Len()
				for i := 1; i <= n; i++ {
					val := rowTbl.RawGetInt(i)
					if val == glua.LNil {
						rec = append(rec, "")
					} else {
						rec = append(rec, val.String())
					}
				}
				_ = w.Write(rec)
			})
		}
		w.Flush()
		if err := w.Error(); err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(buf.String()))
		return 1
	}))

	L.SetGlobal("csv", mod)
}

func toLua(L *glua.LState, v any) glua.LValue {
	switch x := v.(type) {
	case nil:
		return glua.LNil
	case bool:
		return glua.LBool(x)
	case float64:
		return glua.LNumber(x)
	case int:
		return glua.LNumber(x)
	case int64:
		return glua.LNumber(x)
	case string:
		return glua.LString(x)
	case []any:
		tbl := L.NewTable()
		for i, item := range x {
			tbl.RawSetInt(i+1, toLua(L, item))
		}
		return tbl
	case map[string]any:
		tbl := L.NewTable()
		for k, val := range x {
			tbl.RawSetString(k, toLua(L, val))
		}
		return tbl
	default:
		return glua.LString(fmt.Sprint(x))
	}
}

func fromLua(v glua.LValue) any {
	switch x := v.(type) {
	case *glua.LNilType:
		return nil
	case glua.LBool:
		return bool(x)
	case glua.LNumber:
		return float64(x)
	case glua.LString:
		return string(x)
	case *glua.LTable:
		maxIdx := 0
		count := 0
		isArray := true
		x.ForEach(func(k, _ glua.LValue) {
			count++
			if num, ok := k.(glua.LNumber); ok && float64(int(num)) == float64(num) && int(num) >= 1 {
				if int(num) > maxIdx {
					maxIdx = int(num)
				}
			} else {
				isArray = false
			}
		})
		if count == 0 {
			return []any{}
		}
		if isArray && maxIdx == count {
			arr := make([]any, count)
			for i := 1; i <= count; i++ {
				arr[i-1] = fromLua(x.RawGetInt(i))
			}
			return arr
		}
		m := make(map[string]any, count)
		keys := make([]string, 0, count)
		x.ForEach(func(k, val glua.LValue) {
			ks := k.String()
			keys = append(keys, ks)
			m[ks] = fromLua(val)
		})
		sort.Strings(keys)
		return m
	default:
		return x.String()
	}
}
