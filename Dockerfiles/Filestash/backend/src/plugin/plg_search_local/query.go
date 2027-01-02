package plg_search_local

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	. "github.com/mickael-kerjean/filestash/server/common"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func fold(s string) string {
	return strings.ReplaceAll(norm.NFC.String(cases.Fold().String(s)), "i\u0307", "i")
}

const (
	exact = iota
	prefix
	contains
	pageSize = 50
)

// Seek within each match class and dataset. A common extension never needs
// a global sort or OFFSET; the next request resumes at the last returned row.
type position struct {
	Phase, Volume int
	Key           string
	ID            int64
}

type filter struct {
	text, ext, kind string
	terms           []string
	hide            bool
}

func parse(text string, hide bool) filter {
	f := filter{hide: hide, text: fold(strings.TrimSpace(text))}
	for _, term := range strings.Fields(f.text) {
		switch {
		case strings.HasPrefix(term, "ext:") && len(term) > 4:
			f.ext = strings.TrimPrefix(term[4:], ".")
		case term == "type:folder" || term == "type:file":
			f.kind = term[5:]
		default:
			f.terms = append(f.terms, term)
		}
	}
	if f.ext != "" || f.kind != "" {
		f.text = strings.Join(f.terms, " ")
	}
	return f
}

// A common term can match millions of names outside the requested folder
// or filter. Probe a bounded index range before choosing the query plan.
type subtree struct {
	lo, hi string
	index  string
	probed bool
}

func (r *subtree) probe(ctx context.Context, v *volume, f filter) error {
	r.probed = true
	// Bound the cost of the probe itself, particularly for root queries
	// spanning multiple datasets. Never count the whole matching set.
	var small bool
	var err error
	if f.text != "" && f.ext != "" {
		err = v.db.QueryRowContext(ctx, `SELECT NOT EXISTS(
			SELECT 1 FROM names WHERE ext=? LIMIT 1 OFFSET 2048)`, f.ext).Scan(&small)
		if small {
			r.index = "by_ext"
		}
	} else if f.text != "" && f.kind == "folder" {
		err = v.db.QueryRowContext(ctx, `SELECT NOT EXISTS(
			SELECT 1 FROM names WHERE dir=1 LIMIT 1 OFFSET 2048)`).Scan(&small)
		if small {
			r.index = "by_type"
		}
	}
	if err == nil && r.index == "" && r.lo != "" {
		err = v.db.QueryRowContext(ctx, `SELECT NOT EXISTS(
			SELECT 1 FROM names WHERE path>=? AND path<? LIMIT 1 OFFSET 8192)`, r.lo, r.hi).Scan(&small)
		if small {
			r.index = "by_path"
		}
	}
	return err
}

func page(ctx context.Context, volumes []*volume, base, text, cursor string, hide bool) ([]IFile, string, error) {
	files := make([]IFile, 0, pageSize)
	if len(text) > 1024 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) || len(cursor) > 4096 {
		return nil, "", ErrNotValid
	}
	f := parse(text, hide)
	if len(f.terms) > 32 {
		return nil, "", ErrNotValid
	}
	if f.text == "" && f.ext == "" && f.kind == "" {
		return files, "", nil
	}
	var start, last position
	if cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(b, &start) != nil || start.Phase < 0 || start.Phase > contains ||
			start.Volume < 0 || start.Volume >= len(volumes) || start.ID <= 0 {
			return nil, "", ErrNotValid
		}
	}
	scopes := make([]subtree, len(volumes))
	for i, v := range volumes {
		if v == nil {
			continue
		}
		if rel, ok := strings.CutPrefix(base, v.root+"/"); ok && rel != "" {
			scopes[i] = subtree{lo: rel, hi: strings.TrimSuffix(rel, "/") + "0"}
		}
	}
	for phase := start.Phase; phase <= contains; phase++ {
		if phase != contains && f.text == "" {
			continue
		}
		if phase == contains && f.text != "" && utf8.RuneCountInString(f.text) < 3 {
			continue
		}
		for i, v := range volumes {
			if v == nil || phase == start.Phase && i < start.Volume {
				continue
			}
			pos := position{Phase: phase, Volume: i}
			if phase == start.Phase && i == start.Volume {
				pos = start
			}
			// Exact matches always use by_name. Probe a dataset only if
			// this page reaches its prefix or substring results.
			scope := &scopes[i]
			if phase != exact && !scope.probed {
				if err := scope.probe(ctx, v, f); err != nil {
					return nil, "", err
				}
			}
			query, args := f.statement(*scope, pos, pageSize+1-len(files))
			rows, err := v.db.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, "", err
			}
			for rows.Next() {
				if len(files) == pageSize {
					rows.Close()
					b, _ := json.Marshal(last)
					return files, base64.RawURLEncoding.EncodeToString(b), nil
				}
				var file File
				var dir bool
				if err := rows.Scan(&pos.ID, &pos.Key, &file.FPath, &dir, &file.FSize, &file.FTime); err != nil {
					rows.Close()
					return nil, "", err
				}
				// FileSearch preserves the numeric timestamp. The browser, like ls, expects milliseconds.
				file.FTime *= 1000
				file.FName = path.Base(file.FPath)
				file.FPath = v.root + "/" + file.FPath
				file.FType = "file"
				if dir {
					file.FType = "directory"
					file.FPath += "/"
				}
				files = append(files, file)
				last = pos
			}
			if err := rows.Err(); err != nil {
				return nil, "", err
			}
		}
	}
	return files, "", nil
}

func (f filter) statement(scope subtree, pos position, limit int) (string, []any) {
	// U+10FFFF is valid in Linux filenames. The byte FF is strictly above
	// every valid UTF-8 continuation in SQLite's BINARY collation.
	upper := f.text + "\xff"
	from, order := "names", "id"
	var where []string
	var args []any
	add := func(expr string, values ...any) { where = append(where, expr); args = append(args, values...) }
	if scope.lo != "" {
		add("path>=? AND path<?", scope.lo, scope.hi)
	}
	if scope.index != "" {
		from += " INDEXED BY " + scope.index
	} else if pos.Phase != contains {
		from += " INDEXED BY by_name"
	}
	if f.hide {
		// Ignore dot directories below the search root, including when
		// the user has deliberately opened a hidden folder.
		add("instr('/' || substr(names.path, length(?) + 1), '/.') = 0", scope.lo)
	}
	if f.kind != "" {
		add("dir=?", f.kind == "folder")
	}
	if f.ext != "" {
		add("ext=?", f.ext)
	}
	switch pos.Phase {
	case exact:
		add("key=? AND id>?", f.text, pos.ID)
	case prefix:
		add("key>? AND key<?", f.text, upper)
		if pos.ID != 0 {
			add("(key,id)>(?,?)", pos.Key, pos.ID)
		}
		order = "key,id"
	case contains:
		if f.text != "" {
			// Quote every token. MATCH never receives user-supplied operators.
			// Short terms can refine a trigram hit without scanning the table.
			long := false
			for _, t := range f.terms {
				long = long || utf8.RuneCountInString(t) >= 3
			}
			terms := f.terms
			if !long {
				terms = []string{f.text}
			}
			var match []string
			for _, t := range terms {
				if scope.index == "" && utf8.RuneCountInString(t) >= 3 {
					match = append(match, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
				} else {
					add("instr(names.key,?)>0", t)
				}
			}
			if scope.index != "" {
				add("id>?", pos.ID)
			} else {
				from = "grams CROSS JOIN names ON id=grams.rowid"
				add("grams MATCH ? AND grams.rowid>?", strings.Join(match, " AND "), pos.ID)
				order = "grams.rowid"
			}
			add("(names.key<? OR names.key>=?)", f.text, upper)
		} else {
			add("id>?", pos.ID)
		}
	}
	args = append(args, limit)
	return "SELECT id,names.key,path,dir,size,mtime FROM " + from + " WHERE " + strings.Join(where, " AND ") + " ORDER BY " + order + " LIMIT ?", args
}
