package migrate

import (
	"strings"
	"testing"
	"testing/fstest"

	"newmill-platform/server/migrations"
)

func TestFromFSOrdersAndPairs(t *testing.T) {
	fsys := fstest.MapFS{
		"0010_tenth.up.sql":    &fstest.MapFile{Data: []byte("SELECT 10;")},
		"0002_second.down.sql": &fstest.MapFile{Data: []byte("DROP TABLE second;")},
		"0001_first.up.sql":    &fstest.MapFile{Data: []byte("CREATE TABLE first (id int);")},
		"0010_tenth.down.sql":  &fstest.MapFile{Data: []byte("SELECT 10;")},
		"0002_second.up.sql":   &fstest.MapFile{Data: []byte("CREATE TABLE second (id int);")},
		"0001_first.down.sql":  &fstest.MapFile{Data: []byte("DROP TABLE first;")},
	}
	got, err := FromFS(fsys)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	wantVersions := []int64{1, 2, 10}
	wantNames := []string{"first", "second", "tenth"}
	if len(got) != len(wantVersions) {
		t.Fatalf("got %d migrations, want %d", len(got), len(wantVersions))
	}
	for i, mig := range got {
		if mig.Version != wantVersions[i] || mig.Name != wantNames[i] {
			t.Errorf("migration %d is %d_%s, want %d_%s", i, mig.Version, mig.Name, wantVersions[i], wantNames[i])
		}
	}
	if got[0].UpSQL != "CREATE TABLE first (id int);" {
		t.Errorf("first up SQL = %q", got[0].UpSQL)
	}
	if got[0].DownSQL != "DROP TABLE first;" {
		t.Errorf("first down SQL = %q", got[0].DownSQL)
	}
}

func TestFromFSRejectsMissingDownFile(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.up.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	if _, err := FromFS(fsys); err == nil || !strings.Contains(err.Error(), "down") {
		t.Errorf("FromFS err = %v, want missing down file", err)
	}
}

func TestFromFSRejectsMissingUpFile(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.down.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	if _, err := FromFS(fsys); err == nil || !strings.Contains(err.Error(), "up") {
		t.Errorf("FromFS err = %v, want missing up file", err)
	}
}

func TestFromFSRejectsMismatchedNames(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.up.sql":    &fstest.MapFile{Data: []byte("SELECT 1;")},
		"0001_second.down.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	if _, err := FromFS(fsys); err == nil || !strings.Contains(err.Error(), "named") {
		t.Errorf("FromFS err = %v, want mismatched names", err)
	}
}

func TestFromFSRejectsDuplicateUpFile(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.up.sql":    &fstest.MapFile{Data: []byte("SELECT 1;")},
		"0001_first.down.sql":  &fstest.MapFile{Data: []byte("SELECT 1;")},
		"00001_first.up.sql":   &fstest.MapFile{Data: []byte("SELECT 2;")},
		"00001_first.down.sql": &fstest.MapFile{Data: []byte("SELECT 2;")},
	}
	if _, err := FromFS(fsys); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("FromFS err = %v, want duplicate file for one version", err)
	}
}

func TestFromFSRejectsUnexpectedFileName(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_first.up.sql":   &fstest.MapFile{Data: []byte("SELECT 1;")},
		"0001_first.down.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
		"notes.txt":           &fstest.MapFile{Data: []byte("hello")},
	}
	if _, err := FromFS(fsys); err == nil || !strings.Contains(err.Error(), "notes.txt") {
		t.Errorf("FromFS err = %v, want unexpected file name", err)
	}
}

func TestFromFSRejectsEmptySet(t *testing.T) {
	if _, err := FromFS(fstest.MapFS{}); err == nil || !strings.Contains(err.Error(), "no migrations") {
		t.Errorf("FromFS err = %v, want no migrations found", err)
	}
}

func TestEmbeddedMigrationsAreValid(t *testing.T) {
	got, err := FromFS(migrations.FS)
	if err != nil {
		t.Fatalf("FromFS(migrations.FS): %v", err)
	}
	if len(got) == 0 {
		t.Fatal("embedded migration set is empty")
	}
	prev := int64(0)
	for _, mig := range got {
		if mig.Version <= prev {
			t.Errorf("version %d does not follow %d", mig.Version, prev)
		}
		if mig.Name == "" {
			t.Errorf("version %d has an empty name", mig.Version)
		}
		if strings.TrimSpace(mig.UpSQL) == "" {
			t.Errorf("version %d (%s) has empty up SQL", mig.Version, mig.Name)
		}
		if strings.TrimSpace(mig.DownSQL) == "" {
			t.Errorf("version %d (%s) has empty down SQL", mig.Version, mig.Name)
		}
		prev = mig.Version
	}
}
