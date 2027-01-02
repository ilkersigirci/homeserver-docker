package plg_backend_local

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalRemove(t *testing.T) {
	t.Setenv("LOCAL_BACKEND_SECRET", "fixture")
	backend := Local{}
	session := map[string]string{"password": "fixture", "non_recursive": "true"}
	sftp, err := backend.Init(session, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "child")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir + "/", file + "/"} {
		if sftp.Rm(path) == nil {
			t.Fatalf("unexpected removal of %s", path)
		}
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatal("child lost")
	}
	if err := sftp.Rm(file); err != nil {
		t.Fatal(err)
	}
	if sftp.Rm(dir) == nil {
		t.Fatal("file removal accepted a directory")
	}
	if err := sftp.Rm(dir + "/"); err != nil {
		t.Fatal(err)
	}

	// Web sessions still support recursive deletion.
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "child"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := backend.Rm(dir); err != nil {
		t.Fatal(err)
	}
}
