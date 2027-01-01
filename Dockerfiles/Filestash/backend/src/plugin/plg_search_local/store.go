package plg_search_local

import (
	"context"
	"database/sql"
	"os"
	"path"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// One WAL per dataset keeps a common query on a small pool independent of
// the size of the archive. Names are immutable within a path. Only a rename
// (delete + insert) changes the external-content trigram index.
const schema = `
CREATE TABLE IF NOT EXISTS names(
	id INTEGER PRIMARY KEY, path TEXT NOT NULL, key TEXT NOT NULL,
	ext TEXT NOT NULL, dir INTEGER NOT NULL, size INTEGER NOT NULL, mtime INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS by_path ON names(path);
CREATE INDEX IF NOT EXISTS by_name ON names(key);
CREATE INDEX IF NOT EXISTS by_ext ON names(ext);
CREATE INDEX IF NOT EXISTS by_type ON names(dir);
CREATE VIRTUAL TABLE IF NOT EXISTS grams USING fts5(
	key, content='names', content_rowid='id', tokenize='trigram case_sensitive 1', columnsize=0
);
CREATE TRIGGER IF NOT EXISTS on_insert AFTER INSERT ON names BEGIN
	INSERT INTO grams(rowid,key) VALUES(new.id,new.key);
END;
CREATE TRIGGER IF NOT EXISTS on_delete AFTER DELETE ON names BEGIN
	INSERT INTO grams(grams,rowid,key) VALUES('delete',old.id,old.key);
END;
CREATE TABLE IF NOT EXISTS scan(completed INTEGER NOT NULL);
`

func (v *volume) open(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file := path.Join(dir, "root.sqlite")
	if v.name != "." {
		file = path.Join(dir, strings.ReplaceAll(v.name, "/", "+")+".sqlite")
	}
	db, err := sql.Open("sqlite3", file+"?_journal_mode=WAL&_busy_timeout=3000&_synchronous=NORMAL&_cache_size=-4096")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(4)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return err
	}
	var scanned int64
	if err = db.QueryRow("SELECT coalesce(max(completed),0) FROM scan").Scan(&scanned); err != nil {
		db.Close()
		return err
	}
	v.db = db
	if scanned == 0 {
		v.mark("pending", 0)
	} else {
		v.mark("cached", scanned)
	}
	return nil
}

type batch struct {
	tx             *sql.Tx
	put, retain    *sql.Stmt
	count, skipped int
}

// A full pass leaves the previous index readable until the commit. A temporary
// ID set avoids a second copy of the paths and rewriting every unchanged row.
func (v *volume) begin(ctx context.Context, full bool) (*batch, error) {
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	b := &batch{tx: tx}
	b.put, err = tx.Prepare(`INSERT INTO names(path,key,ext,dir,size,mtime) VALUES(?,?,?,?,?,?)
	ON CONFLICT(path) DO UPDATE SET ext=excluded.ext,dir=excluded.dir,size=excluded.size,mtime=excluded.mtime
	WHERE (dir,size,mtime) <> (excluded.dir,excluded.size,excluded.mtime)`)
	if err == nil && full {
		// Cap a reusable WAL after checkpointing, including when a reader
		// temporarily prevents the post-scan truncate.
		_, err = tx.Exec(`PRAGMA journal_size_limit=8388608;
	CREATE TEMP TABLE missing(id INTEGER PRIMARY KEY);
	INSERT INTO missing SELECT id FROM names`)
		if err == nil {
			b.retain, err = tx.Prepare("DELETE FROM missing WHERE id=(SELECT id FROM names WHERE path=?)")
		}
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return b, nil
}

func (b *batch) save(rel string, dir bool, size, mtime int64) error {
	key := fold(path.Base(rel))
	ext := ""
	if !dir {
		ext = strings.TrimPrefix(path.Ext(key), ".")
	}
	if _, err := b.put.Exec(rel, key, ext, dir, size, mtime); err != nil {
		return err
	}
	b.count++
	if b.retain != nil {
		_, err := b.retain.Exec(rel)
		return err
	}
	return nil
}

func (b *batch) erase(rel string, tree bool) error {
	if tree {
		if _, err := b.tx.Exec("DELETE FROM names WHERE path>=? AND path<?", rel+"/", rel+"0"); err != nil {
			return err
		}
	}
	_, err := b.tx.Exec("DELETE FROM names WHERE path=?", rel)
	return err
}

func (b *batch) finish() (int64, error) {
	var scanned int64
	if b.retain != nil {
		scanned = time.Now().Unix()
		if _, err := b.tx.Exec("DELETE FROM names WHERE id IN missing; DROP TABLE missing; DELETE FROM scan; INSERT INTO scan VALUES(?)", scanned); err != nil {
			return 0, err
		}
	}
	return scanned, b.tx.Commit()
}
