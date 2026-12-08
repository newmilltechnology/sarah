package migrate

import (
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"newmill-platform/server/migrations"
)

// mapFS builds a file system out of file name and file content pairs.
func mapFS(pairs ...string) fstest.MapFS {
	if len(pairs)%2 != 0 {
		panic("mapFS wants name and content pairs")
	}
	fsys := fstest.MapFS{}
	for i := 0; i < len(pairs); i += 2 {
		fsys[pairs[i]] = &fstest.MapFile{Data: []byte(pairs[i+1])}
	}
	return fsys
}

// synthPair returns a file system holding the up and down files of one
// synthetic migration.
func synthPair(version int64, name string) fstest.MapFS {
	file := fmt.Sprintf("%04d_%s", version, name)
	return mapFS(
		file+".up.sql", "SYNTH up "+name,
		file+".down.sql", "SYNTH down "+name,
	)
}

func unionFS(sets ...fstest.MapFS) fstest.MapFS {
	merged := fstest.MapFS{}
	for _, set := range sets {
		for name, file := range set {
			merged[name] = file
		}
	}
	return merged
}

func TestMergeGivesUnionOrderedByVersion(t *testing.T) {
	core := unionFS(synthPair(1, "first"), synthPair(2, "second"))
	mod := synthPair(1001, "clientrecord")
	merged, err := Merge(core, mod)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	got, err := FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS(merged): %v", err)
	}
	wantVersions := []int64{1, 2, 1001}
	wantNames := []string{"first", "second", "clientrecord"}
	if len(got) != len(wantVersions) {
		t.Fatalf("got %d migrations, want %d", len(got), len(wantVersions))
	}
	for i, mig := range got {
		if mig.Version != wantVersions[i] || mig.Name != wantNames[i] {
			t.Errorf("migration %d is %d_%s, want %d_%s", i, mig.Version, mig.Name, wantVersions[i], wantNames[i])
		}
	}
	if got[0].UpSQL != "SYNTH up first" || got[0].DownSQL != "SYNTH down first" {
		t.Errorf("first pair = %q / %q", got[0].UpSQL, got[0].DownSQL)
	}
	if got[2].UpSQL != "SYNTH up clientrecord" {
		t.Errorf("clientrecord up SQL = %q", got[2].UpSQL)
	}
}

func TestMergeRejectsDuplicateFileName(t *testing.T) {
	duplicate := "0001_first.up.sql"
	secret := "SYNTH left up content"
	left := mapFS(
		duplicate, secret,
		"0001_first.down.sql", "SYNTH left down content",
	)
	right := mapFS(duplicate, "SYNTH right up content")
	_, err := Merge(left, right)
	if err == nil {
		t.Fatalf("Merge accepted two file systems holding %s", duplicate)
	}
	if !strings.Contains(err.Error(), duplicate) {
		t.Errorf("Merge err = %v, want it to name the file", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("Merge err = %v, want no file content", err)
	}
}

func TestMergeRejectsSameVersionInTwoInputs(t *testing.T) {
	left := mapFS(
		"0003_a.up.sql", "SYNTH left up content",
		"0003_a.down.sql", "SYNTH left down content",
	)
	right := mapFS("0003_b.up.sql", "SYNTH right up content")
	_, err := Merge(left, right)
	if err == nil {
		t.Fatal("Merge accepted version 3 held by two file systems")
	}
	if !strings.Contains(err.Error(), "0003_a.") || !strings.Contains(err.Error(), "0003_b.up.sql") {
		t.Errorf("Merge err = %v, want it to name both files", err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Errorf("Merge err = %v, want it to name version 3", err)
	}
	if strings.Contains(err.Error(), "SYNTH right up content") {
		t.Errorf("Merge err = %v, want no file content", err)
	}
}

func TestMergeCoreWithModuleOrdersCoreThenModule(t *testing.T) {
	mod := unionFS(synthPair(1001, "client_profile"), synthPair(1002, "client_notes"))
	merged, err := Merge(migrations.FS, mod)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	got, err := FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS(merged): %v", err)
	}
	wantVersions := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 1001, 1002}
	if len(got) != len(wantVersions) {
		t.Fatalf("got %d migrations, want %d", len(got), len(wantVersions))
	}
	for i, mig := range got {
		if mig.Version != wantVersions[i] {
			t.Errorf("migration %d is version %d, want %d", i, mig.Version, wantVersions[i])
		}
	}
	wantNames := []string{"tenants", "users", "care_team", "sessions", "audit_log", "grants", "session_mfa", "server_state", "care_team_keys", "audit_outbox", "user_keys", "user_invites", "clinic_settings", "property_roles", "uploads", "uploads_erased", "resident_codes", "resident_sessions", "uploads_server_made", "customer_signin", "suite_roles", "client_profile", "client_notes"}
	for i, want := range wantNames {
		if got[i].Name != want {
			t.Errorf("migration %d is named %q, want %q", i, got[i].Name, want)
		}
	}
}

func TestMergeRejectsNoInputs(t *testing.T) {
	if _, err := Merge(); err == nil || !strings.Contains(err.Error(), "nothing to merge") {
		t.Errorf("Merge() err = %v, want nothing to merge", err)
	}
}

func TestMergeOfOneFSMatchesFromFS(t *testing.T) {
	fsys := unionFS(synthPair(1, "first"), synthPair(5, "fifth"), synthPair(10, "tenth"))
	direct, err := FromFS(fsys)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	merged, err := Merge(fsys)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	viaMerge, err := FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS(merged): %v", err)
	}
	if !reflect.DeepEqual(direct, viaMerge) {
		t.Errorf("FromFS(Merge(fsys)) = %+v, want %+v", viaMerge, direct)
	}
}

func TestMergeIgnoresSubdirectories(t *testing.T) {
	fsys := mapFS(
		"0001_first.up.sql", "SYNTH up",
		"0001_first.down.sql", "SYNTH down",
		"old/0001_first.up.sql", "SYNTH old up",
		"old/0001_first.down.sql", "SYNTH old down",
		"old/0009_ninth.up.sql", "SYNTH old up",
		"old/0009_ninth.down.sql", "SYNTH old down",
	)
	merged, err := Merge(fsys, synthPair(1001, "module"))
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	entries, err := fs.ReadDir(merged, ".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			t.Errorf("merged file system lists directory %q", entry.Name())
			continue
		}
		names = append(names, entry.Name())
	}
	want := []string{"0001_first.down.sql", "0001_first.up.sql", "1001_module.down.sql", "1001_module.up.sql"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("merged file system holds %v, want %v", names, want)
	}
	if _, err := FromFS(merged); err != nil {
		t.Errorf("FromFS(merged): %v", err)
	}
}

func TestMergedFSIsReadOnlyAndReadable(t *testing.T) {
	merged, err := Merge(synthPair(1, "first"))
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if _, err := merged.Open("missing.up.sql"); err == nil {
		t.Error("Open of an absent file succeeded")
	} else if !strings.Contains(err.Error(), "file does not exist") {
		t.Errorf("Open err = %v, want file does not exist", err)
	}
	if _, err := merged.Open(".."); err == nil {
		t.Error("Open of an invalid path succeeded")
	}
	dir, err := merged.Open(".")
	if err != nil {
		t.Fatalf("Open(.): %v", err)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		t.Fatalf("Stat(.): %v", err)
	}
	if !info.IsDir() {
		t.Errorf("Stat(.) mode = %v, want a directory", info.Mode())
	}
	readDir, ok := dir.(fs.ReadDirFile)
	if !ok {
		t.Fatalf("Open(.) gave %T, want a directory that can be listed", dir)
	}
	entries, err := readDir.ReadDir(-1)
	if err != nil {
		t.Fatalf("ReadDir(-1): %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("ReadDir(-1) gave %d entries, want 2", len(entries))
	}
	if _, err := readDir.ReadDir(1); err == nil {
		t.Error("ReadDir past the end of the directory returned no error")
	}
	file, err := merged.Open("0001_first.up.sql")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer file.Close()
	fileInfo, err := file.Stat()
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if fileInfo.Mode() != 0o444 || fileInfo.IsDir() {
		t.Errorf("file mode = %v, want a read-only regular file", fileInfo.Mode())
	}
	if fileInfo.Size() != int64(len("SYNTH up first")) {
		t.Errorf("file size = %d, want %d", fileInfo.Size(), len("SYNTH up first"))
	}
	buf := make([]byte, 32)
	n, err := file.Read(buf)
	if err != nil || string(buf[:n]) != "SYNTH up first" {
		t.Errorf("Read = %q, %v, want SYNTH up first", buf[:n], err)
	}
	if _, err := file.Read(buf); err == nil {
		t.Error("Read past the end of the file returned no error")
	}
	sql, err := fs.ReadFile(merged, "0001_first.down.sql")
	if err != nil || string(sql) != "SYNTH down first" {
		t.Errorf("ReadFile = %q, %v", sql, err)
	}
}
