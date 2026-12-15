# Filesystem and staches

stache is an admin filesystem stored in R2, with sharing layered on top.

## Model

- **Root `/` is the bucket.** Directories nest to any depth; files live inside
  them. Every admin has full read/write/delete access to the whole tree. There
  are no per-admin ACLs or personal directories.
- **A stache is a shared directory.** Sharing any directory attaches a `share`
  binding (slug, title, entry, kind, access, state, CSP). The directory's
  **entire subtree** — files and nested directories — becomes available at
  `/s/<slug>/` to whoever the share grants access to.
- **One stache level, no nested staches.** A descendant of a shared directory
  cannot be shared separately; nested directories are ordinary folders inside
  that stache. A directory whose ancestor/descendant is already shared cannot
  be shared (409 `nested_share`).
- **Access is uniform inside a share.** The share's access rule applies to all
  descendants; there are no per-subdirectory permissions. State writes are a
  separate grant (`state.write`).
- **Moving a shared directory** updates the share's stored path; its slug and
  public URL stay the same. Unsharing removes the public view but leaves the
  files in the filesystem.

## R2 layout

```text
fs/dirs/<path>/meta.json    directory markers (supports empty dirs)
fs/files/<path>             file bytes (httpMetadata contentType, customMetadata sha256/generated)
fs/shares/<slug>.json       share bindings on directories
```

Markdown sources also have a rendered sibling `.html` file (marked generated
and hidden from `ls`/`glob`). Legacy space-scoped stashes (`stashes/<name>/latest.json`)
remain readable for old data but new work uses the filesystem.

## API (admin-only except public stache reads)

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/fs/list?path=/dir` | List entries of a directory |
| `GET` | `/api/fs/stat?path=/x` | File/directory metadata and share status |
| `GET`/`PUT` | `/api/fs/file?path=/x` | Read/stream or write a file |
| `POST` | `/api/fs/dir` | Create directory `{path}` with parents |
| `POST` | `/api/fs/move` | Move/rename `{from,to}` |
| `POST` | `/api/fs/copy` | Copy `{from,to,recursive}` |
| `DELETE` | `/api/fs?path=/x&recursive=1` | Delete file or directory subtree |
| `GET` | `/api/shares` | List shares |
| `POST` | `/api/shares` | Create/update a share on `{path,...}` |
| `GET`/`PATCH`/`DELETE` | `/api/shares/:slug` | Read/update/unshare a stache |

Public stache serving remains `/s/<slug>/...`; state remains
`/api/stashes/<slug>/state`; versions/comments resolve the shared directory via
its slug.

## Agent tools (MCP and CLI)

- Filesystem: `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`, `read_file`,
  `write_file`, `edit_file`, `glob_files`, `grep_files`, `query_csv`,
  `edit_csv` — absolute paths from `/`.
- Shares/apps: `share_directory`, `update_share`, `get_share`, `list_shares`,
  `unshare_directory`; state/comments/versions tools accept a share slug or
  shared directory path.
- CLI mirrors the same operations: `stache ls|stat|mkdir|mv|cp|rm|put|cat`,
  `stache share|shares|unshare`, `stache state`.

## Example: build and publish an app

```bash
stache mkdir /apps/tool
stache put ./tool/index.html /apps/tool/index.html
stache put ./tool/app.js /apps/tool/app.js
stache share /apps/tool --slug tool --title "Tool" --kind app --entry index.html --public
# → https://stache.example.com/s/tool/
```
