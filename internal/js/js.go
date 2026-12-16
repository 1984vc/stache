// Package js runs sandboxed JavaScript scripts against a staged store
// transaction. Scripts are scoped to one bucket and only see the host-provided
// fs, sqlite, csv, print, and console globals. No Node APIs, modules, network,
// or arbitrary host filesystem access are exposed.
package js

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/dop251/goja"
)

const (
	defaultTimeout = 5 * time.Second
	maxTimeout     = 15 * time.Second
	maxOutputBytes = 256 * 1024
	maxCallStack   = 512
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

// Run executes a sandboxed JavaScript script against a staged store.Tx
// transaction. If the script errors, times out, or hits a concurrent conflict
// on commit, no changes are written to disk.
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
	vm := goja.New()
	vm.SetMaxCallStackSize(maxCallStack)

	var output bytes.Buffer
	env := &scriptEnv{
		vm:  vm,
		st:  st,
		tx:  tx,
		ctx: runCtx,
		out: &output,
	}
	env.install()

	stop := context.AfterFunc(runCtx, func() {
		vm.Interrupt("script interrupted")
	})
	defer stop()

	// Run as a strict function body so scripts can use `return` to send a
	// JSON-serializable result back to the caller.
	wrapped := `(function(){"use strict";` + code + "\n})()"
	val, err := vm.RunString(wrapped)
	if err != nil {
		res := Result{Output: output.String()}
		if ctxErr := scriptContextErr(runCtx, timeout); ctxErr != nil {
			return res, ctxErr
		}
		return res, err
	}
	if ctxErr := scriptContextErr(runCtx, timeout); ctxErr != nil {
		return Result{Output: output.String()}, ctxErr
	}

	var retVal any
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		retVal, err = jsonSafe(val)
		if err != nil {
			return Result{Output: output.String()}, err
		}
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

func scriptContextErr(ctx context.Context, timeout time.Duration) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("script timed out after %s", timeout)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("script canceled: %w", ctx.Err())
	}
	return nil
}

func jsonSafe(v goja.Value) (any, error) {
	exported := v.Export()
	if exported == nil {
		return nil, nil
	}
	raw, err := json.Marshal(exported)
	if err != nil {
		return nil, fmt.Errorf("script result is not JSON-serializable: %w", err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("script result is not JSON-serializable: %w", err)
	}
	return out, nil
}

type scriptEnv struct {
	vm  *goja.Runtime
	st  *store.Store
	tx  *store.Tx
	ctx context.Context
	out *bytes.Buffer
}

func (e *scriptEnv) fail(err error) goja.Value {
	panic(e.vm.NewGoError(err))
}

func (e *scriptEnv) typeFail(format string, args ...any) goja.Value {
	panic(e.vm.NewTypeError(fmt.Sprintf(format, args...)))
}

func (e *scriptEnv) install() {
	e.vm.Set("print", func(call goja.FunctionCall) goja.Value {
		e.log(call)
		return goja.Undefined()
	})
	console := e.vm.NewObject()
	logFn := func(call goja.FunctionCall) goja.Value {
		e.log(call)
		return goja.Undefined()
	}
	for _, name := range []string{"log", "info", "warn", "error", "debug"} {
		_ = console.Set(name, logFn)
	}
	e.vm.Set("console", console)
	e.installFS()
	e.installSQLite()
	e.installCSV()
}

func (e *scriptEnv) log(call goja.FunctionCall) {
	parts := make([]string, 0, len(call.Arguments))
	for _, v := range call.Arguments {
		parts = append(parts, formatValue(v))
	}
	line := strings.Join(parts, " ") + "\n"
	if e.out.Len()+len(line) <= maxOutputBytes {
		e.out.WriteString(line)
	}
}

func formatValue(v goja.Value) string {
	if goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	exp := v.Export()
	switch x := exp.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case nil:
		return "null"
	case map[string]any, []any:
		if b, err := json.Marshal(x); err == nil {
			return string(b)
		}
		return v.String()
	default:
		return v.String()
	}
}

func (e *scriptEnv) argValue(call goja.FunctionCall, idx int, name string) goja.Value {
	v := call.Argument(idx)
	if goja.IsUndefined(v) || goja.IsNull(v) {
		e.typeFail("%s is required", name)
	}
	return v
}

func (e *scriptEnv) strArg(call goja.FunctionCall, idx int, name string) string {
	v := e.argValue(call, idx, name)
	s, ok := v.Export().(string)
	if !ok {
		e.typeFail("%s must be a string", name)
	}
	return s
}

func (e *scriptEnv) optStrArg(call goja.FunctionCall, idx int, def, name string) string {
	v := call.Argument(idx)
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return def
	}
	s, ok := v.Export().(string)
	if !ok {
		e.typeFail("%s must be a string", name)
	}
	return s
}

func (e *scriptEnv) boolArg(call goja.FunctionCall, idx int, def bool, name string) bool {
	v := call.Argument(idx)
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return def
	}
	b, ok := v.Export().(bool)
	if !ok {
		e.typeFail("%s must be a boolean", name)
	}
	return b
}

func (e *scriptEnv) installFS() {
	mod := e.vm.NewObject()

	_ = mod.Set("read", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		data, err := e.tx.ReadFile(p)
		if err != nil {
			return e.fail(err)
		}
		return e.vm.ToValue(string(data))
	})

	_ = mod.Set("write", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		content := e.strArg(call, 1, "content")
		if err := e.tx.WriteFile(p, []byte(content)); err != nil {
			return e.fail(err)
		}
		return e.vm.ToValue(true)
	})

	_ = mod.Set("delete", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		if err := e.tx.Delete(p); err != nil {
			return e.fail(err)
		}
		return e.vm.ToValue(true)
	})

	_ = mod.Set("mkdir", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		if err := e.tx.MkdirAll(p); err != nil {
			return e.fail(err)
		}
		return e.vm.ToValue(true)
	})

	_ = mod.Set("exists", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		if _, err := e.tx.ReadFile(p); err == nil {
			return e.vm.ToValue(true)
		}
		rel, err := store.CleanPath(p, true)
		if err != nil {
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(e.st.IsDir(rel))
	})

	_ = mod.Set("list", func(call goja.FunctionCall) goja.Value {
		p := e.optStrArg(call, 0, "/", "path")
		entries, err := e.st.List(p)
		if err != nil {
			return e.fail(err)
		}
		out := make([]any, 0, len(entries))
		for _, entry := range entries {
			out = append(out, map[string]any{
				"name": entry.Name,
				"path": "/" + entry.Path,
				"type": entry.Type,
				"size": entry.Size,
			})
		}
		return toJS(e.vm, out)
	})

	_ = mod.Set("stat", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		info, err := e.st.Stat(p)
		if err != nil {
			return e.fail(err)
		}
		return toJS(e.vm, map[string]any{
			"name":   info.Name,
			"path":   info.Path,
			"type":   info.Type,
			"size":   info.Size,
			"sha256": info.SHA256,
		})
	})

	e.vm.Set("fs", mod)
}

func (e *scriptEnv) sqlParamsArg(call goja.FunctionCall, idx int) []any {
	v := call.Argument(idx)
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	arr, ok := v.Export().([]any)
	if !ok {
		e.typeFail("params must be an array")
	}
	out := make([]any, len(arr))
	for i, item := range arr {
		switch x := item.(type) {
		case nil:
			out[i] = nil
		case bool:
			if x {
				out[i] = int64(1)
			} else {
				out[i] = int64(0)
			}
		case string:
			out[i] = x
		case int:
			out[i] = int64(x)
		case int64:
			out[i] = x
		case float64:
			out[i] = x
		default:
			e.typeFail("params[%d] must be null, boolean, number, or string", i)
		}
	}
	return out
}

func (e *scriptEnv) installSQLite() {
	mod := e.vm.NewObject()

	_ = mod.Set("query", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		sqlText := e.strArg(call, 1, "sql")
		params := e.sqlParamsArg(call, 2)
		data, err := e.tx.ReadFile(p)
		if err != nil {
			return e.fail(err)
		}
		res, err := sqlitefs.QueryBytes(e.ctx, data, sqlText, params, 500)
		if err != nil {
			return e.fail(err)
		}
		rows := make([]any, len(res.Rows))
		for i, row := range res.Rows {
			r := make([]any, len(row))
			copy(r, row)
			rows[i] = r
		}
		columns := make([]any, len(res.Columns))
		for i, c := range res.Columns {
			columns[i] = c
		}
		return toJS(e.vm, map[string]any{
			"columns":   columns,
			"rows":      rows,
			"rowCount":  res.RowCount,
			"truncated": res.Truncated,
		})
	})

	_ = mod.Set("exec", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		sqlText := e.strArg(call, 1, "sql")
		params := e.sqlParamsArg(call, 2)
		opts := sqliteOptionsArg(call.Argument(3))
		data, err := e.tx.ReadFile(p)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return e.fail(err)
		}
		updated, res, err := sqlitefs.ExecBytesWithOptions(e.ctx, data, sqlText, params, opts)
		if err != nil {
			return e.fail(err)
		}
		if err := e.tx.WriteFile(p, updated); err != nil {
			return e.fail(err)
		}
		out := map[string]any{
			"sha256":          res.SHA256,
			"size":            res.Size,
			"rowsAffected":    res.RowsAffected,
			"lastInsertRowid": res.LastInsertRowID,
		}
		if len(res.Columns) > 0 {
			out["columns"] = res.Columns
			out["rows"] = rowsToJS(res.Rows)
			out["rowCount"] = res.RowCount
			out["truncated"] = res.Truncated
		}
		return toJS(e.vm, out)
	})

	_ = mod.Set("batch", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		stmtsVal := e.argValue(call, 1, "statements")
		arr, ok := stmtsVal.Export().([]any)
		if !ok {
			e.typeFail("statements must be an array")
		}
		stmts := make([]sqlitefs.Statement, 0, len(arr))
		for i, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				e.typeFail("statements[%d] must be an object", i)
			}
			sqlVal, ok := obj["sql"].(string)
			if !ok || strings.TrimSpace(sqlVal) == "" {
				e.typeFail("statements[%d].sql must be a non-empty string", i)
			}
			var params []any
			if rawParams, exists := obj["params"]; exists && rawParams != nil {
				parr, ok := rawParams.([]any)
				if !ok {
					e.typeFail("statements[%d].params must be an array", i)
				}
				converted, convErr := convertSQLParams(parr)
				if convErr != nil {
					e.typeFail("statements[%d].params: %v", i, convErr)
				}
				params = converted
			}
			stmts = append(stmts, sqlitefs.Statement{SQL: sqlVal, Params: params})
		}
		opts := sqliteOptionsArg(call.Argument(2))
		data, err := e.tx.ReadFile(p)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return e.fail(err)
		}
		updated, res, err := sqlitefs.BatchBytes(e.ctx, data, stmts, opts)
		if err != nil {
			return e.fail(err)
		}
		if err := e.tx.WriteFile(p, updated); err != nil {
			return e.fail(err)
		}
		results := make([]any, len(res.Statements))
		for i, st := range res.Statements {
			m := map[string]any{
				"rowsAffected":    st.RowsAffected,
				"lastInsertRowid": st.LastInsertRowID,
			}
			if len(st.Columns) > 0 {
				m["columns"] = st.Columns
				m["rows"] = rowsToJS(st.Rows)
				m["rowCount"] = st.RowCount
				m["truncated"] = st.Truncated
			}
			results[i] = m
		}
		return toJS(e.vm, map[string]any{
			"sha256":     res.SHA256,
			"size":       res.Size,
			"statements": results,
		})
	})

	_ = mod.Set("tables", func(call goja.FunctionCall) goja.Value {
		p := e.strArg(call, 0, "path")
		data, err := e.tx.ReadFile(p)
		if err != nil {
			return e.fail(err)
		}
		res, err := sqlitefs.QueryBytes(e.ctx, data,
			"SELECT name, type FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name", nil, 1000)
		if err != nil {
			return e.fail(err)
		}
		tables := make([]any, len(res.Rows))
		for i, row := range res.Rows {
			tables[i] = fmt.Sprint(row[0])
		}
		return toJS(e.vm, tables)
	})

	e.vm.Set("sqlite", mod)
}

func convertSQLParams(arr []any) ([]any, error) {
	out := make([]any, len(arr))
	for i, item := range arr {
		switch x := item.(type) {
		case nil:
			out[i] = nil
		case bool:
			if x {
				out[i] = int64(1)
			} else {
				out[i] = int64(0)
			}
		case string:
			out[i] = x
		case int:
			out[i] = int64(x)
		case int64:
			out[i] = x
		case float64:
			out[i] = x
		default:
			return nil, fmt.Errorf("params[%d] must be null, boolean, number, or string", i)
		}
	}
	return out, nil
}

func rowsToJS(rows [][]any) []any {
	out := make([]any, len(rows))
	for i, row := range rows {
		r := make([]any, len(row))
		copy(r, row)
		out[i] = r
	}
	return out
}

func sqliteOptionsArg(v goja.Value) sqlitefs.ExecOptions {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return sqlitefs.ExecOptions{}
	}
	obj, ok := v.Export().(map[string]any)
	if !ok {
		return sqlitefs.ExecOptions{}
	}
	var opts sqlitefs.ExecOptions
	if fk, exists := obj["foreign_keys"]; exists {
		if b, ok := fk.(bool); ok {
			opts.ForeignKeys = &b
		}
	}
	return opts
}

func (e *scriptEnv) installCSV() {
	mod := e.vm.NewObject()

	_ = mod.Set("parse", func(call goja.FunctionCall) goja.Value {
		raw := e.strArg(call, 0, "text")
		hasHeader := e.boolArg(call, 1, false, "hasHeader")
		r := csv.NewReader(strings.NewReader(raw))
		r.FieldsPerRecord = -1
		records, err := r.ReadAll()
		if err != nil {
			return e.fail(err)
		}
		if hasHeader && len(records) > 0 {
			headers := records[0]
			rows := make([]any, 0, len(records)-1)
			for _, rec := range records[1:] {
				row := make(map[string]any, len(headers))
				for c, h := range headers {
					cell := ""
					if c < len(rec) {
						cell = rec[c]
					}
					row[h] = cell
				}
				rows = append(rows, row)
			}
			return toJS(e.vm, rows)
		}
		rows := make([]any, 0, len(records))
		for _, rec := range records {
			row := make([]any, len(rec))
			for c, cell := range rec {
				row[c] = cell
			}
			rows = append(rows, row)
		}
		return toJS(e.vm, rows)
	})

	_ = mod.Set("stringify", func(call goja.FunctionCall) goja.Value {
		rowsVal := e.argValue(call, 0, "rows")
		rows, ok := rowsVal.Export().([]any)
		if !ok {
			e.typeFail("rows must be an array")
		}
		var headers []string
		hv := call.Argument(1)
		if !goja.IsUndefined(hv) && !goja.IsNull(hv) {
			harr, ok := hv.Export().([]any)
			if !ok {
				e.typeFail("headers must be an array")
			}
			headers = make([]string, len(harr))
			for i, h := range harr {
				s, ok := h.(string)
				if !ok {
					e.typeFail("headers[%d] must be a string", i)
				}
				headers[i] = s
			}
		}
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		if len(headers) > 0 {
			if err := w.Write(headers); err != nil {
				return e.fail(err)
			}
			for i, rawRow := range rows {
				row, ok := rawRow.(map[string]any)
				if !ok {
					e.typeFail("rows[%d] must be an object when headers are provided", i)
				}
				rec := make([]string, len(headers))
				for c, h := range headers {
					val, exists := row[h]
					if !exists || val == nil {
						rec[c] = ""
						continue
					}
					s, err := csvCellString(val)
					if err != nil {
						return e.fail(fmt.Errorf("rows[%d].%s: %w", i, h, err))
					}
					rec[c] = s
				}
				if err := w.Write(rec); err != nil {
					return e.fail(err)
				}
			}
		} else {
			for i, rawRow := range rows {
				row, ok := rawRow.([]any)
				if !ok {
					e.typeFail("rows[%d] must be an array", i)
				}
				rec := make([]string, len(row))
				for c, val := range row {
					if val == nil {
						rec[c] = ""
						continue
					}
					s, err := csvCellString(val)
					if err != nil {
						return e.fail(fmt.Errorf("rows[%d][%d]: %w", i, c, err))
					}
					rec[c] = s
				}
				if err := w.Write(rec); err != nil {
					return e.fail(err)
				}
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return e.fail(err)
		}
		return e.vm.ToValue(buf.String())
	})

	e.vm.Set("csv", mod)
}

func csvCellString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	case nil:
		return "", nil
	default:
		return "", fmt.Errorf("unsupported value type %T", v)
	}
}

func toJS(vm *goja.Runtime, v any) goja.Value {
	switch x := v.(type) {
	case nil:
		return goja.Null()
	case bool, string, int, int64, float64:
		return vm.ToValue(x)
	case []string:
		arr := vm.NewArray()
		for i, item := range x {
			_ = arr.Set(strconv.Itoa(i), vm.ToValue(item))
		}
		_ = arr.Set("length", len(x))
		return arr
	case []any:
		arr := vm.NewArray()
		for i, item := range x {
			_ = arr.Set(strconv.Itoa(i), toJS(vm, item))
		}
		_ = arr.Set("length", len(x))
		return arr
	case map[string]any:
		obj := vm.NewObject()
		for k, val := range x {
			_ = obj.Set(k, toJS(vm, val))
		}
		return obj
	default:
		return vm.ToValue(fmt.Sprint(x))
	}
}
